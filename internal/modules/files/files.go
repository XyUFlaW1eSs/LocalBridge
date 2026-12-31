package files

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/brand"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/eventbus"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/server"
	"github.com/skip2/go-qrcode"
)

type SaveAsPrompter func(defaultDir, fileName string) (string, bool, error)

type Module struct {
	store                   *Store
	logger                  *slog.Logger
	bus                     *eventbus.Bus
	autoAcceptProvider      func() bool
	autoSaveReceiveProvider func() bool
	saveAsPrompter          SaveAsPrompter
	saveAsMu                sync.Mutex
	publicBaseURLProvider   func() string

	eventsMu    sync.Mutex
	subscribers map[chan string]struct{}
}

type createShareRequest struct {
	Files []struct {
		Path string `json:"path"`
	} `json:"files"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

type createUploadRequest struct {
	Name           string `json:"name"`
	Size           int64  `json:"size"`
	SHA256         string `json:"sha256"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	SessionID      string `json:"session_id,omitempty"`
}

func New(cfg config.FilesConfig, logger *slog.Logger) (*Module, error) {
	return NewWithBus(cfg, nil, logger)
}

func NewWithBus(cfg config.FilesConfig, bus *eventbus.Bus, logger *slog.Logger) (*Module, error) {
	store, err := NewStore(cfg)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Module{store: store, logger: logger, bus: bus}, nil
}

func NewWithStore(store *Store, logger *slog.Logger) *Module {
	return NewWithStoreAndBus(store, nil, logger)
}

func NewWithStoreAndBus(store *Store, bus *eventbus.Bus, logger *slog.Logger) *Module {
	if logger == nil {
		logger = slog.Default()
	}
	return &Module{store: store, logger: logger, bus: bus}
}

// SetAutoAcceptProvider connects the files module to a runtime policy without
// importing the settings module. A nil provider preserves auto-accept behavior
// for embedders and existing integrations.
func (m *Module) SetAutoAcceptProvider(provider func() bool) {
	m.autoAcceptProvider = provider
}

// SetPublicBaseURLProvider supplies the canonical authority for all public
// share and receive links. It must be backed by the application network
// resolver; request Host headers are never used as a public URL authority.
func (m *Module) SetPublicBaseURLProvider(provider func() string) {
	m.publicBaseURLProvider = provider
}

// SetAutoSaveReceiveProvider configures whether received files are saved directly
// to the default receive directory (true) or trigger a native Save-As dialog (false).
func (m *Module) SetAutoSaveReceiveProvider(provider func() bool) {
	m.autoSaveReceiveProvider = provider
}

// SetSaveAsPrompter provides the desktop Save-As dialog callback used when
// auto_save_receive_dir is disabled or when the user invokes Save As manually.
func (m *Module) SetSaveAsPrompter(prompter SaveAsPrompter) {
	m.saveAsPrompter = prompter
}

// SetReceiveDir updates the underlying store's receive directory at runtime.
func (m *Module) SetReceiveDir(dir string) error {
	return m.store.SetReceiveDir(dir)
}

func (m *Module) autoSaveReceiveDir() bool {
	return m.autoSaveReceiveProvider == nil || m.autoSaveReceiveProvider()
}

func (m *Module) promptSaveAsForUploadAsync(uploadID string) {
	if m.autoSaveReceiveDir() || m.saveAsPrompter == nil {
		return
	}
	go func() {
		m.saveAsMu.Lock()
		defer m.saveAsMu.Unlock()
		rec, ok := m.store.ReceiveByUploadID(uploadID)
		if !ok {
			return
		}
		targetPath, selected, err := m.saveAsPrompter(m.store.ReceiveDir(), rec.Name)
		if err != nil {
			m.logger.Warn("save-as dialog failed after file receive", "error", err)
			return
		}
		if !selected || strings.TrimSpace(targetPath) == "" {
			return
		}
		if _, err := m.store.RelocateReceive(rec.ID, targetPath); err != nil {
			m.logger.Warn("failed to move received file to user-selected path", "error", err)
			return
		}
		m.notifyFileEvent("receive_relocated")
	}()
}

func (m *Module) handleSaveReceiveAs(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	if m.saveAsPrompter == nil {
		writeError(w, http.StatusNotImplemented, "native save dialog is unavailable", requestID(r))
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	rec, ok := m.store.ReceiveByID(id)
	if !ok {
		writeError(w, http.StatusNotFound, "receive record not found", requestID(r))
		return
	}
	m.saveAsMu.Lock()
	targetPath, selected, err := m.saveAsPrompter(m.store.ReceiveDir(), rec.Name)
	m.saveAsMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to open save dialog", requestID(r))
		return
	}
	if !selected || strings.TrimSpace(targetPath) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"selected": false, "receive": rec})
		return
	}
	updated, err := m.store.RelocateReceive(id, targetPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), requestID(r))
		return
	}
	m.notifyFileEvent("receive_relocated")
	writeJSON(w, http.StatusOK, map[string]any{"selected": true, "receive": updated})
}

func (m *Module) autoAccept() bool {
	return m.autoAcceptProvider == nil || m.autoAcceptProvider()
}

func (m *Module) CreateShare(paths []string, idempotencyKey string) (Share, error) {
	if strings.TrimSpace(idempotencyKey) != "" {
		if existing, ok := m.store.ShareByIdempotencyKey(strings.TrimSpace(idempotencyKey), time.Now().UTC()); ok {
			return existing, nil
		}
	}
	share, err := m.store.CreateShare(paths, idempotencyKey, time.Now().UTC())
	return share, err
}

func (m *Module) Name() string                { return "files" }
func (m *Module) Start(context.Context) error { m.logger.Debug("files module started"); return nil }
func (m *Module) Stop(context.Context) error  { m.logger.Debug("files module stopped"); return nil }

func (m *Module) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/files/shares", m.handleListShares)
	mux.HandleFunc("POST /api/v1/files/shares", m.handleCreateShare)
	mux.HandleFunc("POST /api/v1/files/browser-shares", m.handleCreateBrowserShare)
	mux.HandleFunc("DELETE /api/v1/files/shares", m.handleDeleteAllShares)
	mux.HandleFunc("GET /api/v1/files/shares/{id}", m.handleGetShare)
	mux.HandleFunc("DELETE /api/v1/files/shares/{id}", m.handleDeleteShare)
	mux.HandleFunc("GET /api/v1/files/shares/{id}/qr", m.handleShareQR)
	mux.HandleFunc("GET /api/v1/files/shares/{id}/qr.png", m.handleShareQRImage)
	mux.HandleFunc("GET /api/v1/files/receivers", m.handleListReceivers)
	mux.HandleFunc("POST /api/v1/files/receivers", m.handleCreateReceiver)
	mux.HandleFunc("POST /api/v1/files/receivers/ensure", m.handleEnsureReceiver)
	mux.HandleFunc("GET /api/v1/files/receivers/active", m.handleActiveReceiver)
	mux.HandleFunc("GET /api/v1/files/receivers/active/qr", m.handleReceiverQR)
	mux.HandleFunc("GET /api/v1/files/receivers/active/qr.png", m.handleReceiverQRImage)
	mux.HandleFunc("GET /api/v1/files/events", m.handleEvents)
	mux.HandleFunc("GET /api/v1/files/receives", m.handleListReceives)
	mux.HandleFunc("DELETE /api/v1/files/receives", m.handleClearReceives)
	mux.HandleFunc("DELETE /api/v1/files/receives/{id}", m.handleDeleteReceive)
	mux.HandleFunc("POST /api/v1/files/receives/{id}/save-as", m.handleSaveReceiveAs)
	mux.HandleFunc("POST /api/v1/files/uploads/{uploadID}/approve", m.handleApproveUpload)
	mux.HandleFunc("POST /api/v1/files/uploads/{uploadID}/reject", m.handleRejectUpload)

	mux.HandleFunc("GET /share/{token}", m.handlePublicShare)
	mux.HandleFunc("GET /share/{token}/metadata", m.handlePublicShareMetadata)
	mux.HandleFunc("GET /share/{token}/files/{fileID}", m.handleDownload)
	mux.HandleFunc("HEAD /share/{token}/files/{fileID}", m.handleDownload)
	mux.HandleFunc("GET /receive/{token}", m.handlePublicReceiver)
	mux.HandleFunc("GET /receive/{token}/metadata", m.handlePublicReceiverMetadata)
	mux.HandleFunc("POST /receive/{token}/uploads", m.handleCreateUpload)
	mux.HandleFunc("GET /receive/{token}/uploads/{uploadID}", m.handleGetUpload)
	mux.HandleFunc("PUT /receive/{token}/uploads/{uploadID}", m.handleUploadChunk)
}

func (m *Module) handleListShares(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": m.store.ListShares(time.Now().UTC())})
}

func (m *Module) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, 256*1024)
	var request createShareRequest
	if err := json.NewDecoder(body).Decode(&request); err != nil || len(request.Files) == 0 {
		writeError(w, http.StatusBadRequest, "files must be a non-empty array", requestID(r))
		return
	}
	paths := make([]string, 0, len(request.Files))
	for _, file := range request.Files {
		paths = append(paths, file.Path)
	}
	idempotencyKey := strings.TrimSpace(request.IdempotencyKey)
	if headerKey := strings.TrimSpace(r.Header.Get("Idempotency-Key")); headerKey != "" {
		idempotencyKey = headerKey
	}
	share, err := m.CreateShare(paths, idempotencyKey)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "exceeds") {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error(), requestID(r))
		return
	}
	share.URL, _ = m.publicURL(r, "/share/"+share.Token)
	m.logger.Info("file share created", "share_id", share.ID, "file_count", len(share.Files), "total_bytes", shareTotal(share))
	writeJSON(w, http.StatusCreated, share)
}

func (m *Module) handleCreateBrowserShare(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempotencyKey != "" {
		if existing, ok := m.store.ShareByIdempotencyKey(idempotencyKey, time.Now().UTC()); ok {
			existing.URL, _ = m.publicURL(r, "/share/"+existing.Token)
			writeJSON(w, http.StatusCreated, existing)
			return
		}
	}
	requestLimit := m.store.cfg.MaxTotalBytes + 16*1024*1024
	if requestLimit < m.store.cfg.MaxTotalBytes {
		requestLimit = m.store.cfg.MaxTotalBytes
	}
	body := http.MaxBytesReader(w, r.Body, requestLimit)
	r.Body = body
	multipart, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "multipart files are required", requestID(r))
		return
	}
	paths := make([]string, 0, m.store.cfg.MaxFilesPerShare)
	cleanup := make([]string, 0, m.store.cfg.MaxFilesPerShare)
	defer func() {
		for _, path := range cleanup {
			_ = os.Remove(path)
		}
	}()
	var total int64
	for {
		part, nextErr := multipart.NextPart()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			writeError(w, http.StatusBadRequest, "invalid multipart body", requestID(r))
			return
		}
		if part.FormName() != "files" {
			_ = part.Close()
			continue
		}
		if len(paths) >= m.store.cfg.MaxFilesPerShare {
			_ = part.Close()
			writeError(w, http.StatusRequestEntityTooLarge, "share contains too many files", requestID(r))
			return
		}
		name, nameErr := safeName(part.FileName())
		if nameErr != nil {
			_ = part.Close()
			writeError(w, http.StatusBadRequest, nameErr.Error(), requestID(r))
			return
		}
		id, idErr := randomID()
		if idErr != nil {
			_ = part.Close()
			writeError(w, http.StatusInternalServerError, "failed to allocate browser share file", requestID(r))
			return
		}
		tempPath := filepath.Join(m.store.shareDir, ".localbridge-share-"+id+".upload")
		file, openErr := os.OpenFile(tempPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if openErr != nil {
			_ = part.Close()
			writeError(w, http.StatusInternalServerError, "failed to create browser share file", requestID(r))
			return
		}
		bufPtr := copyBufferPool.Get().(*[]byte)
		written, copyErr := io.CopyBuffer(file, io.LimitReader(part, m.store.cfg.MaxFileBytes+1), *bufPtr)
		copyBufferPool.Put(bufPtr)
		closeErr := file.Close()
		_ = part.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(tempPath)
			writeError(w, http.StatusBadRequest, "failed to read browser share file", requestID(r))
			return
		}
		if written < 1 || written > m.store.cfg.MaxFileBytes || total > m.store.cfg.MaxTotalBytes-written {
			_ = os.Remove(tempPath)
			writeError(w, http.StatusRequestEntityTooLarge, "browser share exceeds configured size limits", requestID(r))
			return
		}
		finalPath := m.store.sharePath(id, name)
		if err := os.MkdirAll(filepath.Dir(finalPath), 0700); err != nil {
			_ = os.Remove(tempPath)
			writeError(w, http.StatusInternalServerError, "failed to create browser share directory", requestID(r))
			return
		}
		if err := os.Rename(tempPath, finalPath); err != nil {
			_ = os.Remove(tempPath)
			writeError(w, http.StatusInternalServerError, "failed to finalize browser share file", requestID(r))
			return
		}
		cleanup = append(cleanup, finalPath)
		paths = append(paths, finalPath)
		total += written
	}
	if len(paths) == 0 {
		writeError(w, http.StatusBadRequest, "files must be a non-empty multipart selection", requestID(r))
		return
	}
	share, err := m.store.CreateOwnedShare(paths, idempotencyKey, time.Now().UTC())
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "exceeds") {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error(), requestID(r))
		return
	}
	cleanup = nil
	share.URL, _ = m.publicURL(r, "/share/"+share.Token)
	m.logger.Info("browser file share created", "share_id", share.ID, "file_count", len(share.Files), "total_bytes", total)
	writeJSON(w, http.StatusCreated, share)
}

