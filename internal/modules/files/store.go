package files

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
)

const (
	stateVersion             = 1
	maxStateBytes            = 32 * 1024 * 1024
	maxUploadChunkSize       = 16 * 1024 * 1024
	maxSessionIDLength       = 128
	quickDigestChunkBytes    = 64 * 1024
	quickDigestFullThreshold = 3 * quickDigestChunkBytes
	uploadStreamBufferSize   = 64 * 1024
)

var (
	errBadChunkBody = errors.New("invalid upload chunk body")
	copyBufferPool  = sync.Pool{
		New: func() any {
			buf := make([]byte, uploadStreamBufferSize)
			return &buf
		},
	}
)

type uploadState struct {
	mu       sync.Mutex
	hash     hash.Hash
	hashedTo int64
}

type Store struct {
	cfg        config.FilesConfig
	path       string
	shareDir   string
	receiveDir string

	mu        sync.RWMutex
	shares    map[string]storedShare
	receivers map[string]Receiver
	uploads   map[string]Upload
	receives  map[string]ReceiveRecord

	uploadStatesMu sync.Mutex
	uploadStates   map[string]*uploadState
}

func NewStore(cfg config.FilesConfig) (*Store, error) {
	if cfg.StorePath == "" || cfg.ShareDir == "" || cfg.ReceiveDir == "" || cfg.MaxFileBytes < 1 || cfg.MaxTotalBytes < cfg.MaxFileBytes || cfg.MaxFilesPerShare < 1 || cfg.ShareTTL <= 0 || cfg.UploadTTL <= 0 {
		return nil, errors.New("invalid files configuration")
	}
	storePath, err := filepath.Abs(filepath.Clean(cfg.StorePath))
	if err != nil {
		return nil, fmt.Errorf("resolve files store path: %w", err)
	}
	receiveDir, err := filepath.Abs(filepath.Clean(cfg.ReceiveDir))
	if err != nil {
		return nil, fmt.Errorf("resolve files receive directory: %w", err)
	}
	if err := os.MkdirAll(receiveDir, 0700); err != nil {
		return nil, fmt.Errorf("create files receive directory: %w", err)
	}
	shareDir, err := filepath.Abs(filepath.Clean(cfg.ShareDir))
	if err != nil {
		return nil, fmt.Errorf("resolve files share directory: %w", err)
	}
	if err := os.MkdirAll(shareDir, 0700); err != nil {
		return nil, fmt.Errorf("create files share directory: %w", err)
	}
	if err := cleanupBrowserTemps(shareDir); err != nil {
		return nil, err
	}
	s := &Store{
		cfg:          cfg,
		path:         storePath,
		shareDir:     shareDir,
		receiveDir:   receiveDir,
		shares:       make(map[string]storedShare),
		receivers:    make(map[string]Receiver),
		uploads:      make(map[string]Upload),
		receives:     make(map[string]ReceiveRecord),
		uploadStates: make(map[string]*uploadState),
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// SetReceiveDir updates the active receive directory at runtime so newly
// received files are written directly into the user-selected folder.
func (s *Store) SetReceiveDir(dir string) error {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return errors.New("receive directory must not be empty")
	}
	absDir, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return fmt.Errorf("resolve receive directory: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o700); err != nil {
		return fmt.Errorf("create receive directory: %w", err)
	}
	s.mu.Lock()
	s.receiveDir = absDir
	s.mu.Unlock()
	return nil
}

// ReceiveDir returns the currently configured active receive directory.
func (s *Store) ReceiveDir() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.receiveDir
}

// ReceiveByUploadID returns a snapshot of the receive record associated with uploadID.
func (s *Store) ReceiveByUploadID(uploadID string) (ReceiveRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, rec := range s.receives {
		if rec.UploadID == uploadID {
			return rec, true
		}
	}
	return ReceiveRecord{}, false
}

// ReceiveByID returns a snapshot of a receive record by its ID.
func (s *Store) ReceiveByID(receiveID string) (ReceiveRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.receives[receiveID]
	return rec, ok
}

