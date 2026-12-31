package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/server"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/version"
)

const (
	maxRequestBodyBytes   = 64 * 1024
	maxImportZipBytes     = 512 * 1024 * 1024
	maxImportRequestBytes = maxImportZipBytes + 1024*1024
	defaultCatalogTTL     = 5 * time.Minute
)

type catalogCacheEntry struct {
	manifestURL string
	mirrorBase  string
	manifest    RuntimeManifest
	fetchedAt   time.Time
}

// Module provides the plugin center HTTP API and lifecycle integration.
type Module struct {
	store           *Store
	logger          *slog.Logger
	mu              sync.RWMutex
	runtimeManagers map[string]RuntimeManager
	catalogClient   *http.Client
	appVersion      string
	catalogCache    *catalogCacheEntry
	catalogCacheTTL time.Duration
	bgCtx           context.Context
	bgCancel        context.CancelFunc
}

// New initializes the plugins module backed by the JSON store at storePath.
func New(storePath string, logger *slog.Logger) (*Module, error) {
	if logger == nil {
		logger = slog.Default()
	}
	store, err := NewStore(storePath)
	if err != nil {
		return nil, err
	}
	return NewWithStore(store, logger), nil
}

// NewWithStore wraps an existing plugin store in a Module.
func NewWithStore(store *Store, logger *slog.Logger) *Module {
	if logger == nil {
		logger = slog.Default()
	}
	store.SetLogger(logger)
	if rec := store.RecoveryState(); rec.Recovered {
		logger.Warn("plugins store recovered", "reason", rec.Reason)
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	return &Module{
		store:           store,
		logger:          logger,
		runtimeManagers: make(map[string]RuntimeManager),
		appVersion:      version.Value,
		catalogCacheTTL: defaultCatalogTTL,
		bgCtx:           bgCtx,
		bgCancel:        bgCancel,
	}
}

func (m *Module) Name() string { return "plugins" }

func (m *Module) Start(context.Context) error {
	m.logger.Debug("plugins module started")
	return nil
}

func (m *Module) Stop(context.Context) error {
	if m.bgCancel != nil {
		m.bgCancel()
	}
	m.logger.Debug("plugins module stopped")
	return nil
}

// Store exposes the underlying plugin store for wiring hooks and listeners.
func (m *Module) Store() *Store { return m.store }

// RegisterRuntimeManager attaches a RuntimeManager implementation for a plugin ID.
func (m *Module) RegisterRuntimeManager(mgr RuntimeManager) {
	if mgr == nil || strings.TrimSpace(mgr.PluginID()) == "" {
		return
	}
	m.mu.Lock()
	if m.runtimeManagers == nil {
		m.runtimeManagers = make(map[string]RuntimeManager)
	}
	m.runtimeManagers[mgr.PluginID()] = mgr
	m.mu.Unlock()
}

// SetCatalogHTTPClient overrides the HTTP client used for catalog manifest fetching.
func (m *Module) SetCatalogHTTPClient(client *http.Client) {
	m.mu.Lock()
	m.catalogClient = client
	m.catalogCache = nil
	m.mu.Unlock()
}

// SetAppVersion overrides the reported LocalBridge app version for manifest compatibility checks.
func (m *Module) SetAppVersion(v string) {
	m.mu.Lock()
	m.appVersion = strings.TrimSpace(v)
	m.mu.Unlock()
}

// Routes registers plugin center management endpoints.
func (m *Module) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/plugins", m.handleList)
	mux.HandleFunc("PUT /api/v1/plugins/order", m.handleOrder)
	mux.HandleFunc("GET /api/v1/plugins/market/settings", m.handleGetMarketSettings)
	mux.HandleFunc("PUT /api/v1/plugins/market/settings", m.handleUpdateMarketSettings)
	mux.HandleFunc("GET /api/v1/plugins/catalog", m.handleCatalog)
	mux.HandleFunc("POST /api/v1/plugins/catalog/refresh", m.handleCatalogRefresh)
	mux.HandleFunc("POST /api/v1/plugins/{id}/toggle", m.handleToggle)
	mux.HandleFunc("PUT /api/v1/plugins/{id}/config", m.handleUpdateConfig)
	mux.HandleFunc("POST /api/v1/plugins/{id}/config/reset", m.handleResetConfig)
	mux.HandleFunc("POST /api/v1/plugins/{id}/usage", m.handleRecordUsage)
	mux.HandleFunc("GET /api/v1/plugins/{id}/runtime", m.handleRuntimeStatus)
	mux.HandleFunc("POST /api/v1/plugins/{id}/runtime/download", m.handleRuntimeDownload)
	mux.HandleFunc("POST /api/v1/plugins/{id}/runtime/import", m.handleRuntimeImport)
	mux.HandleFunc("POST /api/v1/plugins/{id}/runtime/provision", m.handleRuntimeProvision)
	mux.HandleFunc("POST /api/v1/plugins/{id}/runtime/repair", m.handleRuntimeRepair)
	mux.HandleFunc("POST /api/v1/plugins/{id}/runtime/start-service", m.handleRuntimeStartService)
	mux.HandleFunc("POST /api/v1/plugins/{id}/runtime/uninstall", m.handleRuntimeUninstall)
}