func (m *Module) handleGetShare(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	share, ok := m.store.GetShare(strings.TrimSpace(r.PathValue("id")), time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "file share not found", requestID(r))
		return
	}
	writeJSON(w, http.StatusOK, share)
}

func (m *Module) handleShareQR(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	share, ok := m.store.ShareCapability(strings.TrimSpace(r.PathValue("id")), time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "file share not found or expired", requestID(r))
		return
	}
	url, available := m.publicURL(r, "/share/"+share.Token)
	if !available {
		writeError(w, http.StatusServiceUnavailable, "no usable LAN address is available", requestID(r))
		return
	}
	writeJSON(w, http.StatusOK, QRPayload{Version: 1, Type: "localbridge.share", URL: url, ExpiresAt: share.ExpiresAt})
}

func (m *Module) handleShareQRImage(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	share, ok := m.store.ShareCapability(strings.TrimSpace(r.PathValue("id")), time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "file share not found or expired", requestID(r))
		return
	}
	url, available := m.publicURL(r, "/share/"+share.Token)
	if !available {
		writeError(w, http.StatusServiceUnavailable, "no usable LAN address is available", requestID(r))
		return
	}
	data, err := qrcode.Encode(url, qrcode.Medium, 256)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate QR image", requestID(r))
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (m *Module) handleDeleteShare(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	if err := m.store.DeleteShare(strings.TrimSpace(r.PathValue("id"))); err != nil {
		writeError(w, http.StatusNotFound, "file share not found", requestID(r))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) handleDeleteAllShares(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	if err := m.store.DeleteAllShares(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to clear file shares", requestID(r))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) handleListReceivers(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"receivers": m.store.ListReceivers(time.Now().UTC())})
}

func (m *Module) handleCreateReceiver(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	receiver, err := m.store.CreateReceiver(time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create receive link", requestID(r))
		return
	}
	writeJSON(w, http.StatusCreated, m.managementReceiver(receiver, r))
}

func (m *Module) handleEnsureReceiver(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	receiver, created, err := m.store.GetOrCreateReceiver(time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to ensure receive link", requestID(r))
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, m.managementReceiver(receiver, r))
}

func (m *Module) handleActiveReceiver(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	receiver, ok := m.store.ActiveReceiver(time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "no active receive link", requestID(r))
		return
	}
	writeJSON(w, http.StatusOK, m.managementReceiver(receiver, r))
}

func (m *Module) handleReceiverQR(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	receiver, ok := m.store.ActiveReceiver(time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "no active receive link", requestID(r))
		return
	}
	url, available := m.canonicalPublicURL(r, "/receive/"+receiver.Token)
	if !available {
		writeError(w, http.StatusServiceUnavailable, "no usable LAN address is available", requestID(r))
		return
	}
	writeJSON(w, http.StatusOK, QRPayload{Version: 1, Type: "localbridge.receive", URL: url, ExpiresAt: receiver.ExpiresAt})
}

func (m *Module) handleReceiverQRImage(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	receiver, ok := m.store.ActiveReceiver(time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "no active receive link", requestID(r))
		return
	}
	url, available := m.canonicalPublicURL(r, "/receive/"+receiver.Token)
	if !available {
		writeError(w, http.StatusServiceUnavailable, "no usable LAN address is available", requestID(r))
		return
	}
	data, err := qrcode.Encode(url, qrcode.Medium, 256)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate QR image", requestID(r))
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

const fileEventsKeepaliveInterval = 15 * time.Second

type fileEvent struct {
	Kind string `json:"kind"`
}

func (m *Module) subscribeFileEvents() (chan string, func()) {
	ch := make(chan string, 16)
	m.eventsMu.Lock()
	if m.subscribers == nil {
		m.subscribers = make(map[chan string]struct{})
	}
	m.subscribers[ch] = struct{}{}
	m.eventsMu.Unlock()
	return ch, func() {
		m.eventsMu.Lock()
		delete(m.subscribers, ch)
		close(ch)
		m.eventsMu.Unlock()
	}
}

func (m *Module) notifyFileEvent(kind string) {
	if m == nil {
		return
	}
	m.eventsMu.Lock()
	for ch := range m.subscribers {
		select {
		case ch <- kind:
		default:
		}
	}
	m.eventsMu.Unlock()
}

func (m *Module) handleEvents(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	ch, unsubscribe := m.subscribeFileEvents()
	defer unsubscribe()

	if _, err := io.WriteString(w, ": connected\n\n"); err != nil {
		return
	}
	_ = rc.Flush()

	ticker := time.NewTicker(fileEventsKeepaliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case kind, ok := <-ch:
			if !ok {
				return
			}
			payload, err := json.Marshal(fileEvent{Kind: kind})
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: receives\ndata: %s\n\n", payload); err != nil {
				return
			}
			_ = rc.Flush()
		case <-ticker.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			_ = rc.Flush()
		}
	}
}

func (m *Module) handleListReceives(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"receives": m.store.ListReceives(), "uploads": m.store.ListUploads()})
}

func (m *Module) handleClearReceives(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	if err := m.store.ClearReceives(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to clear receive records", requestID(r))
		return
	}
	m.notifyFileEvent("receives_cleared")
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) handleDeleteReceive(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	if err := m.store.DeleteReceive(strings.TrimSpace(r.PathValue("id"))); err != nil {
		writeError(w, http.StatusNotFound, "received file not found", requestID(r))
		return
	}
	m.notifyFileEvent("receive_deleted")
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) handlePublicShare(w http.ResponseWriter, r *http.Request) {
	share, ok := m.store.PublicShare(strings.TrimSpace(r.PathValue("token")), time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "file share not found or expired", requestID(r))
		return
	}
	if wantsJSON(r) {
		m.writePublicShareJSON(w, r, share)
		return
	}
	data := struct {
		Share Share
		Base  string
		Nonce string
	}{Share: share, Base: "/share/" + r.PathValue("token")}
	nonce, err := newPageNonce()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to prepare share page", requestID(r))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", dynamicPageCSP(nonce))
	data.Nonce = nonce
	if err := sharePage.Execute(w, data); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to render share page", requestID(r))
	}
}

func (m *Module) handlePublicShareMetadata(w http.ResponseWriter, r *http.Request) {
	share, ok := m.store.PublicShare(strings.TrimSpace(r.PathValue("token")), time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "file share not found or expired", requestID(r))
		return
	}
	m.writePublicShareJSON(w, r, share)
}

func (m *Module) handleDownload(w http.ResponseWriter, r *http.Request) {
	shareID, stored, ok := m.store.sourceFile(strings.TrimSpace(r.PathValue("token")), strings.TrimSpace(r.PathValue("fileID")), time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "file not found or share expired", requestID(r))
		return
	}
	info, err := os.Lstat(stored.SourcePath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		writeError(w, http.StatusGone, "source file is no longer available", requestID(r))
		return
	}
	content, err := os.Open(stored.SourcePath)
	if err != nil {
		writeError(w, http.StatusGone, "source file is no longer available", requestID(r))
		return
	}
	defer content.Close()
	openedInfo, err := content.Stat()
	latestInfo, latestErr := os.Lstat(stored.SourcePath)
	if err != nil || latestErr != nil || latestInfo.Mode()&os.ModeSymlink != 0 || !latestInfo.Mode().IsRegular() || !openedInfo.Mode().IsRegular() || openedInfo.Size() != stored.Size || latestInfo.Size() != stored.Size {
		writeError(w, http.StatusGone, "source file changed or is unavailable", requestID(r))
		return
	}
	if !verifyStoredFileContent(content, stored, openedInfo, latestInfo) {
		writeError(w, http.StatusGone, "source file content changed", requestID(r))
		return
	}
	inline := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("disposition")), "inline")
	if inline && !safeInlineMIME(stored.MIMEType) {
		writeError(w, http.StatusBadRequest, "inline preview is not allowed for this file type", requestID(r))
		return
	}
	disposition := "attachment"
	if inline {
		disposition = "inline"
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", stored.MIMEType)
	w.Header().Set("Content-Disposition", disposition+"; filename*=UTF-8''"+urlEscape(stored.Name))
	w.Header().Set("X-Content-SHA256", stored.SHA256)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; sandbox")
	if shouldTrackFullDownload(r) {
		tracked := newDownloadResponseWriter(w)
		http.ServeContent(tracked, r, stored.Name, time.Time{}, content)
		if downloadCompleted(r, tracked, stored.File) {
			m.publishSentFile(shareID, stored.File)
		}
		return
	}
	http.ServeContent(w, r, stored.Name, time.Time{}, content)
}

func verifyStoredFileContent(content *os.File, stored storedFile, openedInfo, latestInfo os.FileInfo) bool {
	if stored.ModTimeUnixNano == 0 || stored.QuickDigest == "" {
		digest, err := hashOpenFile(content)
		return err == nil && constantTokenEqual(digest, stored.SHA256)
	}
	if openedInfo.ModTime().UnixNano() != stored.ModTimeUnixNano || latestInfo.ModTime().UnixNano() != stored.ModTimeUnixNano {
		return false
	}
	quick, err := quickDigestOpenFile(content, stored.Size)
	return err == nil && constantTokenEqual(quick, stored.QuickDigest)
}

func shouldTrackFullDownload(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	return !hasAnyHeader(r, "Range", "If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since", "If-Range")
}

func (m *Module) handlePublicReceiver(w http.ResponseWriter, r *http.Request) {
	receiver, ok := m.store.Receiver(strings.TrimSpace(r.PathValue("token")), time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "receive link not found or expired", requestID(r))
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, m.publicReceiver(receiver, r))
		return
	}
	nonce, err := newPageNonce()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to prepare receive page", requestID(r))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", dynamicPageCSP(nonce))
	if err := receiverPage.Execute(w, struct {
		Base      string
		Nonce     string
		ExpiresAt time.Time
	}{Base: "/receive/" + receiver.Token, Nonce: nonce, ExpiresAt: receiver.ExpiresAt}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to render receive page", requestID(r))
	}
}

func (m *Module) handlePublicReceiverMetadata(w http.ResponseWriter, r *http.Request) {
	receiver, ok := m.store.Receiver(strings.TrimSpace(r.PathValue("token")), time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "receive link not found or expired", requestID(r))
		return
	}
	writeJSON(w, http.StatusOK, m.publicReceiver(receiver, r))
}