// RelocateReceive moves an already-received file to targetPath (supporting
// cross-volume moves), updates the persisted receive record, and returns the updated record.
func (s *Store) RelocateReceive(receiveID, targetPath string) (ReceiveRecord, error) {
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "" {
		return ReceiveRecord{}, errors.New("target save path must not be empty")
	}
	if strings.ContainsRune(trimmed, 0) {
		return ReceiveRecord{}, errors.New("target save path contains null byte")
	}
	absTarget, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return ReceiveRecord{}, fmt.Errorf("resolve target save path: %w", err)
	}
	if info, err := os.Lstat(absTarget); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return ReceiveRecord{}, errors.New("target save path must not be a symbolic link")
		}
		if info.IsDir() {
			return ReceiveRecord{}, errors.New("target save path must be a file, not a directory")
		}
	}

	s.mu.Lock()
	rec, ok := s.receives[receiveID]
	if !ok {
		s.mu.Unlock()
		return ReceiveRecord{}, os.ErrNotExist
	}
	srcPath := rec.Path
	s.mu.Unlock()

	if strings.TrimSpace(srcPath) == "" {
		return ReceiveRecord{}, errors.New("received file path is unavailable")
	}
	if strings.EqualFold(filepath.Clean(srcPath), filepath.Clean(absTarget)) {
		return rec, nil
	}
	if err := os.MkdirAll(filepath.Dir(absTarget), 0o700); err != nil {
		return ReceiveRecord{}, fmt.Errorf("create target parent directory: %w", err)
	}
	if err := moveFileCrossVolume(srcPath, absTarget); err != nil {
		return ReceiveRecord{}, fmt.Errorf("move received file: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.receives[receiveID]
	if !ok {
		return ReceiveRecord{}, os.ErrNotExist
	}
	current.Path = absTarget
	if base := filepath.Base(absTarget); base != "" && base != "." {
		current.Name = base
	}
	s.receives[receiveID] = current
	if err := s.saveLocked(); err != nil {
		return ReceiveRecord{}, err
	}
	return current, nil
}

func moveFileCrossVolume(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	tmpDst := dst + ".prismdock-move.tmp"
	out, err := os.OpenFile(tmpDst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		_ = in.Close()
		return err
	}
	bufPtr := copyBufferPool.Get().(*[]byte)
	_, copyErr := io.CopyBuffer(out, in, *bufPtr)
	copyBufferPool.Put(bufPtr)
	syncErr := out.Sync()
	closeOutErr := out.Close()
	closeInErr := in.Close()
	if copyErr != nil || syncErr != nil || closeOutErr != nil || closeInErr != nil {
		_ = os.Remove(tmpDst)
		return errors.Join(copyErr, syncErr, closeOutErr, closeInErr)
	}
	if err := os.Rename(tmpDst, dst); err != nil {
		_ = os.Remove(tmpDst)
		return err
	}
	_ = os.Remove(src)
	return nil
}

func (s *Store) CreateShare(paths []string, idempotencyKey string, now time.Time) (Share, error) {
	return s.createShare(paths, idempotencyKey, now, false)
}

// CreateOwnedShare creates a share from files owned by the store. Those files
// are eligible for cleanup when the share is deleted or expires.
func (s *Store) CreateOwnedShare(paths []string, idempotencyKey string, now time.Time) (Share, error) {
	return s.createShare(paths, idempotencyKey, now, true)
}

func (s *Store) createShare(paths []string, idempotencyKey string, now time.Time, owned bool) (Share, error) {
	if len(paths) == 0 || len(paths) > s.cfg.MaxFilesPerShare {
		return Share{}, fmt.Errorf("share must contain between 1 and %d files", s.cfg.MaxFilesPerShare)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if err := validateIdempotencyKey(idempotencyKey); err != nil {
		return Share{}, err
	}
	if idempotencyKey != "" {
		s.mu.RLock()
		for _, record := range s.shares {
			if record.IdempotencyKey == idempotencyKey {
				s.mu.RUnlock()
				return publicShare(record, true), nil
			}
		}
		s.mu.RUnlock()
	}
	seen := make(map[string]struct{}, len(paths))
	files := make([]storedFile, 0, len(paths))
	var total int64
	for _, rawPath := range paths {
		path, file, err := inspectSource(rawPath, s.cfg.MaxFileBytes)
		if err != nil {
			return Share{}, err
		}
		if _, ok := seen[path]; ok {
			return Share{}, errors.New("share contains a duplicate file")
		}
		seen[path] = struct{}{}
		if total > s.cfg.MaxTotalBytes-file.Size {
			return Share{}, fmt.Errorf("share exceeds %d bytes", s.cfg.MaxTotalBytes)
		}
		total += file.Size
		file.SourcePath = path
		file.Owned = owned
		if owned && !s.isControlledSharePath(path) {
			return Share{}, errors.New("owned share file must be inside the configured share directory")
		}
		files = append(files, file)
	}
	id, err := randomID()
	if err != nil {
		return Share{}, err
	}
	token, err := randomID()
	if err != nil {
		return Share{}, err
	}
	record := storedShare{ID: id, Token: token, IdempotencyKey: idempotencyKey, Files: files, Status: shareStatusActive, CreatedAt: now, ExpiresAt: now.Add(s.cfg.ShareTTL)}
	s.mu.Lock()
	defer s.mu.Unlock()
	if idempotencyKey != "" {
		for _, existing := range s.shares {
			if existing.IdempotencyKey == idempotencyKey {
				return publicShare(existing, true), nil
			}
		}
	}
	s.shares[id] = record
	if err := s.saveLocked(); err != nil {
		delete(s.shares, id)
		return Share{}, err
	}
	return publicShare(record, true), nil
}

func (s *Store) ListShares(now time.Time) []Share {
	var shares []Share
	s.withReadState(now, func() {
		shares = make([]Share, 0, len(s.shares))
		for _, record := range s.shares {
			shares = append(shares, publicShare(record, false))
		}
	})
	sort.Slice(shares, func(i, j int) bool { return shares[i].CreatedAt.After(shares[j].CreatedAt) })
	return shares
}

func (s *Store) GetShare(id string, now time.Time) (Share, bool) {
	var (
		share Share
		found bool
	)
	s.withReadState(now, func() {
		record, ok := s.shares[id]
		if !ok {
			return
		}
		share = publicShare(record, false)
		found = true
	})
	return share, found
}

func (s *Store) ShareCapability(id string, now time.Time) (Share, bool) {
	var (
		share Share
		found bool
	)
	s.withReadState(now, func() {
		record, ok := s.shares[id]
		if !ok || record.Status != shareStatusActive {
			return
		}
		share = publicShare(record, true)
		found = true
	})
	return share, found
}

func (s *Store) ShareByIdempotencyKey(key string, now time.Time) (Share, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked(now)
	for _, record := range s.shares {
		if record.IdempotencyKey == key {
			return publicShare(record, true), true
		}
	}
	return Share{}, false
}

func (s *Store) DeleteShare(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	share, ok := s.shares[id]
	if !ok {
		return os.ErrNotExist
	}
	if err := s.cleanupOwnedShareLocked(&share); err != nil {
		return err
	}
	delete(s.shares, id)
	return s.saveLocked()
}

func (s *Store) DeleteAllShares() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, share := range s.shares {
		if err := s.cleanupOwnedShareLocked(&share); err != nil {
			return fmt.Errorf("cleanup share %s: %w", id, err)
		}
	}
	s.shares = make(map[string]storedShare)
	return s.saveLocked()
}

func (s *Store) PublicShare(token string, now time.Time) (Share, bool) {
	var (
		share Share
		found bool
	)
	s.withReadState(now, func() {
		for _, record := range s.shares {
			if constantTokenEqual(record.Token, token) {
				share = publicShare(record, false)
				found = true
				return
			}
		}
	})
	return share, found
}

func (s *Store) SourceFile(token, fileID string, now time.Time) (string, File, string, bool) {
	shareID, stored, ok := s.sourceFile(token, fileID, now)
	if !ok {
		return "", File{}, "", false
	}
	return shareID, stored.File, stored.SourcePath, true
}

func (s *Store) sourceFile(token, fileID string, now time.Time) (string, storedFile, bool) {
	var (
		shareID string
		stored  storedFile
		found   bool
	)
	s.withReadState(now, func() {
		for _, record := range s.shares {
			if !constantTokenEqual(record.Token, token) {
				continue
			}
			for _, file := range record.Files {
				if file.ID == fileID {
					shareID = record.ID
					stored = file
					found = true
					return
				}
			}
		}
	})
	return shareID, stored, found
}

func (s *Store) CreateReceiver(now time.Time) (Receiver, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	receiver, err := newReceiver(now, s.cfg.ShareTTL)
	if err != nil {
		return Receiver{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.receivers[receiver.ID] = receiver
	if err := s.saveLocked(); err != nil {
		delete(s.receivers, receiver.ID)
		return Receiver{}, err
	}
	return receiver, nil
}

// GetOrCreateReceiver returns the newest active receiver, creating one only
// when no valid receiver remains. The lookup and creation are serialized so
// concurrent GUI refreshes cannot create multiple active capability links.
func (s *Store) GetOrCreateReceiver(now time.Time) (Receiver, bool, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked(now)
	if receiver, ok := activeReceiverLocked(s.receivers, now); ok {
		return receiver, false, nil
	}
	receiver, err := newReceiver(now, s.cfg.ShareTTL)
	if err != nil {
		return Receiver{}, false, err
	}
	s.receivers[receiver.ID] = receiver
	if err := s.saveLocked(); err != nil {
		delete(s.receivers, receiver.ID)
		return Receiver{}, false, err
	}
	return receiver, true, nil
}

// ActiveReceiver returns the newest valid receiver without creating a new
// capability. It is used by management clients that want to distinguish a
// missing/expired link from an explicit create request.
func (s *Store) ActiveReceiver(now time.Time) (Receiver, bool) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var (
		receiver Receiver
		found    bool
	)
	s.withReadState(now, func() {
		receiver, found = activeReceiverLocked(s.receivers, now)
	})
	return receiver, found
}

func newReceiver(now time.Time, ttl time.Duration) (Receiver, error) {
	id, err := randomID()
	if err != nil {
		return Receiver{}, err
	}
	token, err := randomID()
	if err != nil {
		return Receiver{}, err
	}
	return Receiver{ID: id, Token: token, Status: shareStatusActive, CreatedAt: now, ExpiresAt: now.Add(ttl)}, nil
}

func activeReceiverLocked(receivers map[string]Receiver, now time.Time) (Receiver, bool) {
	var active Receiver
	found := false
	for _, receiver := range receivers {
		if receiver.Status != shareStatusActive || !receiver.ExpiresAt.After(now) {
			continue
		}
		if !found || receiver.CreatedAt.After(active.CreatedAt) {
			active = receiver
			found = true
		}
	}
	return active, found
}

func (s *Store) ListReceivers(now time.Time) []Receiver {
	var result []Receiver
	s.withReadState(now, func() {
		result = make([]Receiver, 0, len(s.receivers))
		for _, receiver := range s.receivers {
			copy := receiver
			copy.Token = ""
			result = append(result, copy)
		}
	})
	sort.Slice(result, func(i, j int) bool { return result[i].CreatedAt.After(result[j].CreatedAt) })
	return result
}

func (s *Store) Receiver(token string, now time.Time) (Receiver, bool) {
	var (
		result Receiver
		found  bool
	)
	s.withReadState(now, func() {
		for _, receiver := range s.receivers {
			if constantTokenEqual(receiver.Token, token) && receiver.Status == shareStatusActive {
				result = receiver
				found = true
				return
			}
		}
	})
	return result, found
}

func (s *Store) ListReceives() []ReceiveRecord {
	s.mu.RLock()
	result := make([]ReceiveRecord, 0, len(s.receives))
	for _, record := range s.receives {
		result = append(result, record)
	}
	s.mu.RUnlock()
	sort.Slice(result, func(i, j int) bool {
		if result[i].CompletedAt == nil {
			return false
		}
		if result[j].CompletedAt == nil {
			return true
		}
		return result[i].CompletedAt.After(*result[j].CompletedAt)
	})
	return result
}

func (s *Store) ListUploads() []Upload {
	s.mu.RLock()
	result := make([]Upload, 0, len(s.uploads))
	for _, upload := range s.uploads {
		result = append(result, upload)
	}
	s.mu.RUnlock()
	sort.Slice(result, func(i, j int) bool { return result[i].UpdatedAt.After(result[j].UpdatedAt) })
	return result
}

func (s *Store) CreateUpload(token, name string, size int64, expectedHash, idempotencyKey string, now time.Time) (Upload, error) {
	upload, _, err := s.CreateUploadWithApproval(token, name, size, expectedHash, idempotencyKey, true, now)
	return upload, err
}

// CreateUploadWithApproval creates an upload in active or pending state. The
// returned boolean is true only when a new record was created, allowing callers
// to publish one receive-request event across idempotent retries.
func (s *Store) CreateUploadWithApproval(token, name string, size int64, expectedHash, idempotencyKey string, autoAccept bool, now time.Time) (Upload, bool, error) {
	return s.CreateUploadWithApprovalAndSession(token, name, size, expectedHash, idempotencyKey, "", autoAccept, now)
}

// CreateUploadWithApprovalAndSession is the session-aware upload creation
// path. The legacy method above remains available for clients that do not
// provide a session identity.
func (s *Store) CreateUploadWithApprovalAndSession(token, name string, size int64, expectedHash, idempotencyKey, sessionID string, autoAccept bool, now time.Time) (Upload, bool, error) {
	receiver, ok := s.Receiver(token, now)
	if !ok {
		return Upload{}, false, os.ErrNotExist
	}
	name, err := safeName(name)
	if err != nil {
		return Upload{}, false, err
	}
	if size < 1 || size > s.cfg.MaxFileBytes {
		return Upload{}, false, fmt.Errorf("upload size must be between 1 and %d bytes", s.cfg.MaxFileBytes)
	}
	if expectedHash != "" && !validHash(expectedHash) {
		return Upload{}, false, errors.New("sha256 must be 64 lowercase hexadecimal characters")
	}
	if err := validateIdempotencyKey(idempotencyKey); err != nil {
		return Upload{}, false, err
	}
	if err := validateSessionID(sessionID); err != nil {
		return Upload{}, false, err
	}
	requestedSessionID := sessionID
	if now.IsZero() {
		now = time.Now().UTC()
	}
	id, err := randomID()
	if err != nil {
		return Upload{}, false, err
	}
	status := uploadStatusPending
	if autoAccept {
		status = uploadStatusActive
	}
	upload := Upload{ID: id, ReceiverID: receiver.ID, SessionID: sessionID, Name: name, Size: size, SHA256: expectedHash, Status: status, CreatedAt: now, UpdatedAt: now}
	s.mu.Lock()
	defer s.mu.Unlock()
	var releasedID string
	var released Upload
	if idempotencyKey != "" {
		for existingID, existing := range s.uploads {
			if existing.ReceiverID == receiver.ID && existing.IdempotencyKey == idempotencyKey {
				if existing.Status == uploadStatusFailed || existing.Status == uploadStatusRejected {
					releasedID = existingID
					released = existing
					existing.IdempotencyKey = ""
					s.uploads[existingID] = existing
					break
				}
				if !sameUploadRequest(existing, name, size, expectedHash, requestedSessionID) {
					return Upload{}, false, errors.New("idempotency key conflicts with an existing upload")
				}
				return existing, false, nil
			}
		}
	}
	if sessionID == "" {
		sessionID = fallbackSessionID(id)
	}
	upload.SessionID = sessionID
	if s.reservedBytesLocked()+size > s.cfg.MaxTotalBytes {
		if releasedID != "" {
			s.uploads[releasedID] = released
		}
		return Upload{}, false, errors.New("receive storage quota exceeded")
	}
	upload.IdempotencyKey = idempotencyKey
	s.uploads[id] = upload
	if err := s.saveLocked(); err != nil {
		delete(s.uploads, id)
		if releasedID != "" {
			s.uploads[releasedID] = released
		}
		return Upload{}, false, err
	}
	return upload, true, nil
}

func sameUploadRequest(existing Upload, name string, size int64, expectedHash, requestedSessionID string) bool {
	if existing.Name != name || existing.Size != size || existing.SHA256 != expectedHash {
		return false
	}
	// Empty session IDs are legacy requests. They may only reuse uploads whose
	// session identity was generated by the server for that same legacy upload.
	if requestedSessionID == "" {
		return existing.SessionID == fallbackSessionID(existing.ID)
	}
	return existing.SessionID == requestedSessionID
}

func (s *Store) ApproveUpload(id string, now time.Time) (Upload, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	upload, ok := s.uploads[id]
	if !ok {
		return Upload{}, os.ErrNotExist
	}
	if upload.Status == uploadStatusActive {
		return upload, nil
	}
	if upload.Status != uploadStatusPending {
		return Upload{}, fmt.Errorf("upload cannot be approved from status %s", upload.Status)
	}
	receiver, receiverOK := s.receivers[upload.ReceiverID]
	if !receiverOK || receiver.Status != shareStatusActive || !receiver.ExpiresAt.After(now) {
		return Upload{}, os.ErrNotExist
	}
	if upload.CreatedAt.Add(s.cfg.UploadTTL).Before(now) {
		upload.Status = uploadStatusFailed
		upload.Error = "upload expired"
		upload.UpdatedAt = now
		s.uploads[id] = upload
		_ = s.saveLocked()
		s.deleteUploadState(id)
		return Upload{}, os.ErrNotExist
	}
	previous := upload
	upload.Status = uploadStatusActive
	upload.UpdatedAt = now
	s.uploads[id] = upload
	if err := s.saveLocked(); err != nil {
		s.uploads[id] = previous
		return Upload{}, err
	}
	return upload, nil
}

func (s *Store) RejectUpload(id string, now time.Time) (Upload, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	upload, ok := s.uploads[id]
	if !ok {
		return Upload{}, os.ErrNotExist
	}
	if upload.Status == uploadStatusRejected {
		return upload, nil
	}
	if upload.Status != uploadStatusPending {
		return Upload{}, fmt.Errorf("upload cannot be rejected from status %s", upload.Status)
	}
	previous := upload
	upload.Status = uploadStatusRejected
	upload.Error = "upload rejected by receiver"
	upload.UpdatedAt = now
	s.uploads[id] = upload
	if err := s.saveLocked(); err != nil {
		s.uploads[id] = previous
		return Upload{}, err
	}
	s.deleteUploadState(id)
	_ = os.Remove(s.partPath(id))
	return upload, nil
}

func (s *Store) Upload(id, token string, start, total int64, data []byte, now time.Time) (Upload, error) {
	if len(data) > maxUploadChunkSize {
		return Upload{}, errors.New("upload chunk is too large")
	}
	return s.UploadStream(id, token, start, total, int64(len(data)), bytes.NewReader(data), now)
}

func (s *Store) UploadStream(id, token string, start, total, length int64, body io.Reader, now time.Time) (Upload, error) {
	if length > maxUploadChunkSize {
		return Upload{}, errors.New("upload chunk is too large")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	ustate := s.getOrCreateUploadState(id)
	ustate.mu.Lock()
	defer ustate.mu.Unlock()

	upload, receiveRecord, hasRecord, terminal, err := s.prepareUploadChunk(id, token, start, total, length, now)
	if err != nil {
		if terminal {
			s.deleteUploadState(id)
		}
		return Upload{}, err
	}

	end := start + length
	if upload.Status == uploadStatusDone {
		defer s.deleteUploadState(id)
		if !hasRecord || end > receiveRecord.Size {
			return Upload{}, errors.New("replayed completed upload range conflicts with stored data")
		}
		matched, readErr := sameStreamBytes(receiveRecord.Path, start, length, body)
		if readErr != nil {
			return Upload{}, readErr
		}
		if !matched {
			return Upload{}, errors.New("replayed completed upload range conflicts with stored data")
		}
		return upload, nil
	}

	partPath := s.partPath(id)
	if start > upload.ReceivedBytes {
		return Upload{}, fmt.Errorf("upload offset mismatch: expected %d", upload.ReceivedBytes)
	}
	if start < upload.ReceivedBytes {
		if end > upload.ReceivedBytes {
			return Upload{}, errors.New("replayed upload range conflicts with stored data")
		}
		matched, readErr := sameStreamBytes(partPath, start, length, body)
		if readErr != nil {
			return Upload{}, readErr
		}
		if !matched {
			return Upload{}, errors.New("replayed upload range conflicts with stored data")
		}
		return s.touchUploadReplay(id, now)
	}

	if err := streamUploadChunk(partPath, start, length, body, ustate); err != nil {
		return Upload{}, err
	}

	var digest string
	if end == upload.Size {
		if ustate.hash != nil && ustate.hashedTo == upload.Size {
			digest = hex.EncodeToString(ustate.hash.Sum(nil))
		} else {
			var hashErr error
			digest, hashErr = fileSHA256(partPath)
			if hashErr != nil {
				return Upload{}, hashErr
			}
		}
		if upload.SHA256 != "" && !constantTokenEqual(upload.SHA256, digest) {
			s.mu.Lock()
			if current, exists := s.uploads[id]; exists {
				current.ReceivedBytes = end
				current.Status = uploadStatusFailed
				current.Error = "sha256 mismatch"
				current.UpdatedAt = now
				s.uploads[id] = current
				_ = s.saveLocked()
			}
			s.mu.Unlock()
			s.deleteUploadState(id)
			return Upload{}, errors.New("uploaded file sha256 does not match metadata")
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.uploads[id]
	if !ok {
		s.deleteUploadState(id)
		_ = os.Remove(partPath)
		return Upload{}, os.ErrNotExist
	}
	if current.Status == uploadStatusRejected {
		s.deleteUploadState(id)
		_ = os.Remove(partPath)
		return Upload{}, errors.New("upload was rejected")
	}
	if current.Status != uploadStatusActive {
		s.deleteUploadState(id)
		return Upload{}, os.ErrNotExist
	}
	current.ReceivedBytes = end
	current.UpdatedAt = now
	if end == current.Size {
		finalPath, err := s.nextAvailableReceivePathLocked(current.Name)
		if err != nil {
			return Upload{}, err
		}
		if err := os.Rename(partPath, finalPath); err != nil {
			return Upload{}, fmt.Errorf("finalize upload: %w", err)
		}
		completed := now
		current.Status = uploadStatusDone
		current.CompletedAt = &completed
		s.receives[id] = ReceiveRecord{
			ID:          id,
			UploadID:    id,
			SessionID:   current.SessionID,
			Name:        current.Name,
			Size:        current.Size,
			SHA256:      digest,
			Path:        finalPath,
			CreatedAt:   current.CreatedAt,
			CompletedAt: &completed,
		}
		s.deleteUploadState(id)
	}
	s.uploads[id] = current
	if err := s.saveLocked(); err != nil {
		return Upload{}, err
	}
	return current, nil
}

func (s *Store) prepareUploadChunk(id, token string, start, total, length int64, now time.Time) (Upload, ReceiveRecord, bool, bool, error) {
	s.mu.RLock()
	upload, ok := s.uploads[id]
	if !ok || upload.Status == uploadStatusFailed {
		s.mu.RUnlock()
		return Upload{}, ReceiveRecord{}, false, true, os.ErrNotExist
	}
	if upload.Status == uploadStatusPending {
		s.mu.RUnlock()
		return Upload{}, ReceiveRecord{}, false, false, errors.New("upload is waiting for approval")
	}
	if upload.Status == uploadStatusRejected {
		s.mu.RUnlock()
		return Upload{}, ReceiveRecord{}, false, true, errors.New("upload was rejected")
	}
	if upload.Status == uploadStatusActive && upload.CreatedAt.Add(s.cfg.UploadTTL).Before(now) {
		s.mu.RUnlock()
		s.mu.Lock()
		upload, ok = s.uploads[id]
		if ok && (upload.Status == uploadStatusActive || upload.Status == uploadStatusPending) && upload.CreatedAt.Add(s.cfg.UploadTTL).Before(now) {
			upload.Status = uploadStatusFailed
			upload.Error = "upload expired"
			upload.UpdatedAt = now
			s.uploads[id] = upload
			_ = s.saveLocked()
		}
		s.mu.Unlock()
		return Upload{}, ReceiveRecord{}, false, true, os.ErrNotExist
	}
	receiver, receiverOK := s.receivers[upload.ReceiverID]
	if !receiverOK || !constantTokenEqual(receiver.Token, token) || receiver.ExpiresAt.Before(now) {
		s.mu.RUnlock()
		return Upload{}, ReceiveRecord{}, false, false, os.ErrPermission
	}
	if total != upload.Size || start < 0 || start > total || length <= 0 || start+length > total {
		s.mu.RUnlock()
		return Upload{}, ReceiveRecord{}, false, false, errors.New("content range does not match upload")
	}
	var (
		record    ReceiveRecord
		hasRecord bool
	)
	if upload.Status == uploadStatusDone {
		record, hasRecord = s.receives[id]
	}
	s.mu.RUnlock()
	return upload, record, hasRecord, false, nil
}

func (s *Store) touchUploadReplay(id string, now time.Time) (Upload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	upload, ok := s.uploads[id]
	if !ok || upload.Status == uploadStatusFailed {
		return Upload{}, os.ErrNotExist
	}
	upload.UpdatedAt = now
	s.uploads[id] = upload
	if err := s.saveLocked(); err != nil {
		return Upload{}, err
	}
	return upload, nil
}

func streamUploadChunk(partPath string, start, length int64, body io.Reader, ustate *uploadState) error {
	if body == nil {
		ustate.hash = nil
		ustate.hashedTo = 0
		return fmt.Errorf("%w: read upload chunk failed", errBadChunkBody)
	}
	file, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		ustate.hash = nil
		ustate.hashedTo = 0
		return fmt.Errorf("open upload part: %w", err)
	}
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		ustate.hash = nil
		ustate.hashedTo = 0
		_ = file.Close()
		return fmt.Errorf("write upload part: %w", err)
	}

	var chunkHash hash.Hash
	if start == 0 {
		ustate.hash = sha256.New()
		ustate.hashedTo = 0
		chunkHash = ustate.hash
	} else if ustate.hash != nil && ustate.hashedTo == start {
		chunkHash = ustate.hash
	} else {
		ustate.hash = nil
		ustate.hashedTo = 0
	}

	bufPtr := copyBufferPool.Get().(*[]byte)
	buf := *bufPtr
	defer copyBufferPool.Put(bufPtr)

	remaining := length
	for remaining > 0 {
		toRead := int64(len(buf))
		if remaining < toRead {
			toRead = remaining
		}
		n, readErr := io.ReadFull(body, buf[:toRead])
		if n > 0 {
			if _, writeErr := file.Write(buf[:n]); writeErr != nil {
				ustate.hash = nil
				ustate.hashedTo = 0
				_ = file.Truncate(start)
				_ = file.Close()
				return fmt.Errorf("write upload part: %w", writeErr)
			}
			if chunkHash != nil {
				_, _ = chunkHash.Write(buf[:n])
				ustate.hashedTo += int64(n)
			}
			remaining -= int64(n)
		}
		if readErr != nil {
			ustate.hash = nil
			ustate.hashedTo = 0
			_ = file.Truncate(start)
			_ = file.Close()
			if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
				return fmt.Errorf("%w: content range length does not match body", errBadChunkBody)
			}
			return fmt.Errorf("%w: read upload chunk failed: %v", errBadChunkBody, readErr)
		}
	}

	var extra [1]byte
	for {
		n, extraErr := body.Read(extra[:])
		if n > 0 {
			ustate.hash = nil
			ustate.hashedTo = 0
			_ = file.Truncate(start)
			_ = file.Close()
			return fmt.Errorf("%w: content range length does not match body", errBadChunkBody)
		}
		if errors.Is(extraErr, io.EOF) {
			break
		}
		if extraErr != nil {
			ustate.hash = nil
			ustate.hashedTo = 0
			_ = file.Truncate(start)
			_ = file.Close()
			return fmt.Errorf("%w: read upload chunk failed: %v", errBadChunkBody, extraErr)
		}
	}

	if closeErr := file.Close(); closeErr != nil {
		ustate.hash = nil
		ustate.hashedTo = 0
		return fmt.Errorf("close upload part: %w", closeErr)
	}
	return nil
}

func (s *Store) GetUpload(id string) (Upload, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	upload, ok := s.uploads[id]
	return upload, ok
}

func (s *Store) GetUploadForToken(token, id string, now time.Time) (Upload, bool) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	upload, ok := s.uploads[id]
	if !ok {
		return Upload{}, false
	}
	receiver, ok := s.receivers[upload.ReceiverID]
	if !ok || receiver.Status != shareStatusActive || !constantTokenEqual(receiver.Token, token) {
		return Upload{}, false
	}
	if (upload.Status == uploadStatusActive || upload.Status == uploadStatusPending) && upload.CreatedAt.Add(s.cfg.UploadTTL).Before(now) {
		upload.Status = uploadStatusFailed
		upload.Error = "upload expired"
		upload.UpdatedAt = now
		s.uploads[id] = upload
		_ = s.saveLocked()
		s.deleteUploadState(id)
		return Upload{}, false
	}
	return upload, true
}

func (s *Store) DeleteReceive(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.receives[id]
	if !ok {
		return os.ErrNotExist
	}
	if record.Path != "" {
		_ = os.Remove(record.Path)
	}
	delete(s.receives, id)
	s.deleteUploadState(record.UploadID)
	return s.saveLocked()
}

// ClearReceives removes all receive and upload records from the store without
// deleting finalized received files on disk. Unfinished .part temp files are
// cleaned up after state persistence succeeds.
func (s *Store) ClearReceives() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previousReceives := s.receives
	previousUploads := s.uploads
	s.receives = make(map[string]ReceiveRecord)
	s.uploads = make(map[string]Upload)
	if err := s.saveLocked(); err != nil {
		s.receives = previousReceives
		s.uploads = previousUploads
		return err
	}
	s.clearUploadStates()
	for id, upload := range previousUploads {
		if upload.Status != uploadStatusDone {
			_ = os.Remove(s.partPath(id))
		}
	}
	return nil
}