func (m *Module) handleList(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	sortMode, ok := NormalizeSortMode(r.URL.Query().Get("sort"))
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid sort parameter", r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plugins": m.store.List(sortMode),
	})
}

func (m *Module) handleOrder(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	var req struct {
		Order []string `json:"order"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid plugin order payload", r)
		return
	}
	list, err := m.store.SetOrder(req.Order)
	if err != nil {
		if errors.Is(err, ErrInvalidOrder) {
			writeError(w, http.StatusBadRequest, err.Error(), r)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to save plugin order", r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plugins": list,
	})
}

func (m *Module) handleGetMarketSettings(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": m.store.GetMarketSettings(),
	})
}

func (m *Module) handleUpdateMarketSettings(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	rawBytes, err := io.ReadAll(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid market settings payload", r)
		return
	}
	var envelope struct {
		Settings *MarketSettings `json:"settings"`
	}
	if err := json.Unmarshal(rawBytes, &envelope); err != nil {
		writeError(w, http.StatusBadRequest, "invalid market settings payload", r)
		return
	}
	var next MarketSettings
	if envelope.Settings != nil {
		next = *envelope.Settings
	} else {
		if err := json.Unmarshal(rawBytes, &next); err != nil {
			writeError(w, http.StatusBadRequest, "invalid market settings payload", r)
			return
		}
	}

	updated, err := m.store.UpdateMarketSettings(next)
	if err != nil {
		if errors.Is(err, ErrInvalidMarketSettings) {
			writeError(w, http.StatusBadRequest, SanitizeDiagnosticText(err.Error()), r)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to save market settings", r)
		return
	}
	m.mu.Lock()
	m.catalogCache = nil
	m.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": updated,
	})
}

func (m *Module) handleCatalog(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	refresh := strings.EqualFold(r.URL.Query().Get("refresh"), "1") || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
	resp := m.buildCatalog(r.Context(), refresh)
	writeJSON(w, http.StatusOK, resp)
}

func (m *Module) handleCatalogRefresh(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	resp := m.buildCatalog(r.Context(), true)
	writeJSON(w, http.StatusOK, resp)
}

func (m *Module) buildCatalog(ctx context.Context, forceRefresh bool) CatalogResponse {
	settings := m.store.GetMarketSettings()

	m.mu.RLock()
	client := m.catalogClient
	appVer := m.appVersion
	cacheTTL := m.catalogCacheTTL
	cached := m.catalogCache
	managers := make(map[string]RuntimeManager, len(m.runtimeManagers))
	for k, v := range m.runtimeManagers {
		managers[k] = v
	}
	m.mu.RUnlock()

	if cacheTTL <= 0 {
		cacheTTL = defaultCatalogTTL
	}
	if appVer == "" {
		appVer = version.Value
	}

	var manifest RuntimeManifest
	var fetchedAt time.Time
	var remoteError string

	if settings.ManifestURL != "" {
		if !forceRefresh && cached != nil &&
			cached.manifestURL == settings.ManifestURL &&
			cached.mirrorBase == settings.MirrorBase &&
			time.Since(cached.fetchedAt) < cacheTTL {
			manifest = cached.manifest
			fetchedAt = cached.fetchedAt
		} else {
			fetchCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			fetched, err := FetchRuntimeManifest(fetchCtx, client, settings.ManifestURL, settings.MirrorBase)
			cancel()
			if err != nil {
				remoteError = SanitizeDiagnosticText(err.Error())
			} else {
				manifest = fetched
				fetchedAt = time.Now().UTC()
				m.mu.Lock()
				m.catalogCache = &catalogCacheEntry{
					manifestURL: settings.ManifestURL,
					mirrorBase:  settings.MirrorBase,
					manifest:    fetched,
					fetchedAt:   fetchedAt,
				}
				m.mu.Unlock()
			}
		}
	}

	localPlugins := m.store.List(SortCustom)
	items := make([]CatalogEntry, 0, len(localPlugins)+len(manifest.Plugins))
	seen := make(map[string]struct{}, len(localPlugins)+len(manifest.Plugins))

	for _, rec := range localPlugins {
		seen[rec.ID] = struct{}{}
		entry := CatalogEntry{
			ID:          rec.ID,
			Name:        rec.Name,
			DisplayName: rec.DisplayName,
			Category:    rec.Category,
			Description: rec.Description,
			Icon:        rec.Icon,
			Author:      rec.Author,
			RuntimeKind: rec.RuntimeKind,
			HasRuntime:  rec.HasRuntime,
			Version:     rec.Version,
			License:     rec.License,
			Tags:        nonNilStrings(rec.Tags),
			Builtin:     true,
			Installed:   !rec.HasRuntime,
			Enabled:     rec.Enabled,
			Compatible:  true,
			RuntimeSpec: rec.RuntimeSpec,
		}
		if mgr, ok := managers[rec.ID]; ok {
			if rt, err := mgr.Status(ctx); err == nil {
				sanitized := sanitizeRuntimeStatus(rt)
				entry.Runtime = &sanitized
				entry.Installed = sanitized.State != RuntimeStateNotInstalled && sanitized.State != RuntimeStateBundledUninitialized
			}
		}
		if remote, ok := manifest.Plugins[rec.ID]; ok {
			applyRemoteManifestToCatalogEntry(&entry, remote, settings.MirrorBase, appVer, rec.RuntimeSpec == nil || rec.RuntimeSpec.SupportsMirror)
		}
		items = append(items, entry)
	}

	remoteIDs := make([]string, 0, len(manifest.Plugins))
	for id := range manifest.Plugins {
		if _, ok := seen[id]; !ok {
			remoteIDs = append(remoteIDs, id)
		}
	}
	sort.Strings(remoteIDs)
	for _, id := range remoteIDs {
		remote := manifest.Plugins[id]
		kind := remote.RuntimeKind
		if kind == "" {
			kind = RuntimeKindSidecarBinary
		}
		entry := CatalogEntry{
			ID:          id,
			Name:        remote.Name,
			DisplayName: remote.DisplayName,
			Category:    remote.Category,
			Description: remote.Description,
			RuntimeKind: kind,
			HasRuntime:  kind != RuntimeKindBuiltin,
			Version:     remote.Version,
			License:     remote.License,
			Tags:        nonNilStrings(remote.Tags),
			Builtin:     false,
			Installed:   false,
			Enabled:     false,
			Compatible:  true,
		}
		if mgr, ok := managers[id]; ok {
			if rt, err := mgr.Status(ctx); err == nil {
				sanitized := sanitizeRuntimeStatus(rt)
				entry.Runtime = &sanitized
				entry.Installed = sanitized.State != RuntimeStateNotInstalled && sanitized.State != RuntimeStateBundledUninitialized
			}
		}
		applyRemoteManifestToCatalogEntry(&entry, remote, settings.MirrorBase, appVer, true)
		items = append(items, entry)
	}

	resp := CatalogResponse{
		Items:       items,
		ManifestURL: settings.ManifestURL,
		MirrorBase:  settings.MirrorBase,
		RemoteError: remoteError,
	}
	if !fetchedAt.IsZero() {
		resp.FetchedAt = fetchedAt.Format(time.RFC3339)
	}
	return resp
}

func applyRemoteManifestToCatalogEntry(entry *CatalogEntry, remote RuntimeManifestEntry, mirrorBase, appVer string, supportsMirror bool) {
	entry.LatestVersion = remote.Version
	entry.MinAppVersion = remote.MinAppVersion
	entry.AssetName = remote.AssetName
	entry.DownloadURL = remote.DownloadURL
	if remote.DownloadURL != "" {
		effectiveMirror := mirrorBase
		if !supportsMirror {
			effectiveMirror = ""
		}
		if mirrored, err := BuildMirroredURL(remote.DownloadURL, effectiveMirror); err == nil {
			entry.MirroredURL = mirrored
		}
	}
	entry.SizeBytes = remote.SizeBytes
	entry.SHA256 = remote.SHA256
	entry.UpstreamSource = remote.UpstreamSource
	entry.AppleIDVariant = remote.AppleIDVariant
	if entry.License == "" {
		entry.License = remote.License
	}
	if len(remote.Tags) > 0 {
		entry.Tags = mergeUniqueStrings(entry.Tags, remote.Tags)
	}
	entry.Compatible = IsVersionCompatible(appVer, remote.MinAppVersion)
	if remote.Version != "" && entry.Installed {
		currentVer := entry.Version
		if entry.Runtime != nil && entry.Runtime.InstalledVersion != "" {
			currentVer = entry.Runtime.InstalledVersion
		}
		if currentVer != "" && currentVer != remote.Version {
			entry.UpdateAvailable = isNewerSemver(remote.Version, currentVer)
		}
	}
}

func isNewerSemver(candidate, current string) bool {
	cParts, cOK := parseSemverParts(candidate)
	curParts, curOK := parseSemverParts(current)
	if !cOK || !curOK {
		return strings.TrimSpace(candidate) != strings.TrimSpace(current)
	}
	for i := 0; i < 3; i++ {
		if cParts[i] > curParts[i] {
			return true
		}
		if cParts[i] < curParts[i] {
			return false
		}
	}
	return false
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func mergeUniqueStrings(base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra))
	seen := make(map[string]struct{}, len(base)+len(extra))
	for _, list := range [][]string{base, extra} {
		for _, item := range list {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			if _, ok := seen[trimmed]; ok {
				continue
			}
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out
}

func (m *Module) handleToggle(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	body := http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil || req.Enabled == nil {
		writeError(w, http.StatusBadRequest, "invalid toggle payload", r)
		return
	}
	rec, err := m.store.SetEnabled(r.Context(), id, *req.Enabled)
	if err != nil {
		if errors.Is(err, ErrPluginNotFound) {
			writeError(w, http.StatusNotFound, "plugin not found", r)
			return
		}
		writeError(w, http.StatusConflict, err.Error(), r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plugin": rec,
	})
}

func (m *Module) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	body := http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	var req struct {
		Config map[string]any `json:"config"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil || req.Config == nil {
		writeError(w, http.StatusBadRequest, "invalid config payload", r)
		return
	}
	rec, err := m.store.UpdateConfig(id, req.Config)
	if err != nil {
		switch {
		case errors.Is(err, ErrPluginNotFound):
			writeError(w, http.StatusNotFound, "plugin not found", r)
		case errors.Is(err, ErrInvalidConfig):
			writeError(w, http.StatusBadRequest, err.Error(), r)
		default:
			writeError(w, http.StatusInternalServerError, "failed to save plugin config", r)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plugin": rec,
	})
}

func (m *Module) handleResetConfig(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	rec, err := m.store.ResetConfig(id)
	if err != nil {
		if errors.Is(err, ErrPluginNotFound) {
			writeError(w, http.StatusNotFound, "plugin not found", r)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to reset plugin config", r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plugin": rec,
	})
}

func (m *Module) handleRecordUsage(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	rec, err := m.store.RecordUsage(id)
	if err != nil {
		if errors.Is(err, ErrPluginNotFound) {
			writeError(w, http.StatusNotFound, "plugin not found", r)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to record plugin usage", r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plugin": rec,
	})
}

func (m *Module) lookupRuntimePlugin(w http.ResponseWriter, r *http.Request, requireManager bool) (PluginRecord, RuntimeManager, bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	rec, ok := m.store.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "plugin not found", r)
		return PluginRecord{}, nil, false
	}
	if !rec.HasRuntime {
		writeError(w, http.StatusBadRequest, "plugin does not use a managed runtime", r)
		return PluginRecord{}, nil, false
	}
	m.mu.RLock()
	mgr := m.runtimeManagers[id]
	m.mu.RUnlock()
	if requireManager && mgr == nil {
		writeError(w, http.StatusNotImplemented, ErrRuntimeNotManaged.Error(), r)
		return PluginRecord{}, nil, false
	}
	return rec, mgr, true
}