func (m *Module) handleCreateUpload(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.PathValue("token"))
	if _, ok := m.store.Receiver(token, time.Now().UTC()); !ok {
		writeError(w, http.StatusNotFound, "receive link not found or expired", requestID(r))
		return
	}
	body := http.MaxBytesReader(w, r.Body, 64*1024)
	var request createUploadRequest
	if err := json.NewDecoder(body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid upload metadata", requestID(r))
		return
	}
	idempotencyKey := strings.TrimSpace(request.IdempotencyKey)
	if headerKey := strings.TrimSpace(r.Header.Get("Idempotency-Key")); headerKey != "" {
		idempotencyKey = headerKey
	}
	upload, created, err := m.store.CreateUploadWithApprovalAndSession(token, request.Name, request.Size, strings.ToLower(strings.TrimSpace(request.SHA256)), idempotencyKey, request.SessionID, m.autoAccept(), time.Now().UTC())
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "quota") || strings.Contains(err.Error(), "bytes") {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error(), requestID(r))
		return
	}
	if created && upload.Status == uploadStatusPending && m.bus != nil {
		m.bus.Publish(eventbus.Event{Type: eventbus.FileReceiveRequested, Data: map[string]any{
			"upload_id": upload.ID,
			"size":      upload.Size,
		}})
	}
	if created {
		m.notifyFileEvent("upload_created")
	}
	status := http.StatusCreated
	if upload.Status == uploadStatusPending {
		status = http.StatusAccepted
	}
	writeJSON(w, status, upload)
}

func (m *Module) handleApproveUpload(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	uploadID := strings.TrimSpace(r.PathValue("uploadID"))
	upload, err := m.store.ApproveUpload(uploadID, time.Now().UTC())
	if err != nil {
		if current, ok := m.store.GetUpload(uploadID); ok && current.Status == uploadStatusFailed {
			m.notifyFileEvent("upload_failed")
		}
		status := http.StatusConflict
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error(), requestID(r))
		return
	}
	m.notifyFileEvent("upload_approved")
	writeJSON(w, http.StatusOK, upload)
}

func (m *Module) handleRejectUpload(w http.ResponseWriter, r *http.Request) {
	if !m.allowManagement(w, r) {
		return
	}
	upload, err := m.store.RejectUpload(strings.TrimSpace(r.PathValue("uploadID")), time.Now().UTC())
	if err != nil {
		status := http.StatusConflict
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error(), requestID(r))
		return
	}
	m.notifyFileEvent("upload_rejected")
	writeJSON(w, http.StatusOK, upload)
}

func (m *Module) handleGetUpload(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.PathValue("token"))
	upload, ok := m.store.GetUploadForToken(token, strings.TrimSpace(r.PathValue("uploadID")), time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "upload not found or expired", requestID(r))
		return
	}
	writeJSON(w, http.StatusOK, upload)
}

func (m *Module) handleUploadChunk(w http.ResponseWriter, r *http.Request) {
	uploadID := strings.TrimSpace(r.PathValue("uploadID"))
	previous, ok := m.store.GetUpload(uploadID)
	if !ok {
		writeError(w, http.StatusNotFound, "upload not found", requestID(r))
		return
	}
	start, end, total, err := parseContentRange(r.Header.Get("Content-Range"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), requestID(r))
		return
	}
	chunkLen := end - start + 1
	if chunkLen > maxUploadChunkSize {
		writeError(w, http.StatusRequestEntityTooLarge, "upload chunk is too large", requestID(r))
		return
	}
	if r.ContentLength >= 0 && r.ContentLength != chunkLen {
		writeError(w, http.StatusBadRequest, "content range length does not match body", requestID(r))
		return
	}
	bodyReader := r.Body
	if bodyReader == nil {
		bodyReader = http.NoBody
	}
	result, err := m.store.UploadStream(uploadID, strings.TrimSpace(r.PathValue("token")), start, total, chunkLen, http.MaxBytesReader(w, bodyReader, chunkLen), time.Now().UTC())
	if err != nil {
		if updated, exists := m.store.GetUpload(uploadID); exists && updated.Status == uploadStatusFailed && previous.Status != uploadStatusFailed {
			m.notifyFileEvent("upload_failed")
		}
		status := http.StatusConflict
		if errors.Is(err, errBadChunkBody) {
			status = http.StatusBadRequest
		} else if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		} else if errors.Is(err, os.ErrPermission) {
			status = http.StatusUnauthorized
		}
		writeError(w, status, err.Error(), requestID(r))
		return
	}
	if result.Status == uploadStatusDone {
		if previous.Status != uploadStatusDone {
			if m.bus != nil {
				m.bus.Publish(eventbus.Event{Type: eventbus.FileReceived, Data: map[string]any{
					"upload_id": result.ID,
					"size":      result.Size,
				}})
			}
			m.notifyFileEvent("upload_completed")
			m.promptSaveAsForUploadAsync(result.ID)
		}
		writeJSON(w, http.StatusCreated, result)
		return
	}
	if result.ReceivedBytes != previous.ReceivedBytes {
		m.notifyFileEvent("upload_progress")
	}
	writeJSON(w, http.StatusOK, result)
}

func (m *Module) publishSentFile(shareID string, file File) {
	if m.bus == nil {
		return
	}
	m.bus.Publish(eventbus.Event{Type: eventbus.FileSent, Data: map[string]any{
		"share_id": shareID,
		"file_id":  file.ID,
		"size":     file.Size,
	}})
}

type downloadResponseWriter struct {
	http.ResponseWriter
	status   int
	bytes    int64
	writeErr error
	digest   hash.Hash
}

func newDownloadResponseWriter(writer http.ResponseWriter) *downloadResponseWriter {
	return &downloadResponseWriter{ResponseWriter: writer, digest: sha256.New()}
}

func (w *downloadResponseWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *downloadResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	if n > 0 && n <= len(p) {
		w.bytes += int64(n)
		_, _ = w.digest.Write(p[:n])
	}
	if err != nil && w.writeErr == nil {
		w.writeErr = err
	}
	if n != len(p) && err == nil {
		w.writeErr = io.ErrShortWrite
		err = io.ErrShortWrite
	}
	return n, err
}

func downloadCompleted(r *http.Request, writer *downloadResponseWriter, file File) bool {
	if r.Method != http.MethodGet || writer.status != http.StatusOK || writer.writeErr != nil || writer.bytes != file.Size || r.Context().Err() != nil {
		return false
	}
	if hasAnyHeader(r, "Range", "If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since", "If-Range") {
		return false
	}
	return constantTokenEqual(hex.EncodeToString(writer.digest.Sum(nil)), file.SHA256)
}

func hasAnyHeader(r *http.Request, names ...string) bool {
	for _, name := range names {
		if len(r.Header.Values(name)) > 0 {
			return true
		}
	}
	return false
}

func parseContentRange(value string) (int64, int64, int64, error) {
	parts := strings.Fields(strings.TrimSpace(value))
	if len(parts) != 2 || parts[0] != "bytes" {
		return 0, 0, 0, errors.New("content-range must use bytes start-end/total")
	}
	ends := strings.Split(parts[1], "/")
	if len(ends) != 2 || ends[1] == "*" {
		return 0, 0, 0, errors.New("content-range total is required")
	}
	offsets := strings.Split(ends[0], "-")
	if len(offsets) != 2 {
		return 0, 0, 0, errors.New("content-range offsets are invalid")
	}
	start, err1 := strconv.ParseInt(offsets[0], 10, 64)
	end, err2 := strconv.ParseInt(offsets[1], 10, 64)
	total, err3 := strconv.ParseInt(ends[1], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || start < 0 || end < start || total < 1 || end >= total {
		return 0, 0, 0, errors.New("content-range values are invalid")
	}
	return start, end, total, nil
}

func (m *Module) publicReceiver(receiver Receiver, r *http.Request) Receiver {
	token := receiver.Token
	receiver.Token = ""
	receiver.URL, _ = m.publicURL(r, "/receive/"+token)
	return receiver
}

func (m *Module) managementReceiver(receiver Receiver, r *http.Request) Receiver {
	token := receiver.Token
	receiver.Token = ""
	receiver.URL, _ = m.canonicalPublicURL(r, "/receive/"+token)
	return receiver
}

func (m *Module) writePublicShareJSON(w http.ResponseWriter, r *http.Request, share Share) {
	share.URL, _ = m.publicURL(r, "/share/"+r.PathValue("token"))
	writeJSON(w, http.StatusOK, share)
}

func (m *Module) publicURL(_ *http.Request, path string) (string, bool) {
	if m.publicBaseURLProvider != nil {
		if base := strings.TrimRight(strings.TrimSpace(m.publicBaseURLProvider()), "/"); base != "" {
			return base + path, true
		}
		return "", false
	}
	// A module used without an application resolver cannot safely infer an
	// authority from an untrusted Host header. A relative URL is a safe,
	// backwards-compatible fallback for existing share embedders.
	return path, true
}

func newPageNonce() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func dynamicPageCSP(nonce string) string {
	return "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; script-src 'nonce-" + nonce + "'; style-src 'nonce-" + nonce + "'; img-src 'self' data:; media-src 'self'; connect-src 'self'; form-action 'none'; object-src 'none'"
}

func (m *Module) canonicalPublicURL(r *http.Request, path string) (string, bool) {
	if m.publicBaseURLProvider == nil {
		return "", false
	}
	return m.publicURL(r, path)
}

func wantsJSON(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json")
}

func shareTotal(share Share) int64 {
	var total int64
	for _, file := range share.Files {
		total += file.Size
	}
	return total
}

func safeInlineMIME(value string) bool {
	mediaType := normalizedMIME(value)
	if safeImageMIME(mediaType) || safeVideoMIME(mediaType) {
		return true
	}
	switch mediaType {
	case "application/pdf", "text/plain", "text/csv", "text/tab-separated-values":
		return true
	default:
		return false
	}
}

func normalizedMIME(value string) string {
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		mediaType = strings.TrimSpace(strings.SplitN(value, ";", 2)[0])
	}
	return strings.ToLower(mediaType)
}

func previewImageMIME(value string) bool {
	return safeImageMIME(normalizedMIME(value))
}

func previewVideoMIME(value string) bool {
	return safeVideoMIME(normalizedMIME(value))
}

func safeImageMIME(value string) bool {
	switch value {
	case "image/jpeg", "image/png", "image/gif", "image/webp", "image/bmp":
		return true
	default:
		return false
	}
}

func safeVideoMIME(value string) bool {
	switch value {
	case "video/mp4", "video/webm", "video/ogg", "video/quicktime", "video/mpeg":
		return true
	default:
		return false
	}
}

func fileURL(base, fileID string, inline bool) string {
	path := strings.TrimRight(base, "/") + "/files/" + url.PathEscape(fileID)
	if inline {
		return path + "?disposition=inline"
	}
	return path
}

func urlEscape(value string) string {
	const chars = "0123456789ABCDEF"
	var result strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("-_.~", rune(c)) {
			result.WriteByte(c)
		} else {
			result.WriteByte('%')
			result.WriteByte(chars[c>>4])
			result.WriteByte(chars[c&15])
		}
	}
	return result.String()
}

func formatByteSize(size int64) string {
	if size < 0 {
		size = 0
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case size >= gb:
		return fmt.Sprintf("%.2f GB", float64(size)/float64(gb))
	case size >= mb:
		return fmt.Sprintf("%.1f MB", float64(size)/float64(mb))
	case size >= kb:
		return fmt.Sprintf("%.1f KB", float64(size)/float64(kb))
	default:
		return fmt.Sprintf("%d B", size)
	}
}

