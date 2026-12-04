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

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/eventbus"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/server"
	"github.com/skip2/go-qrcode"
)

type Module struct {
	store                 *Store
	logger                *slog.Logger
	bus                   *eventbus.Bus
	autoAcceptProvider    func() bool
	publicBaseURLProvider func() string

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
func (m *Module) Start(context.Context) error { m.logger.Info("files module started"); return nil }
func (m *Module) Stop(context.Context) error  { m.logger.Info("files module stopped"); return nil }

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
		hash := sha256.New()
		written, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(part, m.store.cfg.MaxFileBytes+1))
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
	shareID, file, path, ok := m.store.SourceFile(strings.TrimSpace(r.PathValue("token")), strings.TrimSpace(r.PathValue("fileID")), time.Now().UTC())
	if !ok {
		writeError(w, http.StatusNotFound, "file not found or share expired", requestID(r))
		return
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		writeError(w, http.StatusGone, "source file is no longer available", requestID(r))
		return
	}
	content, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusGone, "source file is no longer available", requestID(r))
		return
	}
	defer content.Close()
	openedInfo, err := content.Stat()
	latestInfo, latestErr := os.Lstat(path)
	if err != nil || latestErr != nil || latestInfo.Mode()&os.ModeSymlink != 0 || !latestInfo.Mode().IsRegular() || !openedInfo.Mode().IsRegular() || openedInfo.Size() != file.Size || latestInfo.Size() != file.Size {
		writeError(w, http.StatusGone, "source file changed or is unavailable", requestID(r))
		return
	}
	digest, err := hashOpenFile(content)
	if err != nil || !constantTokenEqual(digest, file.SHA256) {
		writeError(w, http.StatusGone, "source file content changed", requestID(r))
		return
	}
	inline := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("disposition")), "inline")
	if inline && !safeInlineMIME(file.MIMEType) {
		writeError(w, http.StatusBadRequest, "inline preview is not allowed for this file type", requestID(r))
		return
	}
	disposition := "attachment"
	if inline {
		disposition = "inline"
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", file.MIMEType)
	w.Header().Set("Content-Disposition", disposition+"; filename*=UTF-8''"+urlEscape(file.Name))
	w.Header().Set("X-Content-SHA256", file.SHA256)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; sandbox")
	tracked := newDownloadResponseWriter(w)
	http.ServeContent(tracked, r, file.Name, time.Time{}, content)
	if downloadCompleted(r, tracked, file) {
		m.publishSentFile(shareID, file)
	}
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
		Base  string
		Nonce string
	}{Base: "/receive/" + receiver.Token, Nonce: nonce}); err != nil {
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
	if end-start+1 > maxUploadChunkSize {
		writeError(w, http.StatusRequestEntityTooLarge, "upload chunk is too large", requestID(r))
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxUploadChunkSize+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read upload chunk failed", requestID(r))
		return
	}
	if int64(len(body)) != end-start+1 {
		writeError(w, http.StatusBadRequest, "content range length does not match body", requestID(r))
		return
	}
	result, err := m.store.Upload(uploadID, strings.TrimSpace(r.PathValue("token")), start, total, body, time.Now().UTC())
	if err != nil {
		if updated, exists := m.store.GetUpload(uploadID); exists && updated.Status == uploadStatusFailed && previous.Status != uploadStatusFailed {
			m.notifyFileEvent("upload_failed")
		}
		status := http.StatusConflict
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		if errors.Is(err, os.ErrPermission) {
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

var sharePage = template.Must(template.New("share").Funcs(template.FuncMap{
	"imageMIME":  previewImageMIME,
	"videoMIME":  previewVideoMIME,
	"inlineMIME": safeInlineMIME,
	"fileURL":    fileURL,
}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>LocalBridge share</title><style nonce="{{.Nonce}}">body{font:17px system-ui,sans-serif;max-width:680px;margin:0 auto;padding:24px;color:#17202a;background:#f6f8fa}main{background:#fff;border-radius:16px;padding:22px;box-shadow:0 4px 18px #0001}.files{list-style:none;padding:0;margin:20px 0}.file-card{margin:14px 0;padding:16px;border:1px solid #dbe4e7;border-radius:14px;background:#fff}.file-name{display:block;overflow-wrap:anywhere}.media-preview{display:block;margin:14px 0}.media-preview img,.media-preview video{display:block;max-width:100%;max-height:52vh;border-radius:10px;background:#edf1f3}video{width:100%}.meta{color:#5f6b76;font-size:14px;overflow-wrap:anywhere}.actions{display:flex;flex-wrap:wrap;gap:12px;margin-top:14px}.actions a,.actions button{font:inherit;color:#0a66c2;word-break:break-word}.actions button{border:0;background:transparent;padding:0;cursor:pointer}.share-status{min-height:1.4em;color:#8a4b12;font-size:14px}</style></head><body><main><h1>LocalBridge</h1><p>Shared files · {{len .Share.Files}}</p><ul class="files">{{range .Share.Files}}<li class="file-card"><strong class="file-name">{{.Name}}</strong><div class="meta">{{.Size}} bytes · {{.MIMEType}}</div>{{if imageMIME .MIMEType}}<a class="media-preview" target="_blank" rel="noopener" href="{{fileURL $.Base .ID true}}"><img loading="lazy" decoding="async" src="{{fileURL $.Base .ID true}}" alt="{{.Name}}"></a>{{end}}{{if videoMIME .MIMEType}}<div class="media-preview"><video controls preload="metadata" playsinline src="{{fileURL $.Base .ID true}}"></video></div>{{end}}<div class="actions"><a target="_blank" rel="noopener" href="{{if inlineMIME .MIMEType}}{{fileURL $.Base .ID true}}{{else}}{{fileURL $.Base .ID false}}{{end}}">打开</a><a download href="{{fileURL $.Base .ID false}}">下载</a><button type="button" data-share data-url="{{fileURL $.Base .ID false}}" data-name="{{.Name}}" hidden>系统分享</button></div></li>{{end}}</ul><p id="share-status" class="share-status" aria-live="polite"></p><p class="meta">Expires {{.Share.ExpiresAt}}</p><script nonce="{{.Nonce}}">(function(){const status=document.querySelector('#share-status');const buttons=document.querySelectorAll('[data-share]');const supported=window.isSecureContext===true&&typeof navigator.share==='function';buttons.forEach(button=>{button.hidden=!supported;button.addEventListener('click',async()=>{const url=new URL(button.dataset.url,document.baseURI).href;try{if(typeof navigator.canShare==='function'&&!navigator.canShare({url}))throw new Error('This URL cannot be shared here.');await navigator.share({title:button.dataset.name,url});}catch(error){if(error&&error.name==='AbortError')return;status.textContent='系统分享不可用，请使用打开或下载。';}})});})();</script></main></body></html>`))

var receiverPage = template.Must(template.New("receiver").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>LocalBridge receive</title><style nonce="{{.Nonce}}">*{box-sizing:border-box}body{font:17px system-ui,sans-serif;max-width:680px;margin:0 auto;padding:24px;color:#17202a;background:#f6f8fa}main{background:#fff;border-radius:16px;padding:22px;box-shadow:0 4px 18px #0001}input,button{font:inherit;padding:10px;margin:8px 0;width:100%}progress{width:100%;height:20px}.meta{color:#5f6b76;font-size:14px}</style></head><body><main><h1>LocalBridge</h1><p>Select files to send to this Windows device.</p><input id="files" type="file" multiple><button id="send">Send files</button><p id="status" class="meta"></p><progress id="progress" value="0" max="1" hidden></progress><script nonce="{{.Nonce}}">
const base={{.Base}}; const chunk=4*1024*1024; const input=document.querySelector('#files'); const status=document.querySelector('#status'); const progress=document.querySelector('#progress');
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
async function waitForApproval(upload){while(upload.status==='pending'){status.textContent='Waiting for approval on Windows: '+upload.name; await new Promise(resolve=>setTimeout(resolve,1500)); const response=await fetch(base+'/uploads/'+encodeURIComponent(upload.id),{cache:'no-store'}); if(!response.ok) throw new Error('Upload request expired or was removed.'); upload=await response.json();} if(upload.status==='rejected') throw new Error('Upload was rejected on Windows.'); if(upload.status==='failed') throw new Error(upload.error||'Upload request failed.'); return upload}
async function sendFile(file,sessionID){const key=await uploadKey(file);const storageKey='localbridge-upload:'+key;let upload=null;const saved=storageGet(storageKey);if(saved){const stateResponse=await fetch(base+'/uploads/'+encodeURIComponent(saved),{cache:'no-store'});if(stateResponse.ok)upload=await stateResponse.json();if(upload&&(upload.status==='failed'||upload.status==='rejected')){storageRemove(storageKey);upload=null}}if(!upload){const startResponse=await fetch(base+'/uploads',{method:'POST',headers:{'Content-Type':'application/json','Idempotency-Key':key},body:JSON.stringify({name:file.name,size:file.size,session_id:sessionID})});if(!startResponse.ok)throw new Error(await startResponse.text());upload=await startResponse.json();storageSet(storageKey,upload.id)}upload=await waitForApproval(upload);for(let offset=upload.received_bytes;offset<file.size;){const end=Math.min(offset+chunk,file.size);const part=await file.slice(offset,end).arrayBuffer();const response=await fetch(base+'/uploads/'+upload.id,{method:'PUT',headers:{'Content-Range':'bytes '+offset+'-'+(end-1)+'/'+file.size},body:part});if(!response.ok)throw new Error(await response.text());const state=await response.json();offset=state.received_bytes;progress.value=offset/file.size}storageRemove(storageKey)}
document.querySelector('#send').onclick=async()=>{const files=[...input.files];if(!files.length){status.textContent='Choose at least one file.';return}progress.hidden=false;const batch=await sessionBatch(files);try{for(const file of files){status.textContent='Sending '+file.name;progress.value=0;await sendFile(file,batch.id)}storageRemove(batch.key);status.textContent='Transfer complete.'}catch(error){status.textContent='Transfer failed: '+error.message}};
</script></main></body></html>`))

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