func (m *Module) handleRuntimeStatus(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	rec, mgr, ok := m.lookupRuntimePlugin(w, r, false)
	if !ok {
		return
	}
	if mgr == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"runtime": sanitizeRuntimeStatus(RuntimeStatus{
				PluginID:    rec.ID,
				RuntimeKind: rec.RuntimeKind,
				State:       RuntimeStateNotInstalled,
				Warnings:    []string{},
				Spec:        rec.RuntimeSpec,
			}),
		})
		return
	}
	status, err := mgr.Status(r.Context())
	if err != nil {
		m.writeRuntimeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"runtime": sanitizeRuntimeStatus(status),
	})
}

func (m *Module) handleRuntimeDownload(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	_, mgr, ok := m.lookupRuntimePlugin(w, r, true)
	if !ok {
		return
	}
	var req RuntimeDownloadRequest
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid download payload", r)
		return
	}
	ctx := m.bgCtx
	if ctx == nil {
		ctx = context.Background()
	}
	status, err := mgr.StartDownload(ctx, req)
	if err != nil {
		m.writeRuntimeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"runtime": sanitizeRuntimeStatus(status),
	})
}

const runtimeLifecycleWriteTimeout = 5 * time.Minute

func extendWriteDeadline(w http.ResponseWriter, d time.Duration) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(d))
}