func formatExpiryISO(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func formatExpiryDisplay(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

var sharePage = template.Must(template.New("share").Funcs(template.FuncMap{
	"imageMIME":  previewImageMIME,
	"videoMIME":  previewVideoMIME,
	"inlineMIME": safeInlineMIME,
	"fileURL":    fileURL,
	"formatSize": formatByteSize,
	"shareTotal": shareTotal,
	"expiryISO":  formatExpiryISO,
	"expiryText": formatExpiryDisplay,
	"brandName":  func() string { return brand.Current().AppName },
}).Parse(`<!doctype html>
<html lang="zh-CN" data-theme="system">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<meta name="color-scheme" content="light dark">
<title>{{brandName}} · 局域网文件分享</title>
<style nonce="{{.Nonce}}">
*{box-sizing:border-box}
:root{
  --bg:#f5f5f7;
  --mesh-a:rgba(0,102,204,.09);
  --mesh-b:rgba(88,166,255,.08);
  --mesh-c:rgba(210,210,215,.22);
  --glass:rgba(255,255,255,.74);
  --glass-strong:rgba(255,255,255,.88);
  --glass-subtle:rgba(255,255,255,.56);
  --glass-border:rgba(255,255,255,.84);
  --hairline:rgba(29,29,31,.08);
  --glass-highlight:inset 0 1px 0 rgba(255,255,255,.94),inset 0 -1px 0 rgba(29,29,31,.03);
  --glass-shadow:0 10px 32px rgba(0,0,0,.06),0 1px 2px rgba(0,0,0,.04);
  --ink:#1d1d1f;
  --ink-secondary:#424245;
  --ink-muted:#6e6e73;
  --primary:#0066cc;
  --primary-focus:#0071e3;
  --primary-link:#0066cc;
  --primary-soft:rgba(0,102,204,.11);
  --on-primary:#ffffff;
  --media-bg:#e8e8ed;
  --badge-bg:rgba(29,29,31,.06);
  --warn-bg:rgba(178,92,0,.11);
  --warn-ink:#9a4e00;
}
@media (prefers-color-scheme:dark){
  :root:not([data-theme="light"]){
    --bg:#000000;
    --mesh-a:rgba(41,151,255,.14);
    --mesh-b:rgba(90,120,220,.10);
    --mesh-c:rgba(58,58,64,.24);
    --glass:rgba(39,39,41,.74);
    --glass-strong:rgba(42,42,44,.88);
    --glass-subtle:rgba(37,37,39,.60);
    --glass-border:rgba(255,255,255,.14);
    --hairline:rgba(255,255,255,.10);
    --glass-highlight:inset 0 1px 0 rgba(255,255,255,.16),inset 0 -1px 0 rgba(0,0,0,.28);
    --glass-shadow:0 14px 40px rgba(0,0,0,.44);
    --ink:#ffffff;
    --ink-secondary:#d2d2d7;
    --ink-muted:#a1a1a6;
    --primary:#0066cc;
    --primary-focus:#2997ff;
    --primary-link:#2997ff;
    --primary-soft:rgba(41,151,255,.18);
    --on-primary:#ffffff;
    --media-bg:#1c1c1e;
    --badge-bg:rgba(255,255,255,.09);
    --warn-bg:rgba(255,159,10,.16);
    --warn-ink:#ffb340;
  }
}
:root[data-theme="dark"]{
  --bg:#000000;
  --mesh-a:rgba(41,151,255,.14);
  --mesh-b:rgba(90,120,220,.10);
  --mesh-c:rgba(58,58,64,.24);
  --glass:rgba(39,39,41,.74);
  --glass-strong:rgba(42,42,44,.88);
  --glass-subtle:rgba(37,37,39,.60);
  --glass-border:rgba(255,255,255,.14);
  --hairline:rgba(255,255,255,.10);
  --glass-highlight:inset 0 1px 0 rgba(255,255,255,.16),inset 0 -1px 0 rgba(0,0,0,.28);
  --glass-shadow:0 14px 40px rgba(0,0,0,.44);
  --ink:#ffffff;
  --ink-secondary:#d2d2d7;
  --ink-muted:#a1a1a6;
  --primary:#0066cc;
  --primary-focus:#2997ff;
  --primary-link:#2997ff;
  --primary-soft:rgba(41,151,255,.18);
  --on-primary:#ffffff;
  --media-bg:#1c1c1e;
  --badge-bg:rgba(255,255,255,.09);
  --warn-bg:rgba(255,159,10,.16);
  --warn-ink:#ffb340;
}
html,body{margin:0;padding:0;min-height:100%}
body{
  font-family:"SF Pro Text","SF Pro Display",-apple-system,BlinkMacSystemFont,"PingFang SC","Hiragino Sans GB","Microsoft YaHei",system-ui,sans-serif;
  font-size:17px;
  font-weight:400;
  line-height:1.47;
  letter-spacing:-.015em;
  color:var(--ink);
  background:var(--bg);
  -webkit-font-smoothing:antialiased;
  -webkit-tap-highlight-color:transparent;
  position:relative;
}
body::before{
  content:"";
  position:fixed;
  inset:0;
  z-index:-1;
  pointer-events:none;
  background:
    radial-gradient(640px 420px at 14% -8%,var(--mesh-a),transparent 65%),
    radial-gradient(560px 440px at 88% 12%,var(--mesh-b),transparent 65%),
    radial-gradient(720px 500px at 50% 108%,var(--mesh-c),transparent 70%);
}
.shell{
  max-width:660px;
  margin:0 auto;
  padding:max(16px,env(safe-area-inset-top)) 16px max(32px,env(safe-area-inset-bottom));
}
.topbar{
  display:flex;
  align-items:center;
  justify-content:space-between;
  gap:10px;
  padding:8px 10px 8px 12px;
  margin-bottom:16px;
  border-radius:9999px;
  background:var(--glass);
  border:1px solid var(--glass-border);
  box-shadow:var(--glass-highlight),var(--glass-shadow);
  backdrop-filter:saturate(180%) blur(24px);
  -webkit-backdrop-filter:saturate(180%) blur(24px);
}
.brand{
  display:inline-flex;
  align-items:center;
  gap:9px;
  min-width:0;
  text-decoration:none;
  color:var(--ink);
}
.brand-mark{
  width:30px;
  height:30px;
  border-radius:9999px;
  display:inline-flex;
  align-items:center;
  justify-content:center;
  background:var(--primary-soft);
  color:var(--primary-link);
  flex-shrink:0;
}
.brand-name{
  font-size:15px;
  font-weight:600;
  letter-spacing:-.02em;
  white-space:nowrap;
}
.controls{
  display:inline-flex;
  align-items:center;
  gap:6px;
  flex-shrink:0;
}
.ctrl-btn{
  appearance:none;
  display:inline-flex;
  align-items:center;
  justify-content:center;
  gap:6px;
  min-height:36px;
  padding:0 12px;
  border-radius:9999px;
  border:1px solid var(--hairline);
  background:var(--glass-strong);
  color:var(--ink);
  font:600 13px/1 inherit;
  letter-spacing:-.01em;
  cursor:pointer;
  transition:transform .16s cubic-bezier(.22,1,.36,1),background-color .16s ease,border-color .16s ease;
}
.ctrl-btn:active{transform:scale(.95)}
.ctrl-btn:focus-visible{outline:2px solid var(--primary-focus);outline-offset:2px}
.theme-icon{display:none;align-items:center;justify-content:center}
:root[data-theme="system"] .icon-system,
:root[data-theme="light"] .icon-light,
:root[data-theme="dark"] .icon-dark{display:inline-flex}
.hero{
  padding:22px 20px;
  border-radius:22px;
  background:var(--glass);
  border:1px solid var(--glass-border);
  box-shadow:var(--glass-highlight),var(--glass-shadow);
  backdrop-filter:saturate(180%) blur(24px);
  -webkit-backdrop-filter:saturate(180%) blur(24px);
  margin-bottom:16px;
}
.hero h1{
  margin:0 0 6px;
  font-size:26px;
  font-weight:600;
  line-height:1.18;
  letter-spacing:-.028em;
}
.hero-sub{
  margin:0 0 14px;
  color:var(--ink-muted);
  font-size:14px;
  line-height:1.45;
}
.pills{
  display:flex;
  flex-wrap:wrap;
  gap:8px;
}
.pill{
  display:inline-flex;
  align-items:center;
  gap:6px;
  padding:6px 12px;
  border-radius:9999px;
  background:var(--badge-bg);
  border:1px solid var(--hairline);
  color:var(--ink-secondary);
  font-size:13px;
  font-weight:600;
  font-variant-numeric:tabular-nums;
}
.pill-accent{
  background:var(--primary-soft);
  border-color:transparent;
  color:var(--primary-link);
}
.files{
  list-style:none;
  padding:0;
  margin:0;
  display:flex;
  flex-direction:column;
  gap:14px;
}
.file-card{
  padding:18px;
  border-radius:20px;
  background:var(--glass);
  border:1px solid var(--glass-border);
  box-shadow:var(--glass-highlight),var(--glass-shadow);
  backdrop-filter:saturate(180%) blur(24px);
  -webkit-backdrop-filter:saturate(180%) blur(24px);
}
.file-head{
  display:flex;
  align-items:flex-start;
  gap:12px;
}
.file-icon{
  width:42px;
  height:42px;
  border-radius:12px;
  display:inline-flex;
  align-items:center;
  justify-content:center;
  background:var(--primary-soft);
  color:var(--primary-link);
  flex-shrink:0;
}
.file-info{min-width:0;flex:1}
.file-name{
  display:block;
  font-size:17px;
  font-weight:600;
  line-height:1.3;
  letter-spacing:-.02em;
  overflow-wrap:anywhere;
}
.meta{
  margin-top:4px;
  color:var(--ink-muted);
  font-size:13px;
  line-height:1.4;
  overflow-wrap:anywhere;
  font-variant-numeric:tabular-nums;
}
.media-preview{
  display:block;
  margin:14px 0 0;
  border-radius:14px;
  overflow:hidden;
  background:var(--media-bg);
  border:1px solid var(--hairline);
}
.media-preview img,.media-preview video{
  display:block;
  width:100%;
  max-width:100%;
  max-height:54vh;
  object-fit:contain;
  background:var(--media-bg);
}
.actions{
  display:flex;
  flex-wrap:wrap;
  gap:10px;
  margin-top:16px;
}
.btn{
  appearance:none;
  display:inline-flex;
  align-items:center;
  justify-content:center;
  gap:7px;
  min-height:44px;
  padding:10px 20px;
  border-radius:9999px;
  font-family:inherit;
  font-size:15px;
  font-weight:600;
  line-height:1;
  letter-spacing:-.015em;
  text-decoration:none;
  cursor:pointer;
  transition:transform .16s cubic-bezier(.22,1,.36,1),background-color .16s ease,border-color .16s ease;
}
.btn:active{transform:scale(.96)}
.btn:focus-visible{outline:2px solid var(--primary-focus);outline-offset:2px}
.btn-primary{
  background:var(--primary);
  color:var(--on-primary);
  border:1px solid transparent;
  flex:1 1 132px;
}
.btn-glass{
  background:var(--glass-strong);
  color:var(--ink);
  border:1px solid var(--hairline);
  flex:0 1 auto;
}
.btn[hidden]{display:none}
.share-status{
  margin:14px 0 0;
  padding:12px 16px;
  border-radius:14px;
  background:var(--warn-bg);
  color:var(--warn-ink);
  font-size:14px;
  font-weight:600;
}
.share-status:empty{display:none}
.page-footer{
  margin-top:18px;
  padding:16px 18px;
  border-radius:18px;
  background:var(--glass-subtle);
  border:1px solid var(--hairline);
  backdrop-filter:saturate(160%) blur(18px);
  -webkit-backdrop-filter:saturate(160%) blur(18px);
  color:var(--ink-muted);
  font-size:13px;
  line-height:1.5;
}
.footer-row{
  display:flex;
  align-items:center;
  gap:8px;
  color:var(--ink-secondary);
  font-weight:600;
  font-variant-numeric:tabular-nums;
}
.footer-note{margin:6px 0 0}
@media (min-width:560px){
  .shell{padding:24px 24px 40px}
  .hero{padding:26px 24px}
  .hero h1{font-size:30px}
  .file-card{padding:20px 22px}
  .btn-primary{flex:0 1 auto;min-width:136px}
}
@media (prefers-reduced-motion:reduce){
  .ctrl-btn,.btn{transition:none}
  .ctrl-btn:active,.btn:active{transform:none}
}
</style>
</head>
<body>
<div class="shell">
  <header class="topbar">
    <div class="brand">
      <span class="brand-mark" aria-hidden="true">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/></svg>
      </span>
      <span class="brand-name">{{brandName}}</span>
    </div>
    <div class="controls">
      <button id="lang-toggle" class="ctrl-btn" type="button" aria-label="Switch language">
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="10"/><path d="M2 12h20"/><path d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z"/></svg>
        <span id="lang-label">EN</span>
      </button>
      <button id="theme-toggle" class="ctrl-btn" type="button" aria-label="切换主题">
        <span class="theme-icon icon-system" aria-hidden="true"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M12 3v18"/><path d="M12 3a9 9 0 0 1 0 18z" fill="currentColor" stroke="none"/></svg></span>
        <span class="theme-icon icon-light" aria-hidden="true"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/></svg></span>
        <span class="theme-icon icon-dark" aria-hidden="true"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/></svg></span>
        <span id="theme-label">自动</span>
      </button>
    </div>
  </header>

  <main>
    <section class="hero">
      <h1 data-i18n="heading">局域网文件分享</h1>
      <p class="hero-sub" data-i18n="subtitle">来自 Windows 设备的局域网直连文件，点击即可保存或预览。</p>
      <div class="pills">
        <span class="pill pill-accent" id="file-count" data-count="{{len .Share.Files}}">{{len .Share.Files}} 个文件</span>
        <span class="pill">{{formatSize (shareTotal .Share)}}</span>
        <span class="pill" data-i18n="lanBadge">局域网直连</span>
      </div>
    </section>

    <ul class="files">
      {{range .Share.Files}}
      <li class="file-card">
        <div class="file-head">
          <span class="file-icon" aria-hidden="true">
            {{if imageMIME .MIMEType}}
            <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="3"/><circle cx="8.5" cy="8.5" r="1.5"/><path d="m21 15-5-5L5 21"/></svg>
            {{else if videoMIME .MIMEType}}
            <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="2" y="5" width="15" height="14" rx="2.5"/><path d="m17 9 5-3v12l-5-3z"/></svg>
            {{else}}
            <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/></svg>
            {{end}}
          </span>
          <div class="file-info">
            <strong class="file-name">{{.Name}}</strong>
            <div class="meta"><span class="file-size" data-bytes="{{.Size}}">{{formatSize .Size}}</span> · <span>{{.MIMEType}}</span></div>
          </div>
        </div>
        {{if imageMIME .MIMEType}}
        <a class="media-preview" target="_blank" rel="noopener" href="{{fileURL $.Base .ID true}}"><img loading="lazy" decoding="async" src="{{fileURL $.Base .ID true}}" alt="{{.Name}}"></a>
        {{end}}
        {{if videoMIME .MIMEType}}
        <div class="media-preview"><video controls preload="metadata" playsinline src="{{fileURL $.Base .ID true}}"></video></div>
        {{end}}
        <div class="actions">
          <a class="btn btn-primary" download href="{{fileURL $.Base .ID false}}">
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m7 10 5 5 5-5"/><path d="M12 15V3"/></svg>
            <span data-i18n="download">下载</span>
          </a>
          <a class="btn btn-glass" target="_blank" rel="noopener" href="{{if inlineMIME .MIMEType}}{{fileURL $.Base .ID true}}{{else}}{{fileURL $.Base .ID false}}{{end}}">
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/><path d="M15 3h6v6"/><path d="M10 14 21 3"/></svg>
            <span data-i18n="open">打开</span>
          </a>
          <button class="btn btn-glass" type="button" data-share data-url="{{fileURL $.Base .ID false}}" data-name="{{.Name}}" hidden>
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 12v8a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-8"/><path d="m16 6-4-4-4 4"/><path d="M12 2v13"/></svg>
            <span data-i18n="share">系统分享</span>
          </button>
        </div>
      </li>
      {{end}}
    </ul>

    <p id="share-status" class="share-status" aria-live="polite"></p>

    <footer class="page-footer">
      <div class="footer-row">
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="10"/><path d="M12 6v6l4 2"/></svg>
        <span data-i18n="expiresLabel">有效期至</span>
        <span id="expiry-time" data-expires="{{expiryISO .Share.ExpiresAt}}">{{expiryText .Share.ExpiresAt}}</span>
      </div>
      <p class="footer-note" data-i18n="lanNote">文件仅通过当前局域网点对点直传，不经过云端服务器。</p>
    </footer>
  </main>
</div>
<script nonce="{{.Nonce}}">
(function(){
  const memoryStorage=new Map();
  function storageGet(key){if(memoryStorage.has(key))return memoryStorage.get(key);try{if(typeof localStorage!=='undefined'){const value=localStorage.getItem(key);if(value!==null){memoryStorage.set(key,value);return value}}}catch(error){}return null}
  function storageSet(key,value){memoryStorage.set(key,value);try{if(typeof localStorage!=='undefined')localStorage.setItem(key,value)}catch(error){}}
  const i18n={
    zh:{
      pageTitle:'{{brandName}} · 局域网文件分享',
      heading:'局域网文件分享',
      subtitle:'来自 Windows 设备的局域网直连文件，点击即可保存或预览。',
      lanBadge:'局域网直连',
      download:'下载',
      open:'打开',
      share:'系统分享',
      expiresLabel:'有效期至',
      lanNote:'文件仅通过当前局域网点对点直传，不经过云端服务器。',
      shareUnavailable:'系统分享不可用，请使用打开或下载。',
      langSwitch:'EN',
      themeSystem:'自动',
      themeLight:'浅色',
      themeDark:'深色',
      themeAria:'切换外观主题',
      fileCount:n=>n+' 个文件'
    },
    en:{
      pageTitle:'{{brandName}} · Shared files',
      heading:'Shared files',
      subtitle:'Direct LAN transfer from your Windows device. Tap to download or preview.',
      lanBadge:'LAN Direct',
      download:'Download',
      open:'Open',
      share:'Share',
      expiresLabel:'Expires',
      lanNote:'Transferred directly over your local network with no cloud server.',
      shareUnavailable:'System share is unavailable here. Use Open or Download instead.',
      langSwitch:'中文',
      themeSystem:'Auto',
      themeLight:'Light',
      themeDark:'Dark',
      themeAria:'Switch appearance theme',
      fileCount:n=>n===1?'1 file':n+' files'
    }
  };
  const themes=['system','light','dark'];
  let lang=storageGet('localbridge-mobile-lang')==='en'?'en':'zh';
  let theme=themes.includes(storageGet('localbridge-mobile-theme'))?storageGet('localbridge-mobile-theme'):'system';
  const langBtn=document.querySelector('#lang-toggle');
  const langLabel=document.querySelector('#lang-label');
  const themeBtn=document.querySelector('#theme-toggle');
  const themeLabel=document.querySelector('#theme-label');
  const countEl=document.querySelector('#file-count');
  const expiryEl=document.querySelector('#expiry-time');
  const status=document.querySelector('#share-status');
  function applyTheme(){
    document.documentElement.dataset.theme=theme;
    const dict=i18n[lang];
    themeLabel.textContent=theme==='light'?dict.themeLight:theme==='dark'?dict.themeDark:dict.themeSystem;
    themeBtn.setAttribute('aria-label',dict.themeAria+': '+themeLabel.textContent);
  }
  function formatExpiry(){
    if(!expiryEl||!expiryEl.dataset.expires)return;
    const d=new Date(expiryEl.dataset.expires);
    if(isNaN(d.getTime()))return;
    try{
      expiryEl.textContent=d.toLocaleString(lang==='en'?'en-US':'zh-CN',{dateStyle:'medium',timeStyle:'short'});
    }catch(error){}
  }
  function applyLang(){
    const dict=i18n[lang];
    document.documentElement.lang=lang==='en'?'en':'zh-CN';
    document.title=dict.pageTitle;
    langLabel.textContent=dict.langSwitch;
    document.querySelectorAll('[data-i18n]').forEach(el=>{
      const key=el.dataset.i18n;
      if(dict[key])el.textContent=dict[key];
    });
    if(countEl){
      const n=parseInt(countEl.dataset.count||'0',10)||0;
      countEl.textContent=dict.fileCount(n);
    }
    applyTheme();
    formatExpiry();
  }
  langBtn.addEventListener('click',()=>{
    lang=lang==='zh'?'en':'zh';
    storageSet('localbridge-mobile-lang',lang);
    applyLang();
  });
  themeBtn.addEventListener('click',()=>{
    theme=themes[(themes.indexOf(theme)+1)%themes.length];
    storageSet('localbridge-mobile-theme',theme);
    applyTheme();
  });
  applyLang();
  const buttons=document.querySelectorAll('[data-share]');
  const supported=window.isSecureContext===true&&typeof navigator.share==='function';
  buttons.forEach(button=>{
    button.hidden=!supported;
    button.addEventListener('click',async()=>{
      const url=new URL(button.dataset.url,document.baseURI).href;
      try{
        if(typeof navigator.canShare==='function'&&!navigator.canShare({url}))throw new Error('This URL cannot be shared here.');
        await navigator.share({title:button.dataset.name,url});
      }catch(error){
        if(error&&error.name==='AbortError')return;
        status.textContent=i18n[lang].shareUnavailable;
      }
    });
  });
})();
</script>
</body>
</html>`))

var receiverPage = template.Must(template.New("receiver").Funcs(template.FuncMap{
	"expiryISO":  formatExpiryISO,
	"expiryText": formatExpiryDisplay,
	"brandName":  func() string { return brand.Current().AppName },
}).Parse(`<!doctype html>
<html lang="zh-CN" data-theme="system">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<meta name="color-scheme" content="light dark">
<title>{{brandName}} · 发送文件到 Windows</title>
<style nonce="{{.Nonce}}">
*{box-sizing:border-box}
:root{
  --bg:#f5f5f7;
  --mesh-a:rgba(0,102,204,.09);
  --mesh-b:rgba(88,166,255,.08);
  --mesh-c:rgba(210,210,215,.22);
  --glass:rgba(255,255,255,.74);
  --glass-strong:rgba(255,255,255,.88);
  --glass-subtle:rgba(255,255,255,.56);
  --glass-border:rgba(255,255,255,.84);
  --hairline:rgba(29,29,31,.08);
  --glass-highlight:inset 0 1px 0 rgba(255,255,255,.94),inset 0 -1px 0 rgba(29,29,31,.03);
  --glass-shadow:0 10px 32px rgba(0,0,0,.06),0 1px 2px rgba(0,0,0,.04);
  --ink:#1d1d1f;
  --ink-secondary:#424245;
  --ink-muted:#6e6e73;
  --primary:#0066cc;
  --primary-focus:#0071e3;
  --primary-link:#0066cc;
  --primary-soft:rgba(0,102,204,.11);
  --on-primary:#ffffff;
  --badge-bg:rgba(29,29,31,.06);
  --track-bg:rgba(29,29,31,.09);
  --success:#1d8348;
  --success-bg:rgba(29,131,72,.12);
  --warning:#9a4e00;
  --warning-bg:rgba(178,92,0,.12);
  --danger:#c92a2a;
  --danger-bg:rgba(201,42,42,.12);
}
@media (prefers-color-scheme:dark){
  :root:not([data-theme="light"]){
    --bg:#000000;
    --mesh-a:rgba(41,151,255,.14);
    --mesh-b:rgba(90,120,220,.10);
    --mesh-c:rgba(58,58,64,.24);
    --glass:rgba(39,39,41,.74);
    --glass-strong:rgba(42,42,44,.88);
    --glass-subtle:rgba(37,37,39,.60);
    --glass-border:rgba(255,255,255,.14);
    --hairline:rgba(255,255,255,.10);
    --glass-highlight:inset 0 1px 0 rgba(255,255,255,.16),inset 0 -1px 0 rgba(0,0,0,.28);
    --glass-shadow:0 14px 40px rgba(0,0,0,.44);
    --ink:#ffffff;
    --ink-secondary:#d2d2d7;
    --ink-muted:#a1a1a6;
    --primary:#0066cc;
    --primary-focus:#2997ff;
    --primary-link:#2997ff;
    --primary-soft:rgba(41,151,255,.18);
    --on-primary:#ffffff;
    --badge-bg:rgba(255,255,255,.09);
    --track-bg:rgba(255,255,255,.12);
    --success:#30d158;
    --success-bg:rgba(48,209,88,.16);
    --warning:#ffb340;
    --warning-bg:rgba(255,159,10,.16);
    --danger:#ff6961;
    --danger-bg:rgba(255,69,58,.18);
  }
}
:root[data-theme="dark"]{
  --bg:#000000;
  --mesh-a:rgba(41,151,255,.14);
  --mesh-b:rgba(90,120,220,.10);
  --mesh-c:rgba(58,58,64,.24);
  --glass:rgba(39,39,41,.74);
  --glass-strong:rgba(42,42,44,.88);
  --glass-subtle:rgba(37,37,39,.60);
  --glass-border:rgba(255,255,255,.14);
  --hairline:rgba(255,255,255,.10);
  --glass-highlight:inset 0 1px 0 rgba(255,255,255,.16),inset 0 -1px 0 rgba(0,0,0,.28);
  --glass-shadow:0 14px 40px rgba(0,0,0,.44);
  --ink:#ffffff;
  --ink-secondary:#d2d2d7;
  --ink-muted:#a1a1a6;
  --primary:#0066cc;
  --primary-focus:#2997ff;
  --primary-link:#2997ff;
  --primary-soft:rgba(41,151,255,.18);
  --on-primary:#ffffff;
  --badge-bg:rgba(255,255,255,.09);
  --track-bg:rgba(255,255,255,.12);
  --success:#30d158;
  --success-bg:rgba(48,209,88,.16);
  --warning:#ffb340;
  --warning-bg:rgba(255,159,10,.16);
  --danger:#ff6961;
  --danger-bg:rgba(255,69,58,.18);
}
html,body{margin:0;padding:0;min-height:100%}
body{
  font-family:"SF Pro Text","SF Pro Display",-apple-system,BlinkMacSystemFont,"PingFang SC","Hiragino Sans GB","Microsoft YaHei",system-ui,sans-serif;
  font-size:17px;
  font-weight:400;
  line-height:1.47;
  letter-spacing:-.015em;
  color:var(--ink);
  background:var(--bg);
  -webkit-font-smoothing:antialiased;
  -webkit-tap-highlight-color:transparent;
  position:relative;
}
body::before{
  content:"";
  position:fixed;
  inset:0;
  z-index:-1;
  pointer-events:none;
  background:
    radial-gradient(640px 420px at 14% -8%,var(--mesh-a),transparent 65%),
    radial-gradient(560px 440px at 88% 12%,var(--mesh-b),transparent 65%),
    radial-gradient(720px 500px at 50% 108%,var(--mesh-c),transparent 70%);
}
.sr-only{
  position:absolute;
  width:1px;
  height:1px;
  padding:0;
  margin:-1px;
  overflow:hidden;
  clip:rect(0,0,0,0);
  white-space:nowrap;
  border:0;
}
.shell{
  max-width:660px;
  margin:0 auto;
  padding:max(16px,env(safe-area-inset-top)) 16px max(32px,env(safe-area-inset-bottom));
}
.topbar{
  display:flex;
  align-items:center;
  justify-content:space-between;
  gap:10px;
  padding:8px 10px 8px 12px;
  margin-bottom:16px;
  border-radius:9999px;
  background:var(--glass);
  border:1px solid var(--glass-border);
  box-shadow:var(--glass-highlight),var(--glass-shadow);
  backdrop-filter:saturate(180%) blur(24px);
  -webkit-backdrop-filter:saturate(180%) blur(24px);
}
.brand{
  display:inline-flex;
  align-items:center;
  gap:9px;
  min-width:0;
  color:var(--ink);
}
.brand-mark{
  width:30px;
  height:30px;
  border-radius:9999px;
  display:inline-flex;
  align-items:center;
  justify-content:center;
  background:var(--primary-soft);
  color:var(--primary-link);
  flex-shrink:0;
}
.brand-name{
  font-size:15px;
  font-weight:600;
  letter-spacing:-.02em;
  white-space:nowrap;
}
.controls{
  display:inline-flex;
  align-items:center;
  gap:6px;
  flex-shrink:0;
}
.ctrl-btn{
  appearance:none;
  display:inline-flex;
  align-items:center;
  justify-content:center;
  gap:6px;
  min-height:36px;
  padding:0 12px;
  border-radius:9999px;
  border:1px solid var(--hairline);
  background:var(--glass-strong);
  color:var(--ink);
  font:600 13px/1 inherit;
  letter-spacing:-.01em;
  cursor:pointer;
  transition:transform .16s cubic-bezier(.22,1,.36,1),background-color .16s ease,border-color .16s ease;
}
.ctrl-btn:active{transform:scale(.95)}
.ctrl-btn:focus-visible{outline:2px solid var(--primary-focus);outline-offset:2px}
.theme-icon{display:none;align-items:center;justify-content:center}
:root[data-theme="system"] .icon-system,
:root[data-theme="light"] .icon-light,
:root[data-theme="dark"] .icon-dark{display:inline-flex}
.panel{
  padding:22px 20px;
  border-radius:22px;
  background:var(--glass);
  border:1px solid var(--glass-border);
  box-shadow:var(--glass-highlight),var(--glass-shadow);
  backdrop-filter:saturate(180%) blur(24px);
  -webkit-backdrop-filter:saturate(180%) blur(24px);
}
.panel h1{
  margin:0 0 6px;
  font-size:26px;
  font-weight:600;
  line-height:1.18;
  letter-spacing:-.028em;
}
.panel-sub{
  margin:0 0 18px;
  color:var(--ink-muted);
  font-size:14px;
  line-height:1.45;
}
.dropzone{
  display:flex;
  flex-direction:column;
  align-items:center;
  justify-content:center;
  text-align:center;
  gap:8px;
  min-height:164px;
  padding:24px 18px;
  border-radius:18px;
  background:var(--glass-subtle);
  border:1.5px dashed var(--hairline);
  cursor:pointer;
  transition:transform .16s cubic-bezier(.22,1,.36,1),background-color .16s ease,border-color .16s ease;
}
.dropzone:active{transform:scale(.985)}
.dropzone:focus-within{outline:2px solid var(--primary-focus);outline-offset:2px}
.dropzone.is-dragover{
  border-color:var(--primary-focus);
  background:var(--primary-soft);
}
.dropzone.is-disabled{
  opacity:.6;
  pointer-events:none;
}
.drop-emblem{
  width:52px;
  height:52px;
  border-radius:9999px;
  display:inline-flex;
  align-items:center;
  justify-content:center;
  background:var(--primary-soft);
  color:var(--primary-link);
}
.drop-title{
  font-size:17px;
  font-weight:600;
  letter-spacing:-.02em;
  color:var(--ink);
}
.drop-hint{
  font-size:13px;
  color:var(--ink-muted);
  max-width:360px;
}
.queue-section{
  margin-top:18px;
}
.queue-section[hidden]{display:none}
.queue-head{
  display:flex;
  align-items:center;
  justify-content:space-between;
  gap:10px;
  margin-bottom:10px;
}
.queue-summary{
  font-size:14px;
  font-weight:600;
  color:var(--ink-secondary);
  font-variant-numeric:tabular-nums;
}
.clear-btn{
  appearance:none;
  min-height:34px;
  padding:0 12px;
  border-radius:9999px;
  border:1px solid var(--hairline);
  background:var(--glass-strong);
  color:var(--ink-secondary);
  font:600 13px/1 inherit;
  cursor:pointer;
  transition:transform .16s cubic-bezier(.22,1,.36,1);
}
.clear-btn:active{transform:scale(.95)}
.clear-btn:disabled{opacity:.45;cursor:not-allowed}
.clear-btn:focus-visible{outline:2px solid var(--primary-focus);outline-offset:2px}
.queue-list{
  list-style:none;
  padding:0;
  margin:0;
  display:flex;
  flex-direction:column;
  gap:10px;
}
.queue-item{
  padding:14px;
  border-radius:16px;
  background:var(--glass-strong);
  border:1px solid var(--hairline);
}
.queue-top{
  display:flex;
  align-items:flex-start;
  justify-content:space-between;
  gap:10px;
}
.queue-meta-wrap{min-width:0;flex:1}
.queue-name{
  display:block;
  font-size:15px;
  font-weight:600;
  line-height:1.32;
  letter-spacing:-.015em;
  overflow-wrap:anywhere;
}
.queue-sub{
  display:flex;
  flex-wrap:wrap;
  align-items:center;
  gap:8px;
  margin-top:5px;
  font-size:13px;
  color:var(--ink-muted);
  font-variant-numeric:tabular-nums;
}
.status-badge{
  display:inline-flex;
  align-items:center;
  padding:3px 9px;
  border-radius:9999px;
  font-size:12px;
  font-weight:600;
  line-height:1.3;
  background:var(--badge-bg);
  color:var(--ink-secondary);
  font-variant-numeric:tabular-nums;
}
.status-badge.is-waiting{background:var(--warning-bg);color:var(--warning)}
.status-badge.is-uploading{background:var(--primary-soft);color:var(--primary-link)}
.status-badge.is-done{background:var(--success-bg);color:var(--success)}
.status-badge.is-failed{background:var(--danger-bg);color:var(--danger)}
.remove-btn{
  appearance:none;
  width:32px;
  height:32px;
  border-radius:9999px;
  border:1px solid var(--hairline);
  background:transparent;
  color:var(--ink-muted);
  display:inline-flex;
  align-items:center;
  justify-content:center;
  cursor:pointer;
  flex-shrink:0;
  transition:transform .16s cubic-bezier(.22,1,.36,1),background-color .16s ease;
}
.remove-btn:active{transform:scale(.92)}
.remove-btn:focus-visible{outline:2px solid var(--primary-focus);outline-offset:2px}
.remove-btn[hidden]{display:none}
progress{
  appearance:none;
  -webkit-appearance:none;
  width:100%;
  border:0;
  border-radius:9999px;
  overflow:hidden;
  background:var(--track-bg);
  display:block;
}
progress::-webkit-progress-bar{background:var(--track-bg);border-radius:9999px}
progress::-webkit-progress-value{background:var(--primary);border-radius:9999px;transition:width .18s ease}
progress::-moz-progress-bar{background:var(--primary);border-radius:9999px}
.item-progress{height:6px;margin-top:10px}
.item-progress.is-done::-webkit-progress-value{background:var(--success)}
.item-progress.is-done::-moz-progress-bar{background:var(--success)}
.item-progress.is-failed::-webkit-progress-value{background:var(--danger)}
.item-progress.is-failed::-moz-progress-bar{background:var(--danger)}
.overall-progress{height:8px;margin-top:14px}
.overall-progress[hidden]{display:none}
.status-banner{
  margin:14px 0 0;
  padding:12px 14px;
  border-radius:14px;
  background:var(--badge-bg);
  color:var(--ink-secondary);
  font-size:14px;
  font-weight:600;
  line-height:1.42;
  overflow-wrap:anywhere;
}
.status-banner:empty{display:none}
.status-banner.is-success{background:var(--success-bg);color:var(--success)}
.status-banner.is-warning{background:var(--warning-bg);color:var(--warning)}
.status-banner.is-error{background:var(--danger-bg);color:var(--danger)}
.send-wrap{margin-top:18px}
.btn{
  appearance:none;
  display:inline-flex;
  align-items:center;
  justify-content:center;
  gap:8px;
  min-height:48px;
  width:100%;
  padding:12px 24px;
  border-radius:9999px;
  border:1px solid transparent;
  font-family:inherit;
  font-size:16px;
  font-weight:600;
  line-height:1;
  letter-spacing:-.015em;
  cursor:pointer;
  transition:transform .16s cubic-bezier(.22,1,.36,1),opacity .16s ease,background-color .16s ease;
}
.btn:active{transform:scale(.96)}
.btn:focus-visible{outline:2px solid var(--primary-focus);outline-offset:2px}
.btn-primary{background:var(--primary);color:var(--on-primary)}
.btn:disabled{opacity:.52;cursor:not-allowed;transform:none}
.page-footer{
  margin-top:16px;
  padding:16px 18px;
  border-radius:18px;
  background:var(--glass-subtle);
  border:1px solid var(--hairline);
  backdrop-filter:saturate(160%) blur(18px);
  -webkit-backdrop-filter:saturate(160%) blur(18px);
  color:var(--ink-muted);
  font-size:13px;
  line-height:1.5;
}
.footer-row{
  display:flex;
  align-items:center;
  gap:8px;
  color:var(--ink-secondary);
  font-weight:600;
  font-variant-numeric:tabular-nums;
}
.footer-note{margin:6px 0 0}
@media (min-width:560px){
  .shell{padding:24px 24px 40px}
  .panel{padding:26px 24px}
  .panel h1{font-size:30px}
}
@media (prefers-reduced-motion:reduce){
  .ctrl-btn,.dropzone,.clear-btn,.remove-btn,.btn,progress::-webkit-progress-value{transition:none}
  .ctrl-btn:active,.dropzone:active,.clear-btn:active,.remove-btn:active,.btn:active{transform:none}
}
</style>
</head>
<body>
<div class="shell">
  <header class="topbar">
    <div class="brand">
      <span class="brand-mark" aria-hidden="true">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/></svg>
      </span>
      <span class="brand-name">{{brandName}}</span>
    </div>
    <div class="controls">
      <button id="lang-toggle" class="ctrl-btn" type="button" aria-label="Switch language">
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="10"/><path d="M2 12h20"/><path d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z"/></svg>
        <span id="lang-label">EN</span>
      </button>
      <button id="theme-toggle" class="ctrl-btn" type="button" aria-label="切换主题">
        <span class="theme-icon icon-system" aria-hidden="true"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M12 3v18"/><path d="M12 3a9 9 0 0 1 0 18z" fill="currentColor" stroke="none"/></svg></span>
        <span class="theme-icon icon-light" aria-hidden="true"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/></svg></span>
        <span class="theme-icon icon-dark" aria-hidden="true"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/></svg></span>
        <span id="theme-label">自动</span>
      </button>
    </div>
  </header>

  <main>
    <section class="panel">
      <h1 data-i18n="heading">发送文件到 Windows</h1>
      <p class="panel-sub" data-i18n="subtitle">选择或拖入任意文件，通过当前局域网分片直传至 Windows 设备。</p>

      <label id="dropzone" class="dropzone" for="files">
        <input id="files" class="sr-only" type="file" multiple>
        <span class="drop-emblem" aria-hidden="true">
          <svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m17 8-5-5-5 5"/><path d="M12 3v12"/></svg>
        </span>
        <span class="drop-title" data-i18n="dropTitle">轻点选择文件或拖放至此</span>
        <span class="drop-hint" data-i18n="dropHint">支持多选 · 照片、视频与文档均以原画质流式发送</span>
      </label>

      <section id="queue-section" class="queue-section" hidden>
        <div class="queue-head">
          <span id="queue-summary" class="queue-summary"></span>
          <button id="clear-queue" class="clear-btn" type="button" data-i18n="clearQueue">清空</button>
        </div>
        <ul id="file-list" class="queue-list"></ul>
      </section>

      <progress id="progress" class="overall-progress" value="0" max="1" hidden></progress>
      <p id="status" class="status-banner" aria-live="polite"></p>

      <div class="send-wrap">
        <button id="send" class="btn btn-primary" type="button">
          <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M22 2 11 13"/><path d="m22 2-7 20-4-9-9-4z"/></svg>
          <span id="send-label" data-i18n="sendBtn">开始发送</span>
        </button>
      </div>
    </section>

    <footer class="page-footer">
      {{if not .ExpiresAt.IsZero}}
      <div class="footer-row">
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="10"/><path d="M12 6v6l4 2"/></svg>
        <span data-i18n="expiresLabel">接收链接有效期至</span>
        <span id="expiry-time" data-expires="{{expiryISO .ExpiresAt}}">{{expiryText .ExpiresAt}}</span>
      </div>
      {{end}}
      <p class="footer-note" data-i18n="lanNote">支持 4 MB 分片与断点续传，文件仅在当前局域网内直传。</p>
    </footer>
  </main>
</div>
<script nonce="{{.Nonce}}">
const base={{.Base}}; const chunk=4*1024*1024; const input=document.querySelector('#files'); const status=document.querySelector('#status'); const progress=document.querySelector('#progress');
const dropzone=document.querySelector('#dropzone'); const queueSection=document.querySelector('#queue-section'); const queueSummary=document.querySelector('#queue-summary'); const fileList=document.querySelector('#file-list'); const clearBtn=document.querySelector('#clear-queue'); const sendBtn=document.querySelector('#send'); const sendLabel=document.querySelector('#send-label'); const langBtn=document.querySelector('#lang-toggle'); const langLabel=document.querySelector('#lang-label'); const themeBtn=document.querySelector('#theme-toggle'); const themeLabel=document.querySelector('#theme-label'); const expiryEl=document.querySelector('#expiry-time');
const memoryStorage=new Map();
function storageGet(key){if(memoryStorage.has(key))return memoryStorage.get(key);try{if(typeof localStorage!=='undefined'){const value=localStorage.getItem(key);if(value!==null){memoryStorage.set(key,value);return value}}}catch(error){}return null}
function storageSet(key,value){memoryStorage.set(key,value);try{if(typeof localStorage!=='undefined')localStorage.setItem(key,value)}catch(error){}}
function storageRemove(key){memoryStorage.delete(key);try{if(typeof localStorage!=='undefined')localStorage.removeItem(key)}catch(error){}}
function utf8Bytes(value){if(typeof TextEncoder!=='undefined'){try{return new TextEncoder().encode(value)}catch(error){}}const bytes=[];for(let i=0;i<value.length;i++){let code=value.charCodeAt(i);if(code>=0xd800&&code<=0xdbff&&i+1<value.length){const low=value.charCodeAt(i+1);if(low>=0xdc00&&low<=0xdfff){code=0x10000+((code-0xd800)<<10)+(low-0xdc00);i++}else code=0xfffd}else if(code>=0xdc00&&code<=0xdfff)code=0xfffd;if(code<=0x7f)bytes.push(code);else if(code<=0x7ff)bytes.push(0xc0|(code>>6),0x80|(code&0x3f));else if(code<=0xffff)bytes.push(0xe0|(code>>12),0x80|((code>>6)&0x3f),0x80|(code&0x3f));else bytes.push(0xf0|(code>>18),0x80|((code>>12)&0x3f),0x80|((code>>6)&0x3f),0x80|(code&0x3f))}return new Uint8Array(bytes)}
function hexBytes(value){return [...new Uint8Array(value)].map(x=>x.toString(16).padStart(2,'0')).join('')}
async function sha256Hex(value){try{if(typeof crypto==='undefined'||!crypto.subtle||typeof crypto.subtle.digest!=='function')return '';return hexBytes(await crypto.subtle.digest('SHA-256',utf8Bytes(value)))}catch(error){return ''}}
function hex32(value){return(value>>>0).toString(16).padStart(8,'0')}
function stableHash128(value){let h1=1779033703,h2=3144134277,h3=1013904242,h4=2773480762;for(let i=0;i<value.length;i++){const code=value.charCodeAt(i);h1=h2^Math.imul(h1^code,597399067);h2=h3^Math.imul(h2^code,2869860233);h3=h4^Math.imul(h3^code,951274213);h4=h1^Math.imul(h4^code,2716044179)}h1=Math.imul(h3^(h1>>>18),597399067);h2=Math.imul(h4^(h2>>>22),2869860233);h3=Math.imul(h1^(h3>>>17),951274213);h4=Math.imul(h2^(h4>>>19),2716044179);return hex32(h1)+hex32(h2)+hex32(h3)+hex32(h4)}
function boundedPart(value){value=String(value);return value.length+':'+value}
function fileDescriptor(file){return 'file-v1|base='+boundedPart(base)+'|name='+boundedPart(file.name)+'|size='+String(file.size)+'|modified='+String(file.lastModified)}
function compatibleFileIdentity(file){return base+'|'+file.name+'|'+file.size+'|'+file.lastModified}
async function uploadKey(file){const digest=await sha256Hex(compatibleFileIdentity(file));return digest?'lb-'+digest:'lb-fallback128-'+stableHash128(fileDescriptor(file))}
function randomHex(length){const bytes=new Uint8Array(length);let filled=false;try{if(typeof crypto!=='undefined'&&typeof crypto.getRandomValues==='function'){crypto.getRandomValues(bytes);filled=true}}catch(error){}if(!filled)for(let i=0;i<bytes.length;i++)bytes[i]=Math.floor(Math.random()*256);return hexBytes(bytes)}
async function sessionBatch(files){const compatibleDescriptor=files.map(file=>file.name+'|'+file.size+'|'+file.lastModified).sort().join('\n');const fallbackDescriptor='session-v1|base='+boundedPart(base)+'|files='+files.map(file=>boundedPart(fileDescriptor(file))).sort().join('|');const strong=await sha256Hex(base+'|'+compatibleDescriptor);const fingerprint=strong||stableHash128(fallbackDescriptor);const storageKey='localbridge-session:'+fingerprint;const saved=storageGet(storageKey);if(saved)return{id:saved,key:storageKey};const id='lb-session-'+randomHex(16);storageSet(storageKey,id);return{id,key:storageKey}}
const i18n={
  zh:{
    pageTitle:'{{brandName}} · 发送文件到 Windows',
    heading:'发送文件到 Windows',
    subtitle:'选择或拖入任意文件，通过当前局域网分片直传至 Windows 设备。',
    dropTitle:'轻点选择文件或拖放至此',
    dropHint:'支持多选 · 照片、视频与文档均以原画质流式发送',
    clearQueue:'清空',
    sendBtn:'开始发送',
    sendingBtn:'正在发送…',
    retryBtn:'重试 / 继续发送',
    expiresLabel:'接收链接有效期至',
    lanNote:'支持 4 MB 分片与断点续传，文件仅在当前局域网内直传。',
    langSwitch:'EN',
    themeSystem:'自动',
    themeLight:'浅色',
    themeDark:'深色',
    themeAria:'切换外观主题',
    removeAria:'移除文件',
    chooseAtLeastOne:'请先选择至少一个文件。',
    queueSummary:(n,sz)=>'已选择 '+n+' 个文件 · 共 '+sz,
    badgeReady:'待发送',
    badgeWaiting:'等待 Windows 批准',
    badgeUploading:p=>'上传中 '+p+'%',
    badgeDone:'已完成',
    badgeFailed:'失败',
    waitingStatus:name=>'等待 Windows 批准：'+name,
    sendingStatus:name=>'正在发送：'+name,
    doneStatus:'传输完成，所有文件已送达 Windows。',
    failedStatus:msg=>'传输失败：'+msg,
    expiredErr:'上传请求已过期或被移除。',
    rejectedErr:'Windows 端已拒绝接收该文件。',
    genericErr:'上传请求失败。'
  },
  en:{
    pageTitle:'{{brandName}} · Send files to Windows',
    heading:'Send files to Windows',
    subtitle:'Choose or drop any files to stream over your local network in resumable chunks.',
    dropTitle:'Tap to choose files or drop here',
    dropHint:'Multiple files supported · Photos, videos & documents sent at full quality',
    clearQueue:'Clear',
    sendBtn:'Send files',
    sendingBtn:'Sending…',
    retryBtn:'Retry / Resume',
    expiresLabel:'Receive link expires',
    lanNote:'4 MB chunked streaming with automatic resume over your local network only.',
    langSwitch:'中文',
    themeSystem:'Auto',
    themeLight:'Light',
    themeDark:'Dark',
    themeAria:'Switch appearance theme',
    removeAria:'Remove file',
    chooseAtLeastOne:'Choose at least one file first.',
    queueSummary:(n,sz)=>(n===1?'1 file selected':n+' files selected')+' · '+sz,
    badgeReady:'Ready',
    badgeWaiting:'Waiting for Windows approval',
    badgeUploading:p=>'Uploading '+p+'%',
    badgeDone:'Done',
    badgeFailed:'Failed',
    waitingStatus:name=>'Waiting for approval on Windows: '+name,
    sendingStatus:name=>'Sending '+name,
    doneStatus:'Transfer complete.',
    failedStatus:msg=>'Transfer failed: '+msg,
    expiredErr:'Upload request expired or was removed.',
    rejectedErr:'Upload was rejected on Windows.',
    genericErr:'Upload request failed.'
  }
};
const themes=['system','light','dark'];
let lang=storageGet('localbridge-mobile-lang')==='en'?'en':'zh';
let theme=themes.includes(storageGet('localbridge-mobile-theme'))?storageGet('localbridge-mobile-theme'):'system';
let queueItems=[];
let uploading=false;
let activeItem=null;
let activeCompletedBytes=0;
let activeTotalBytes=0;
let activeIndex=0;
let activeCount=0;
let lastStatus={kind:'',tone:''};
function formatSize(bytes){
  if(!bytes||bytes<0)return '0 B';
  if(bytes>=1073741824)return (bytes/1073741824).toFixed(2)+' GB';
  if(bytes>=1048576)return (bytes/1048576).toFixed(1)+' MB';
  if(bytes>=1024)return (bytes/1024).toFixed(1)+' KB';
  return bytes+' B';
}
function setStatus(text,tone,kind,arg){
  status.textContent=text||'';
  status.className='status-banner'+(tone?' is-'+tone:'');
  lastStatus={kind:kind||'',tone:tone||'',arg:arg||''};
}
function renderBadge(item){
  const dict=i18n[lang];
  let label=dict.badgeReady;
  let cls='status-badge';
  if(item.state==='waiting'){label=dict.badgeWaiting;cls+=' is-waiting'}
  else if(item.state==='uploading'){label=dict.badgeUploading(item.pct);cls+=' is-uploading'}
  else if(item.state==='done'){label=dict.badgeDone;cls+=' is-done'}
  else if(item.state==='failed'){label=dict.badgeFailed;cls+=' is-failed'}
  item.badgeEl.textContent=label;
  item.badgeEl.className=cls;
  item.progressEl.className='item-progress'+(item.state==='done'?' is-done':item.state==='failed'?' is-failed':'');
}
function updateItemProgress(item,state,ratio){
  if(!item)return;
  item.state=state;
  const clamped=Math.max(0,Math.min(1,ratio||0));
  item.pct=Math.round(clamped*100);
  item.progressEl.value=clamped;
  renderBadge(item);
}
function updateQueueSummary(){
  const dict=i18n[lang];
  if(!queueItems.length){
    queueSection.hidden=true;
    return;
  }
  queueSection.hidden=false;
  const total=queueItems.reduce((sum,it)=>sum+it.file.size,0);
  queueSummary.textContent=dict.queueSummary(queueItems.length,formatSize(total));
  const hasRetry=queueItems.some(it=>it.state==='failed');
  if(!uploading)sendLabel.textContent=hasRetry?dict.retryBtn:dict.sendBtn;
}
function renderQueue(){
  fileList.textContent='';
  queueItems.forEach((item,idx)=>{
    const li=document.createElement('li');
    li.className='queue-item';
    const top=document.createElement('div');
    top.className='queue-top';
    const wrap=document.createElement('div');
    wrap.className='queue-meta-wrap';
    const nameEl=document.createElement('strong');
    nameEl.className='queue-name';
    nameEl.textContent=item.file.name;
    const sub=document.createElement('div');
    sub.className='queue-sub';
    const sizeEl=document.createElement('span');
    sizeEl.textContent=formatSize(item.file.size);
    const badgeEl=document.createElement('span');
    badgeEl.className='status-badge';
    sub.appendChild(sizeEl);
    sub.appendChild(badgeEl);
    wrap.appendChild(nameEl);
    wrap.appendChild(sub);
    const removeBtn=document.createElement('button');
    removeBtn.type='button';
    removeBtn.className='remove-btn';
    removeBtn.textContent='×';
    removeBtn.setAttribute('aria-label',i18n[lang].removeAria);
    removeBtn.hidden=uploading;
    removeBtn.addEventListener('click',()=>{
      if(uploading)return;
      queueItems.splice(idx,1);
      input.value='';
      renderQueue();
      if(!queueItems.length){progress.hidden=true;setStatus('','','','')}
    });
    top.appendChild(wrap);
    top.appendChild(removeBtn);
    const prog=document.createElement('progress');
    prog.className='item-progress';
    prog.max=1;
    prog.value=item.state==='done'?1:(item.pct||0)/100;
    item.badgeEl=badgeEl;
    item.progressEl=prog;
    item.removeEl=removeBtn;
    renderBadge(item);
    li.appendChild(top);
    li.appendChild(prog);
    fileList.appendChild(li);
  });
  updateQueueSummary();
}
function setFiles(files){
  queueItems=[...files].map(file=>({file,state:'ready',pct:0,badgeEl:null,progressEl:null,removeEl:null}));
  progress.hidden=true;
  progress.value=0;
  setStatus('','','','');
  renderQueue();
}
function applyTheme(){
  document.documentElement.dataset.theme=theme;
  const dict=i18n[lang];
  themeLabel.textContent=theme==='light'?dict.themeLight:theme==='dark'?dict.themeDark:dict.themeSystem;
  themeBtn.setAttribute('aria-label',dict.themeAria+': '+themeLabel.textContent);
}
function formatExpiry(){
  if(!expiryEl||!expiryEl.dataset.expires)return;
  const d=new Date(expiryEl.dataset.expires);
  if(isNaN(d.getTime()))return;
  try{expiryEl.textContent=d.toLocaleString(lang==='en'?'en-US':'zh-CN',{dateStyle:'medium',timeStyle:'short'})}catch(error){}
}
function applyLang(){
  const dict=i18n[lang];
  document.documentElement.lang=lang==='en'?'en':'zh-CN';
  document.title=dict.pageTitle;
  langLabel.textContent=dict.langSwitch;
  document.querySelectorAll('[data-i18n]').forEach(el=>{
    const key=el.dataset.i18n;
    if(dict[key])el.textContent=dict[key];
  });
  if(uploading)sendLabel.textContent=dict.sendingBtn;
  queueItems.forEach(item=>{
    if(item.badgeEl)renderBadge(item);
    if(item.removeEl)item.removeEl.setAttribute('aria-label',dict.removeAria);
  });
  updateQueueSummary();
  if(lastStatus.kind==='choose')setStatus(dict.chooseAtLeastOne,lastStatus.tone,'choose','');
  else if(lastStatus.kind==='waiting')setStatus(dict.waitingStatus(lastStatus.arg),lastStatus.tone,'waiting',lastStatus.arg);
  else if(lastStatus.kind==='sending')setStatus(dict.sendingStatus(lastStatus.arg),lastStatus.tone,'sending',lastStatus.arg);
  else if(lastStatus.kind==='done')setStatus(dict.doneStatus,lastStatus.tone,'done','');
  else if(lastStatus.kind==='failed')setStatus(dict.failedStatus(lastStatus.arg),lastStatus.tone,'failed',lastStatus.arg);
  applyTheme();
  formatExpiry();
}
langBtn.addEventListener('click',()=>{lang=lang==='zh'?'en':'zh';storageSet('localbridge-mobile-lang',lang);applyLang()});
themeBtn.addEventListener('click',()=>{theme=themes[(themes.indexOf(theme)+1)%themes.length];storageSet('localbridge-mobile-theme',theme);applyTheme()});
applyLang();
input.addEventListener('change',()=>{if(!uploading&&input.files&&input.files.length)setFiles(input.files)});
['dragenter','dragover'].forEach(ev=>dropzone.addEventListener(ev,e=>{e.preventDefault();if(!uploading)dropzone.classList.add('is-dragover')}));
['dragleave','dragend'].forEach(ev=>dropzone.addEventListener(ev,()=>dropzone.classList.remove('is-dragover')));
dropzone.addEventListener('drop',e=>{e.preventDefault();dropzone.classList.remove('is-dragover');if(!uploading&&e.dataTransfer&&e.dataTransfer.files&&e.dataTransfer.files.length)setFiles(e.dataTransfer.files)});
clearBtn.addEventListener('click',()=>{if(uploading)return;input.value='';setFiles([])});
async function waitForApproval(upload){while(upload.status==='pending'){updateItemProgress(activeItem,'waiting',0);setStatus(i18n[lang].waitingStatus(upload.name),'warning','waiting',upload.name); await new Promise(resolve=>setTimeout(resolve,1500)); const response=await fetch(base+'/uploads/'+encodeURIComponent(upload.id),{cache:'no-store'}); if(!response.ok) throw new Error(i18n[lang].expiredErr); upload=await response.json();} if(upload.status==='rejected') throw new Error(i18n[lang].rejectedErr); if(upload.status==='failed') throw new Error(upload.error||i18n[lang].genericErr); return upload}
async function sendFile(file,sessionID){const key=await uploadKey(file);const storageKey='localbridge-upload:'+key;let upload=null;const saved=storageGet(storageKey);if(saved){const stateResponse=await fetch(base+'/uploads/'+encodeURIComponent(saved),{cache:'no-store'});if(stateResponse.ok)upload=await stateResponse.json();if(upload&&(upload.status==='failed'||upload.status==='rejected')){storageRemove(storageKey);upload=null}}if(!upload){const startResponse=await fetch(base+'/uploads',{method:'POST',headers:{'Content-Type':'application/json','Idempotency-Key':key},body:JSON.stringify({name:file.name,size:file.size,session_id:sessionID})});if(!startResponse.ok)throw new Error(await startResponse.text());upload=await startResponse.json();storageSet(storageKey,upload.id)}upload=await waitForApproval(upload);updateItemProgress(activeItem,'uploading',file.size>0?upload.received_bytes/file.size:1);setStatus(i18n[lang].sendingStatus(file.name),'','sending',file.name);for(let offset=upload.received_bytes;offset<file.size;){const end=Math.min(offset+chunk,file.size);const part=await file.slice(offset,end).arrayBuffer();const response=await fetch(base+'/uploads/'+upload.id,{method:'PUT',headers:{'Content-Range':'bytes '+offset+'-'+(end-1)+'/'+file.size},body:part});if(!response.ok)throw new Error(await response.text());const state=await response.json();offset=state.received_bytes;const itemRatio=file.size>0?offset/file.size:1;updateItemProgress(activeItem,'uploading',itemRatio);progress.value=activeTotalBytes>0?(activeCompletedBytes+offset)/activeTotalBytes:(activeIndex+itemRatio)/Math.max(1,activeCount)}storageRemove(storageKey)}
sendBtn.onclick=async()=>{
  if(uploading)return;
  if(!queueItems.length&&input.files&&input.files.length)setFiles(input.files);
  const files=queueItems.map(it=>it.file);
  if(!files.length){setStatus(i18n[lang].chooseAtLeastOne,'warning','choose','');return}
  uploading=true;
  sendBtn.disabled=true;
  clearBtn.disabled=true;
  dropzone.classList.add('is-disabled');
  sendLabel.textContent=i18n[lang].sendingBtn;
  queueItems.forEach(it=>{if(it.removeEl)it.removeEl.hidden=true});
  progress.hidden=false;
  const totalBytes=files.reduce((sum,f)=>sum+f.size,0);
  let completedBytes=0;
  activeTotalBytes=totalBytes;
  activeCount=files.length;
  const batch=await sessionBatch(files);
  try{
    for(let i=0;i<files.length;i++){
      const file=files[i];
      activeItem=queueItems[i]||null;
      activeIndex=i;
      activeCompletedBytes=completedBytes;
      if(activeItem&&activeItem.state==='done'){completedBytes+=file.size;continue}
      setStatus(i18n[lang].sendingStatus(file.name),'','sending',file.name);
      updateItemProgress(activeItem,'uploading',0);
      await sendFile(file,batch.id);
      completedBytes+=file.size;
      updateItemProgress(activeItem,'done',1);
      progress.value=totalBytes>0?completedBytes/totalBytes:(i+1)/files.length;
    }
    storageRemove(batch.key);
    progress.value=1;
    setStatus(i18n[lang].doneStatus,'success','done','');
  }catch(error){
    if(activeItem)updateItemProgress(activeItem,'failed',activeItem.progressEl?activeItem.progressEl.value:0);
    const msg=error&&error.message?error.message:i18n[lang].genericErr;
    setStatus(i18n[lang].failedStatus(msg),'error','failed',msg);
  }finally{
    uploading=false;
    activeItem=null;
    sendBtn.disabled=false;
    clearBtn.disabled=false;
    dropzone.classList.remove('is-disabled');
    queueItems.forEach(it=>{if(it.removeEl)it.removeEl.hidden=false});
    updateQueueSummary();
  }
};
</script>
</body>
</html>`))

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func writeError(w http.ResponseWriter, status int, message, requestID string) {
	writeJSON(w, status, map[string]string{"error": message, "request_id": requestID})
}
func requestID(r *http.Request) string { return strings.TrimSpace(r.Header.Get("X-Request-ID")) }

func (m *Module) allowManagement(w http.ResponseWriter, r *http.Request) bool {
	if server.Authenticated(r) || requestIsLoopback(r) {
		return true
	}
	writeError(w, http.StatusForbidden, "file management requires loopback or authentication", requestID(r))
	return false
}

func requestIsLoopback(r *http.Request) bool {
	host := strings.TrimSpace(r.RemoteAddr)
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