func (s *Store) withReadState(now time.Time, fn func()) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.tryReadState(now, fn) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expireLocked(now) {
		_ = s.saveLocked()
	}
	fn()
}

func (s *Store) tryReadState(now time.Time, fn func()) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.hasExpiredLocked(now) {
		return false
	}
	fn()
	return true
}

func (s *Store) hasExpiredLocked(now time.Time) bool {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	for _, share := range s.shares {
		if !share.ExpiresAt.After(now) && share.Status == shareStatusActive {
			return true
		}
		if share.Status == shareStatusExpired && hasOwnedFiles(share) {
			return true
		}
	}
	for _, receiver := range s.receivers {
		if !receiver.ExpiresAt.After(now) && receiver.Status == shareStatusActive {
			return true
		}
	}
	for _, upload := range s.uploads {
		if (upload.Status == uploadStatusActive || upload.Status == uploadStatusPending) && upload.CreatedAt.Add(s.cfg.UploadTTL).Before(now) {
			return true
		}
	}
	return false
}

func (s *Store) getOrCreateUploadState(id string) *uploadState {
	s.uploadStatesMu.Lock()
	defer s.uploadStatesMu.Unlock()
	if s.uploadStates == nil {
		s.uploadStates = make(map[string]*uploadState)
	}
	state, ok := s.uploadStates[id]
	if !ok {
		state = &uploadState{}
		s.uploadStates[id] = state
	}
	return state
}