func (m *Module) handleRuntimeImport(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	extendWriteDeadline(w, runtimeLifecycleWriteTimeout)
	_, mgr, ok := m.lookupRuntimePlugin(w, r, true)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxImportRequestBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "expected multipart/form-data payload", r)
		return
	}

	var tmpPath string
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	var expectedSHA string
	var gotFile bool

	for {
		part, nextErr := mr.NextPart()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(nextErr, &maxErr) {
				writeError(w, http.StatusRequestEntityTooLarge, ErrPackageTooLarge.Error(), r)
				return
			}
			writeError(w, http.StatusBadRequest, "invalid multipart upload", r)
			return
		}

		switch part.FormName() {
		case "expected_sha256":
			raw, readErr := io.ReadAll(io.LimitReader(part, 256))
			_ = part.Close()
			if readErr != nil {
				writeError(w, http.StatusBadRequest, "failed to read expected_sha256 field", r)
				return
			}
			expectedSHA = strings.TrimSpace(string(raw))
		case "file":
			if gotFile {
				_ = part.Close()
				writeError(w, http.StatusBadRequest, "multiple file parts are not supported", r)
				return
			}
			gotFile = true
			tmp, tmpErr := os.CreateTemp("", "localbridge-plugin-import-*.zip")
			if tmpErr != nil {
				_ = part.Close()
				writeError(w, http.StatusInternalServerError, "failed to allocate temporary import file", r)
				return
			}
			tmpPath = tmp.Name()
			written, copyErr := io.Copy(tmp, io.LimitReader(part, maxImportZipBytes+1))
			closeTmpErr := tmp.Close()
			_ = part.Close()

			var maxErr *http.MaxBytesError
			if errors.As(copyErr, &maxErr) || written > maxImportZipBytes {
				writeError(w, http.StatusRequestEntityTooLarge, ErrPackageTooLarge.Error(), r)
				return
			}
			if copyErr != nil || closeTmpErr != nil {
				writeError(w, http.StatusBadRequest, "failed to stream uploaded archive", r)
				return
			}
		default:
			_, _ = io.Copy(io.Discard, io.LimitReader(part, 4096))
			_ = part.Close()
		}
	}

	if !gotFile {
		writeError(w, http.StatusBadRequest, "missing multipart file field", r)
		return
	}

	status, err := mgr.ImportZip(r.Context(), tmpPath, expectedSHA)
	if err != nil {
		m.writeRuntimeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"runtime": sanitizeRuntimeStatus(status),
	})
}

func (m *Module) handleRuntimeProvision(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	extendWriteDeadline(w, runtimeLifecycleWriteTimeout)
	_, mgr, ok := m.lookupRuntimePlugin(w, r, true)
	if !ok {
		return
	}
	var opts RuntimeProvisionOptions
	if err := decodeOptionalJSON(w, r, &opts); err != nil {
		writeError(w, http.StatusBadRequest, "invalid provision payload", r)
		return
	}
	status, err := mgr.Provision(r.Context(), opts)
	if err != nil {
		m.writeRuntimeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"runtime": sanitizeRuntimeStatus(status),
	})
}

func (m *Module) handleRuntimeRepair(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	extendWriteDeadline(w, runtimeLifecycleWriteTimeout)
	_, mgr, ok := m.lookupRuntimePlugin(w, r, true)
	if !ok {
		return
	}
	status, err := mgr.Repair(r.Context())
	if err != nil {
		m.writeRuntimeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"runtime": sanitizeRuntimeStatus(status),
	})
}

func (m *Module) handleRuntimeStartService(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	extendWriteDeadline(w, runtimeLifecycleWriteTimeout)
	_, mgr, ok := m.lookupRuntimePlugin(w, r, true)
	if !ok {
		return
	}
	starter, ok := mgr.(RuntimeServiceStarter)
	if !ok {
		writeError(w, http.StatusNotImplemented, "plugin runtime does not manage a system service", r)
		return
	}
	status, err := starter.StartService(r.Context())
	if err != nil {
		m.writeRuntimeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"runtime": sanitizeRuntimeStatus(status),
	})
}