func (s *Store) deleteUploadState(id string) {
	if id == "" {
		return
	}
	s.uploadStatesMu.Lock()
	delete(s.uploadStates, id)
	s.uploadStatesMu.Unlock()
}

func (s *Store) clearUploadStates() {
	s.uploadStatesMu.Lock()
	s.uploadStates = make(map[string]*uploadState)
	s.uploadStatesMu.Unlock()
}

func (s *Store) expireLocked(now time.Time) bool {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	changed := false
	for id, share := range s.shares {
		shareChanged := false
		if !share.ExpiresAt.After(now) && share.Status == shareStatusActive {
			share.Status = shareStatusExpired
			shareChanged = true
		}
		if share.Status == shareStatusExpired {
			hadOwnedFiles := hasOwnedFiles(share)
			_ = s.cleanupOwnedShareLocked(&share)
			if hadOwnedFiles && !hasOwnedFiles(share) {
				shareChanged = true
			}
		}
		if shareChanged {
			s.shares[id] = share
			changed = true
		}
	}
	for id, receiver := range s.receivers {
		if !receiver.ExpiresAt.After(now) && receiver.Status == shareStatusActive {
			receiver.Status = shareStatusExpired
			s.receivers[id] = receiver
			changed = true
		}
	}
	for id, upload := range s.uploads {
		if (upload.Status == uploadStatusActive || upload.Status == uploadStatusPending) && upload.CreatedAt.Add(s.cfg.UploadTTL).Before(now) {
			upload.Status = uploadStatusFailed
			upload.Error = "upload expired"
			upload.UpdatedAt = now
			s.uploads[id] = upload
			s.deleteUploadState(id)
			changed = true
		}
	}
	return changed
}

func (s *Store) receivedBytesLocked() int64 {
	var total int64
	for _, record := range s.receives {
		total += record.Size
	}
	for _, upload := range s.uploads {
		if upload.Status == uploadStatusActive {
			total += upload.ReceivedBytes
		}
	}
	return total
}

func (s *Store) reservedBytesLocked() int64 {
	var total int64
	for _, record := range s.receives {
		total += record.Size
	}
	for _, upload := range s.uploads {
		if upload.Status == uploadStatusActive || upload.Status == uploadStatusPending {
			total += upload.Size
		}
	}
	return total
}

func (s *Store) load() error {
	file, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read files store: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxStateBytes+1))
	if err != nil {
		return fmt.Errorf("read files store: %w", err)
	}
	if len(data) > maxStateBytes {
		return fmt.Errorf("files store exceeds %d bytes", maxStateBytes)
	}
	var state fileState
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("parse files store: %w", err)
	}
	if state.Version != stateVersion {
		return fmt.Errorf("unsupported files store version: %d", state.Version)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close files store: %w", err)
	}
	for _, share := range state.Shares {
		if validID(share.ID) && validID(share.Token) && len(share.Files) <= s.cfg.MaxFilesPerShare {
			s.shares[share.ID] = share
		}
	}
	for _, receiver := range state.Receivers {
		if validID(receiver.ID) && validID(receiver.Token) {
			s.receivers[receiver.ID] = receiver
		}
	}
	migrationChanged := false
	uploadSessions := make(map[string]string, len(state.Uploads))
	uploadsByID := make(map[string]Upload, len(state.Uploads))
	for _, upload := range state.Uploads {
		if validID(upload.ID) && validID(upload.ReceiverID) {
			if upload.SessionID == "" {
				upload.SessionID = fallbackSessionID(upload.ID)
				migrationChanged = true
			} else if err := validateSessionID(upload.SessionID); err != nil {
				return fmt.Errorf("invalid upload session id %s: %w", upload.ID, err)
			}
			s.uploads[upload.ID] = upload
			uploadSessions[upload.ID] = upload.SessionID
			uploadsByID[upload.ID] = upload
		}
	}
	for _, record := range state.Receives {
		if validID(record.ID) && validID(record.UploadID) {
			var upload *Upload
			if value, ok := uploadsByID[record.UploadID]; ok {
				upload = &value
			}
			restoredPath := s.restoreReceivePath(record, upload)
			if record.Path != restoredPath {
				record.Path = restoredPath
				migrationChanged = true
			}
			if record.SessionID == "" {
				record.SessionID = uploadSessions[record.UploadID]
				if record.SessionID == "" {
					record.SessionID = fallbackSessionID(record.UploadID)
				}
				migrationChanged = true
			} else if err := validateSessionID(record.SessionID); err != nil {
				return fmt.Errorf("invalid receive session id %s: %w", record.ID, err)
			}
			s.receives[record.ID] = ReceiveRecord{ID: record.ID, UploadID: record.UploadID, SessionID: record.SessionID, Name: record.Name, Size: record.Size, SHA256: record.SHA256, Path: record.Path, CreatedAt: record.CreatedAt, CompletedAt: record.CompletedAt}
		}
	}
	changed, err := s.recoverUploads()
	if err != nil {
		return err
	}
	if migrationChanged || changed {
		if err := s.saveLocked(); err != nil {
			return fmt.Errorf("persist recovered uploads: %w", err)
		}
	}
	return nil
}