func (m *Module) handleRuntimeUninstall(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	extendWriteDeadline(w, runtimeLifecycleWriteTimeout)
	_, mgr, ok := m.lookupRuntimePlugin(w, r, true)
	if !ok {
		return
	}
	var opts RuntimeUninstallOptions
	if err := decodeOptionalJSON(w, r, &opts); err != nil {
		writeError(w, http.StatusBadRequest, "invalid uninstall payload", r)
		return
	}
	status, err := mgr.Uninstall(r.Context(), opts)
	if err != nil {
		m.writeRuntimeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"runtime": sanitizeRuntimeStatus(status),
	})
}

func (m *Module) writeRuntimeError(w http.ResponseWriter, r *http.Request, err error) {
	msg := SanitizeDiagnosticText(err.Error())
	switch {
	case errors.Is(err, ErrInvalidRemoteURL),
		errors.Is(err, ErrInvalidSHA256),
		errors.Is(err, ErrSHA256Mismatch),
		errors.Is(err, ErrInvalidZip),
		errors.Is(err, ErrInvalidMarketSettings):
		writeError(w, http.StatusBadRequest, msg, r)
	case errors.Is(err, ErrPackageTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, msg, r)
	case errors.Is(err, ErrPluginNotInManifest):
		writeError(w, http.StatusNotFound, msg, r)
	case errors.Is(err, ErrRuntimeBusy),
		errors.Is(err, ErrRuntimeConflict),
		errors.Is(err, ErrTakeoverRequired),
		errors.Is(err, ErrProtectedExternalService),
		errors.Is(err, ErrRuntimeIncompatible),
		errors.Is(err, ErrRuntimeNotInstalled):
		writeError(w, http.StatusConflict, msg, r)
	default:
		writeError(w, http.StatusInternalServerError, msg, r)
	}
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func (m *Module) allow(w http.ResponseWriter, r *http.Request) bool {
	if server.Authenticated(r) || isLoopbackRequest(r) {
		return true
	}
	writeError(w, http.StatusForbidden, "plugin management requires loopback or authentication", r)
	return false
}

func isLoopbackRequest(r *http.Request) bool {
	host := strings.TrimSpace(r.RemoteAddr)
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string, r *http.Request) {
	writeJSON(w, status, map[string]string{
		"error":      message,
		"request_id": strings.TrimSpace(r.Header.Get("X-Request-ID")),
	})
}