func (s *Store) recoverUploads() (bool, error) {
	changed := false
	now := time.Now().UTC()
	for id, upload := range s.uploads {
		if upload.Status != uploadStatusActive {
			continue
		}
		if upload.ReceivedBytes < 0 || upload.ReceivedBytes > upload.Size {
			upload.Status = uploadStatusFailed
			upload.Error = "invalid upload offset after restart"
			upload.UpdatedAt = now
			s.uploads[id] = upload
			changed = true
			continue
		}
		partPath := s.partPath(id)
		if upload.ReceivedBytes < upload.Size {
			info, err := os.Stat(partPath)
			if errors.Is(err, os.ErrNotExist) {
				if upload.ReceivedBytes > 0 {
					upload.Status = uploadStatusFailed
					upload.Error = "partial upload data missing after restart"
					upload.UpdatedAt = now
					s.uploads[id] = upload
					changed = true
				}
				continue
			}
			if err != nil {
				return false, fmt.Errorf("inspect upload part %s: %w", id, err)
			}
			if !info.Mode().IsRegular() || info.Size() < upload.ReceivedBytes {
				upload.Status = uploadStatusFailed
				upload.Error = "partial upload data is invalid after restart"
				upload.UpdatedAt = now
				s.uploads[id] = upload
				changed = true
				continue
			}
			if info.Size() != upload.ReceivedBytes {
				file, err := os.OpenFile(partPath, os.O_WRONLY, 0600)
				if err != nil {
					return false, fmt.Errorf("truncate upload part %s: %w", id, err)
				}
				err = file.Truncate(upload.ReceivedBytes)
				closeErr := file.Close()
				if err != nil {
					return false, fmt.Errorf("truncate upload part %s: %w", id, err)
				}
				if closeErr != nil {
					return false, fmt.Errorf("close upload part %s: %w", id, closeErr)
				}
			}
			continue
		}

		var candidate string
		partInfo, partErr := os.Lstat(partPath)
		if partErr == nil && partInfo.Mode()&os.ModeSymlink == 0 && partInfo.Mode().IsRegular() && partInfo.Size() == upload.Size {
			destPath, err := s.nextAvailableReceivePathLocked(upload.Name)
			if err != nil {
				return false, fmt.Errorf("allocate recovered upload path %s: %w", id, err)
			}
			if err := os.Rename(partPath, destPath); err != nil {
				return false, fmt.Errorf("recover upload %s: %w", id, err)
			}
			candidate = destPath
		} else {
			for _, path := range []string{s.finalPath(id, upload.Name), s.legacyFinalPath(id, upload.Name)} {
				if s.isReceivePathClaimedLocked(path, id) {
					continue
				}
				if s.validRestoredReceiveFile(path, upload.Size) {
					candidate = path
					break
				}
			}
		}
		if candidate == "" {
			upload.Status = uploadStatusFailed
			upload.Error = "completed upload data is missing after restart"
			upload.UpdatedAt = now
			s.uploads[id] = upload
			changed = true
			continue
		}
		digest, err := fileSHA256(candidate)
		if err != nil {
			return false, fmt.Errorf("hash recovered upload %s: %w", id, err)
		}
		if upload.SHA256 != "" && !constantTokenEqual(upload.SHA256, digest) {
			upload.Status = uploadStatusFailed
			upload.Error = "recovered upload sha256 mismatch"
			upload.UpdatedAt = now
			s.uploads[id] = upload
			changed = true
			continue
		}
		completed := now
		upload.Status = uploadStatusDone
		upload.CompletedAt = &completed
		upload.UpdatedAt = now
		s.uploads[id] = upload
		s.receives[id] = ReceiveRecord{ID: id, UploadID: id, SessionID: upload.SessionID, Name: upload.Name, Size: upload.Size, SHA256: digest, Path: candidate, CreatedAt: upload.CreatedAt, CompletedAt: &completed}
		changed = true
	}
	return changed, nil
}

func (s *Store) saveLocked() error {
	state := fileState{Version: stateVersion}
	for _, share := range s.shares {
		state.Shares = append(state.Shares, share)
	}
	for _, receiver := range s.receivers {
		state.Receivers = append(state.Receivers, receiver)
	}
	for _, upload := range s.uploads {
		state.Uploads = append(state.Uploads, upload)
	}
	for _, record := range s.receives {
		state.Receives = append(state.Receives, storedReceiveRecord{ID: record.ID, UploadID: record.UploadID, SessionID: record.SessionID, Name: record.Name, Size: record.Size, SHA256: record.SHA256, Path: record.Path, CreatedAt: record.CreatedAt, CompletedAt: record.CompletedAt})
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > maxStateBytes {
		return fmt.Errorf("files store exceeds %d bytes", maxStateBytes)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create files store directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".localbridge-files-*")
	if err != nil {
		return fmt.Errorf("create files store temporary file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0600); err == nil {
		_, err = tmp.Write(data)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write files store: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		// Windows cannot rename over an existing file. The destination is the
		// store's own state file, so remove it only after the atomic rename path
		// has failed, then retry the replacement.
		if removeErr := os.Remove(s.path); removeErr != nil {
			return fmt.Errorf("replace files store: %w (remove existing: %v)", err, removeErr)
		}
		if retryErr := os.Rename(tmpName, s.path); retryErr != nil {
			return fmt.Errorf("replace files store after removing existing: %w", retryErr)
		}
	}
	return nil
}

func (s *Store) partPath(id string) string { return filepath.Join(s.receiveDir, "."+id+".part") }

func cleanupBrowserTemps(shareDir string) error {
	entries, err := os.ReadDir(shareDir)
	if err != nil {
		return fmt.Errorf("inspect browser share temporary files: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, ".localbridge-share-") || !strings.HasSuffix(name, ".upload") {
			continue
		}
		if err := os.Remove(filepath.Join(shareDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove browser share temporary file: %w", err)
		}
	}
	return nil
}

func hasOwnedFiles(share storedShare) bool {
	for _, file := range share.Files {
		if file.Owned {
			return true
		}
	}
	return false
}

func (s *Store) cleanupOwnedShareLocked(share *storedShare) error {
	for i := range share.Files {
		file := &share.Files[i]
		if !file.Owned {
			continue
		}
		if !s.isControlledSharePath(file.SourcePath) {
			return errors.New("owned share file is outside the configured share directory")
		}
		if err := os.Remove(file.SourcePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove owned share file: %w", err)
		}
		parent := filepath.Dir(file.SourcePath)
		if rel, err := filepath.Rel(s.shareDir, parent); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			_ = os.Remove(parent)
		}
		file.Owned = false
		file.SourcePath = ""
	}
	return nil
}

func (s *Store) isControlledSharePath(rawPath string) bool {
	path, err := filepath.Abs(filepath.Clean(rawPath))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(s.shareDir, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func (s *Store) sharePath(id, name string) string {
	return filepath.Join(s.shareDir, id, filepath.Base(name))
}

var windowsReservedDeviceStems = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {}, "COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {}, "LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

func diskReceiveName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	sanitized := strings.TrimRight(b.String(), ". ")
	if sanitized == "" || sanitized == "." || sanitized == ".." {
		return "file"
	}
	stem := sanitized
	if dot := strings.IndexByte(sanitized, '.'); dot >= 0 {
		stem = sanitized[:dot]
	}
	if _, reserved := windowsReservedDeviceStems[strings.ToUpper(stem)]; reserved {
		sanitized = "_" + sanitized
	}
	if len(sanitized) > 255 {
		partStem, partExt := splitReceiveName(sanitized)
		if len(partExt) < 255 {
			sanitized = trimUTF8Bytes(partStem, 255-len(partExt)) + partExt
		} else {
			sanitized = trimUTF8Bytes(sanitized, 255)
		}
		sanitized = strings.TrimRight(sanitized, ". ")
		if sanitized == "" || sanitized == "." || sanitized == ".." {
			return "file"
		}
	}
	return sanitized
}

func splitReceiveName(name string) (stem, ext string) {
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 {
		return name, ""
	}
	return name[:dot], name[dot:]
}

func truncateReceiveStem(stem, suffix, ext string) string {
	maxStemBytes := 255 - len(suffix) - len(ext)
	if maxStemBytes < 1 {
		return trimUTF8Bytes(stem+suffix+ext, 255)
	}
	if len(stem) <= maxStemBytes {
		return stem + suffix + ext
	}
	return trimUTF8Bytes(stem, maxStemBytes) + suffix + ext
}

func trimUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	out := s[:maxBytes]
	for len(out) > 0 && !utf8.ValidString(out) {
		out = out[:len(out)-1]
	}
	return out
}

func (s *Store) finalPath(_ string, name string) string {
	return filepath.Join(s.receiveDir, diskReceiveName(filepath.Base(name)))
}

func (s *Store) legacyFinalPath(id, name string) string {
	return filepath.Join(s.receiveDir, id+"-"+filepath.Base(name))
}

func (s *Store) nextAvailableReceivePathLocked(name string) (string, error) {
	diskName := diskReceiveName(filepath.Base(name))
	candidate := filepath.Join(s.receiveDir, diskName)
	if !s.safeReceivePath(candidate) {
		return "", errors.New("receive path escapes receive directory")
	}
	if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
		return candidate, nil
	} else if err != nil {
		return "", fmt.Errorf("inspect receive destination: %w", err)
	}
	stem, ext := splitReceiveName(diskName)
	for i := 1; i <= 10000; i++ {
		numbered := truncateReceiveStem(stem, fmt.Sprintf(" (%d)", i), ext)
		candidate = filepath.Join(s.receiveDir, numbered)
		if !s.safeReceivePath(candidate) {
			return "", errors.New("receive path escapes receive directory")
		}
		if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", fmt.Errorf("inspect receive destination: %w", err)
		}
	}
	return "", errors.New("too many duplicate receive filenames")
}

// restoreReceivePath verifies a historical receive record path within
// receiveDir, or reconstructs the store's direct/legacy path when path is
// absent. Paths outside receiveDir, symlinks, temp parts, or size mismatches
// are never restored.
func (s *Store) restoreReceivePath(record storedReceiveRecord, upload *Upload) string {
	name := record.Name
	expectedSize := record.Size
	if upload != nil {
		if upload.Name == "" || upload.Size != record.Size {
			return ""
		}
		name = upload.Name
		expectedSize = upload.Size
	}
	name, err := safeName(name)
	if err != nil || expectedSize < 0 {
		return ""
	}
	if record.Path != "" {
		abs, absErr := filepath.Abs(filepath.Clean(record.Path))
		if absErr == nil && s.validRestoredReceiveFile(abs, expectedSize) {
			return abs
		}
		return ""
	}
	for _, candidate := range []string{
		s.finalPath(record.UploadID, name),
		s.legacyFinalPath(record.UploadID, name),
	} {
		if s.validRestoredReceiveFile(candidate, expectedSize) {
			return candidate
		}
	}
	return ""
}

func (s *Store) validRestoredReceiveFile(path string, expectedSize int64) bool {
	if !s.safeReceivePath(path) {
		return false
	}
	base := filepath.Base(path)
	if len(base) == 70 && strings.HasPrefix(base, ".") && strings.HasSuffix(base, ".part") && validID(base[1:65]) {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() != expectedSize {
		return false
	}
	return true
}

func (s *Store) isReceivePathClaimedLocked(path, uploadID string) bool {
	cleaned := filepath.Clean(path)
	targetInfo, targetErr := os.Lstat(cleaned)
	for _, record := range s.receives {
		if record.UploadID == uploadID || record.Path == "" {
			continue
		}
		if filepath.Clean(record.Path) == cleaned {
			return true
		}
		if targetErr == nil {
			if existingInfo, err := os.Lstat(record.Path); err == nil && os.SameFile(targetInfo, existingInfo) {
				return true
			}
		}
	}
	return false
}

func (s *Store) safeReceivePath(path string) bool {
	path, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(s.receiveDir, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func publicShare(record storedShare, includeToken bool) Share {
	files := make([]File, 0, len(record.Files))
	for _, file := range record.Files {
		files = append(files, file.File)
	}
	result := Share{ID: record.ID, Files: files, Status: record.Status, CreatedAt: record.CreatedAt, ExpiresAt: record.ExpiresAt}
	if includeToken {
		result.Token = record.Token
	}
	return result
}

func inspectSource(rawPath string, maxBytes int64) (string, storedFile, error) {
	path := strings.TrimSpace(rawPath)
	if path == "" || len(path) > 4096 {
		return "", storedFile{}, errors.New("file path is empty or too long")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", storedFile{}, fmt.Errorf("inspect source file: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", storedFile{}, errors.New("source must be a regular non-symlink file")
	}
	if info.Size() < 0 || info.Size() > maxBytes {
		return "", storedFile{}, fmt.Errorf("file size must not exceed %d bytes", maxBytes)
	}
	abs, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", storedFile{}, err
	}
	file, err := os.Open(abs)
	if err != nil {
		return "", storedFile{}, fmt.Errorf("open source file: %w", err)
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || openedInfo.Size() != info.Size() {
		return "", storedFile{}, errors.New("source file changed during inspection")
	}
	digest, err := hashOpenFile(file)
	if err != nil {
		return "", storedFile{}, fmt.Errorf("hash source file: %w", err)
	}
	quickDigest := digest
	if openedInfo.Size() > quickDigestFullThreshold {
		quickDigest, err = quickDigestOpenFile(file, openedInfo.Size())
		if err != nil {
			return "", storedFile{}, fmt.Errorf("quick digest source file: %w", err)
		}
	}
	id, err := randomID()
	if err != nil {
		return "", storedFile{}, err
	}
	name := filepath.Base(abs)
	mimeType := mime.TypeByExtension(filepath.Ext(name))
	if mimeType == "" {
		var buffer [512]byte
		n, readErr := file.ReadAt(buffer[:], 0)
		if readErr == nil || errors.Is(readErr, io.EOF) {
			mimeType = http.DetectContentType(buffer[:n])
		}
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return abs, storedFile{
		File:            File{ID: id, Name: name, Size: openedInfo.Size(), MIMEType: mimeType, SHA256: digest},
		ModTimeUnixNano: openedInfo.ModTime().UnixNano(),
		QuickDigest:     quickDigest,
	}, nil
}

func safeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 255 || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00\r\n") {
		return "", errors.New("upload name is invalid")
	}
	return name, nil
}

func sameStreamBytes(path string, offset, length int64, body io.Reader) (bool, error) {
	if body == nil {
		return false, fmt.Errorf("%w: read upload chunk failed", errBadChunkBody)
	}
	file, err := os.Open(path)
	var seekErr error
	if err == nil {
		defer file.Close()
		_, seekErr = file.Seek(offset, io.SeekStart)
	}
	matched := err == nil && seekErr == nil

	bodyBufPtr := copyBufferPool.Get().(*[]byte)
	bodyBuf := *bodyBufPtr
	defer copyBufferPool.Put(bodyBufPtr)

	fileBufPtr := copyBufferPool.Get().(*[]byte)
	fileBuf := *fileBufPtr
	defer copyBufferPool.Put(fileBufPtr)

	remaining := length
	for remaining > 0 {
		toRead := int64(len(bodyBuf))
		if remaining < toRead {
			toRead = remaining
		}
		n, readErr := io.ReadFull(body, bodyBuf[:toRead])
		if readErr != nil {
			if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
				return false, fmt.Errorf("%w: content range length does not match body", errBadChunkBody)
			}
			return false, fmt.Errorf("%w: read upload chunk failed: %v", errBadChunkBody, readErr)
		}
		if matched {
			if _, fErr := io.ReadFull(file, fileBuf[:n]); fErr != nil {
				matched = false
			} else if subtle.ConstantTimeCompare(fileBuf[:n], bodyBuf[:n]) != 1 {
				matched = false
			}
		}
		remaining -= int64(n)
	}

	var extra [1]byte
	for {
		n, extraErr := body.Read(extra[:])
		if n > 0 {
			return false, fmt.Errorf("%w: content range length does not match body", errBadChunkBody)
		}
		if errors.Is(extraErr, io.EOF) {
			break
		}
		if extraErr != nil {
			return false, fmt.Errorf("%w: read upload chunk failed: %v", errBadChunkBody, extraErr)
		}
	}
	return matched, nil
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return hashOpenFile(file)
}

func hashOpenFile(file *os.File) (string, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	bufPtr := copyBufferPool.Get().(*[]byte)
	buf := *bufPtr
	defer copyBufferPool.Put(bufPtr)

	hash := sha256.New()
	if _, err := io.CopyBuffer(hash, file, buf); err != nil {
		return "", err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func quickDigestOpenFile(file *os.File, size int64) (string, error) {
	if size <= quickDigestFullThreshold {
		return hashOpenFile(file)
	}
	bufPtr := copyBufferPool.Get().(*[]byte)
	buf := *bufPtr
	defer copyBufferPool.Put(bufPtr)

	h := sha256.New()
	var header [16]byte
	_, _ = h.Write([]byte("localbridge-quick-v1:"))
	binary.LittleEndian.PutUint64(header[:8], uint64(size))
	_, _ = h.Write(header[:8])

	offsets := [3]int64{
		0,
		(size - quickDigestChunkBytes) / 2,
		size - quickDigestChunkBytes,
	}
	for _, offset := range offsets {
		binary.LittleEndian.PutUint64(header[:8], uint64(offset))
		binary.LittleEndian.PutUint64(header[8:16], uint64(quickDigestChunkBytes))
		_, _ = h.Write(header[:16])
		if _, err := io.ReadFull(io.NewSectionReader(file, offset, quickDigestChunkBytes), buf[:quickDigestChunkBytes]); err != nil {
			return "", err
		}
		_, _ = h.Write(buf[:quickDigestChunkBytes])
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func randomID() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func validID(value string) bool { return len(value) == 64 && validHash(value) }

func validHash(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil && value == strings.ToLower(value)
}

func validateIdempotencyKey(value string) error {
	if len(value) > 128 || strings.ContainsAny(value, "\r\n") {
		return errors.New("idempotency key is invalid")
	}
	return nil
}

func validateSessionID(value string) error {
	if value == "" {
		return nil
	}
	if len(value) < 3 || len(value) > maxSessionIDLength {
		return fmt.Errorf("session id must be between 3 and %d bytes", maxSessionIDLength)
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == ':' {
			continue
		}
		return errors.New("session id contains invalid characters")
	}
	return nil
}

func fallbackSessionID(uploadID string) string {
	return "legacy-" + uploadID
}

func constantTokenEqual(left, right string) bool {
	if len(left) != len(right) {
		return false
	}
	var different byte
	for i := range left {
		different |= left[i] ^ right[i]
	}
	return different == 0
}
