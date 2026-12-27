package plugins

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultPluginsManifestURL is the canonical release manifest URL for LocalBridge plugin runtimes.
	DefaultPluginsManifestURL = "https://github.com/XyUFlaW1eSs/LocalBridge/releases/latest/download/plugins-manifest.json"
	// DefaultPluginsReleasePageURL is the canonical GitHub releases page for LocalBridge plugins.
	DefaultPluginsReleasePageURL = "https://github.com/XyUFlaW1eSs/LocalBridge/releases"

	runtimeManifestSchemaVersion = 1
	maxManifestBytes             = 2 * 1024 * 1024
	defaultMaxPackageBytes       = 512 * 1024 * 1024
	defaultMaxZipFiles           = 4096
	defaultMaxZipTotalBytes      = 1024 * 1024 * 1024
	defaultMaxZipFileBytes       = 512 * 1024 * 1024
	runtimeMetaFilename          = ".localbridge-runtime.json"
)

var (
	// ErrInvalidMarketSettings indicates malformed or unsafe market settings.
	ErrInvalidMarketSettings = errors.New("invalid market settings")
	// ErrInvalidRemoteURL indicates a remote URL failed scheme or syntax validation.
	ErrInvalidRemoteURL = errors.New("invalid remote url")
	// ErrInvalidSHA256 indicates a malformed SHA-256 hex digest.
	ErrInvalidSHA256 = errors.New("invalid sha256 digest")
	// ErrSHA256Mismatch indicates downloaded or imported content failed SHA-256 verification.
	ErrSHA256Mismatch = errors.New("sha256 checksum mismatch")
	// ErrInvalidZip indicates a malformed, unsafe, or non-compliant ZIP archive.
	ErrInvalidZip = errors.New("invalid zip archive")
	// ErrPackageTooLarge indicates a runtime archive exceeded the allowed size limit.
	ErrPackageTooLarge = errors.New("runtime package exceeds size limit")
	// ErrPluginNotInManifest indicates the requested plugin was not present in the remote manifest.
	ErrPluginNotInManifest = errors.New("plugin not found in manifest")
	// ErrRuntimeNotManaged indicates no runtime manager is registered for the plugin.
	ErrRuntimeNotManaged = errors.New("plugin does not have a registered runtime manager")
	// ErrRuntimeNotInstalled indicates runtime files are not present on disk.
	ErrRuntimeNotInstalled = errors.New("runtime is not installed")
	// ErrRuntimeBusy indicates another download, import, or lifecycle operation is in progress.
	ErrRuntimeBusy = errors.New("runtime operation already in progress")
	// ErrRuntimeConflict indicates an existing runtime or service conflicts with provisioning.
	ErrRuntimeConflict = errors.New("runtime conflict detected")
	// ErrTakeoverRequired indicates provisioning requires force_takeover to adopt an external installation.
	ErrTakeoverRequired = errors.New("runtime takeover confirmation required")
	// ErrProtectedExternalService indicates an external service cannot be uninstalled without force.
	ErrProtectedExternalService = errors.New("external service is protected; pass force=true to remove")
	// ErrRuntimeIncompatible indicates the runtime manifest entry requires a newer LocalBridge version.
	ErrRuntimeIncompatible = errors.New("runtime version is incompatible with this LocalBridge build")
)

// allowInsecureLoopbackURLsForTest allows http://127.0.0.1 / http://localhost URLs in tests only.
var allowInsecureLoopbackURLsForTest atomic.Bool

// RuntimeKind classifies how a plugin's runtime executes.
type RuntimeKind string

const (
	RuntimeKindBuiltin        RuntimeKind = "builtin"
	RuntimeKindSidecarService RuntimeKind = "sidecar_service"
	RuntimeKindSidecarBinary  RuntimeKind = "sidecar_binary"
	RuntimeKindExternalApp    RuntimeKind = "external_app"
)

// RuntimeState describes the current installation/health state of a plugin runtime.
type RuntimeState string

const (
	RuntimeStateNotInstalled         RuntimeState = "not_installed"
	RuntimeStateBundledUninitialized RuntimeState = "bundled_uninitialized"
	RuntimeStateReady                RuntimeState = "ready"
	RuntimeStatePathMismatch         RuntimeState = "path_mismatch"
	RuntimeStateConflict             RuntimeState = "conflict"
	RuntimeStateIncompatible         RuntimeState = "incompatible"
	RuntimeStateError                RuntimeState = "error"
)

// RuntimePackageSpec describes where a plugin runtime lives and how it is obtained.
type RuntimePackageSpec struct {
	ID                    string      `json:"id"`
	RuntimeKind           RuntimeKind `json:"runtime_kind"`
	TargetSubdir          string      `json:"target_subdir"`
	DefaultManifestURL    string      `json:"default_manifest_url"`
	DefaultReleasePageURL string      `json:"default_release_page_url"`
	UpstreamRepoURL       string      `json:"upstream_repo_url"`
	RequiresElevation     bool        `json:"requires_elevation"`
	SupportsMirror        bool        `json:"supports_mirror"`
}

// PluginConfigOption represents a selectable value in a config schema field.
type PluginConfigOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// PluginConfigField describes a configurable setting exposed in the Plugin Center UI.
type PluginConfigField struct {
	Key          string               `json:"key"`
	Label        string               `json:"label"`
	Description  string               `json:"description"`
	Type         string               `json:"type"`
	DefaultValue any                  `json:"default_value"`
	Options      []PluginConfigOption `json:"options,omitempty"`
	Placeholder  string               `json:"placeholder,omitempty"`
}

// MarketSettings persists plugin catalog and mirror preferences in plugins.json.
type MarketSettings struct {
	ManifestURL   string   `json:"manifest_url"`
	MirrorBase    string   `json:"mirror_base"`
	CustomSources []string `json:"custom_sources"`
}

// DefaultMarketSettings returns the default market configuration.
func DefaultMarketSettings() MarketSettings {
	return MarketSettings{
		ManifestURL:   DefaultPluginsManifestURL,
		MirrorBase:    "",
		CustomSources: []string{},
	}
}

// RuntimeManifest represents plugins-manifest.json published for plugin runtime downloads.
type RuntimeManifest struct {
	SchemaVersion int                             `json:"schema_version"`
	GeneratedAt   string                          `json:"generated_at"`
	AppVersion    string                          `json:"app_version"`
	Plugins       map[string]RuntimeManifestEntry `json:"plugins"`
}

// RuntimeManifestEntry describes a single downloadable runtime archive in plugins-manifest.json.
type RuntimeManifestEntry struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	DisplayName    string      `json:"display_name"`
	Category       string      `json:"category"`
	Description    string      `json:"description"`
	RuntimeKind    RuntimeKind `json:"runtime_kind"`
	Version        string      `json:"version"`
	MinAppVersion  string      `json:"min_app_version"`
	AssetName      string      `json:"asset_name"`
	DownloadURL    string      `json:"download_url"`
	SizeBytes      int64       `json:"size_bytes"`
	SHA256         string      `json:"sha256"`
	UpstreamSource string      `json:"upstream_source"`
	License        string      `json:"license"`
	AppleIDVariant string      `json:"appleid_variant"`
	Tags           []string    `json:"tags"`
}

// RuntimeActionProgress reports asynchronous download/install progress for a runtime.
type RuntimeActionProgress struct {
	Action     string `json:"action"`
	Percent    int    `json:"percent"`
	BytesDone  int64  `json:"bytes_done"`
	BytesTotal int64  `json:"bytes_total"`
	Message    string `json:"message"`
	Error      string `json:"error"`
	UpdatedAt  string `json:"updated_at"`
}

// RuntimeStatus reports the sanitized runtime state of a plugin without exposing host paths.
type RuntimeStatus struct {
	PluginID             string                `json:"plugin_id"`
	RuntimeKind          RuntimeKind           `json:"runtime_kind"`
	State                RuntimeState          `json:"state"`
	Source               string                `json:"source"`
	InstalledVersion     string                `json:"installed_version"`
	Variant              string                `json:"variant"`
	ManagedByLocalBridge bool                  `json:"managed_by_localbridge"`
	ServiceInstalled     bool                  `json:"service_installed"`
	ServiceRunning       bool                  `json:"service_running"`
	ServicePathMismatch  bool                  `json:"service_path_mismatch"`
	ConflictDetected     bool                  `json:"conflict_detected"`
	ConflictDetail       string                `json:"conflict_detail"`
	CanProvision         bool                  `json:"can_provision"`
	CanRepair            bool                  `json:"can_repair"`
	CanUninstall         bool                  `json:"can_uninstall"`
	CanSwitchToBundled   bool                  `json:"can_switch_to_bundled"`
	PendingUpgrade       bool                  `json:"pending_upgrade"`
	Warnings             []string              `json:"warnings"`
	Notice               string                `json:"notice"`
	Spec                 *RuntimePackageSpec   `json:"spec,omitempty"`
	Progress             RuntimeActionProgress `json:"progress"`
}

// CatalogEntry merges local plugin records, remote manifest entries, and runtime status.
type CatalogEntry struct {
	ID              string              `json:"id"`
	Name            string              `json:"name"`
	DisplayName     string              `json:"display_name"`
	Category        string              `json:"category"`
	Description     string              `json:"description"`
	Icon            string              `json:"icon,omitempty"`
	Author          string              `json:"author,omitempty"`
	RuntimeKind     RuntimeKind         `json:"runtime_kind"`
	HasRuntime      bool                `json:"has_runtime"`
	Version         string              `json:"version"`
	LatestVersion   string              `json:"latest_version,omitempty"`
	MinAppVersion   string              `json:"min_app_version,omitempty"`
	AssetName       string              `json:"asset_name,omitempty"`
	DownloadURL     string              `json:"download_url,omitempty"`
	MirroredURL     string              `json:"mirrored_url,omitempty"`
	SizeBytes       int64               `json:"size_bytes,omitempty"`
	SHA256          string              `json:"sha256,omitempty"`
	UpstreamSource  string              `json:"upstream_source,omitempty"`
	License         string              `json:"license"`
	AppleIDVariant  string              `json:"appleid_variant,omitempty"`
	Tags            []string            `json:"tags"`
	Builtin         bool                `json:"builtin"`
	Installed       bool                `json:"installed"`
	Enabled         bool                `json:"enabled"`
	UpdateAvailable bool                `json:"update_available"`
	Compatible      bool                `json:"compatible"`
	RuntimeSpec     *RuntimePackageSpec `json:"runtime_spec,omitempty"`
	Runtime         *RuntimeStatus      `json:"runtime,omitempty"`
}

// CatalogResponse is returned by GET /api/v1/plugins/catalog and POST /api/v1/plugins/catalog/refresh.
type CatalogResponse struct {
	Items       []CatalogEntry `json:"items"`
	ManifestURL string         `json:"manifest_url"`
	MirrorBase  string         `json:"mirror_base"`
	FetchedAt   string         `json:"fetched_at,omitempty"`
	RemoteError string         `json:"remote_error,omitempty"`
}

// RuntimeDownloadRequest configures an asynchronous runtime download.
type RuntimeDownloadRequest struct {
	ManifestURL    string `json:"manifest_url"`
	MirrorBase     string `json:"mirror_base"`
	DownloadURL    string `json:"download_url"`
	ExpectedSHA256 string `json:"expected_sha256"`
}

// RuntimeProvisionOptions controls provisioning behavior.
type RuntimeProvisionOptions struct {
	ForceTakeover bool `json:"force_takeover"`
}

// RuntimeUninstallOptions controls runtime removal behavior.
type RuntimeUninstallOptions struct {
	DeleteFiles bool `json:"delete_files"`
	Force       bool `json:"force"`
}

// RuntimeManager manages the installation, verification, provisioning, and removal of a plugin runtime.
type RuntimeManager interface {
	PluginID() string
	Status(ctx context.Context) (RuntimeStatus, error)
	StartDownload(ctx context.Context, req RuntimeDownloadRequest) (RuntimeStatus, error)
	ImportZip(ctx context.Context, zipPath string, expectedSHA256 string) (RuntimeStatus, error)
	Provision(ctx context.Context, opts RuntimeProvisionOptions) (RuntimeStatus, error)
	Repair(ctx context.Context) (RuntimeStatus, error)
	Uninstall(ctx context.Context, opts RuntimeUninstallOptions) (RuntimeStatus, error)
}

// RuntimeServiceStarter is an optional capability implemented by sidecar_service RuntimeManagers
// that can start an installed stopped Windows service (using UAC elevation when needed).
type RuntimeServiceStarter interface {
	StartService(ctx context.Context) (RuntimeStatus, error)
}

// ZipExtractOptions bounds archive extraction to prevent zip bombs and path traversal.
type ZipExtractOptions struct {
	MaxFiles      int
	MaxTotalBytes int64
	MaxFileBytes  int64
}

var (
	reUNCPath      = regexp.MustCompile(`\\\\[^\s"'<>|]+`)
	reUnixHostPath = regexp.MustCompile(`(^|[\s"'=(])(/(?:Users|home|tmp|var|opt|etc|mnt|private|Volumes)/[^\s"'<>|]*)`)
	reURLUserInfo  = regexp.MustCompile(`(?i)(https?://)([^/\s@]+)@`)
)

// SanitizeDiagnosticText scrubs raw host drive paths, UNC paths, and embedded URL credentials
// from user-facing status or error strings.
func SanitizeDiagnosticText(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	cleaned := strings.NewReplacer("\r", " ", "\n", " ").Replace(trimmed)
	cleaned = reURLUserInfo.ReplaceAllString(cleaned, "$1[redacted]@")
	cleaned = reUNCPath.ReplaceAllString(cleaned, "[unc-path]")
	cleaned = scrubWindowsDrivePaths(cleaned)
	cleaned = reUnixHostPath.ReplaceAllString(cleaned, "$1[local-path]")
	return strings.TrimSpace(cleaned)
}

func scrubWindowsDrivePaths(s string) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		if isWinDriveStart(s, i) {
			end := scanWinDrivePathEnd(s, i)
			b.WriteString("[local-path]")
			i = end
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func isWinDriveStart(s string, i int) bool {
	if i+2 >= len(s) {
		return false
	}
	c := s[i]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
		return false
	}
	if s[i+1] != ':' || (s[i+2] != '\\' && s[i+2] != '/') {
		return false
	}
	if i > 0 {
		prev := s[i-1]
		if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '_' {
			return false
		}
	}
	return true
}

func scanWinDrivePathEnd(s string, start int) int {
	pos := start + 2 // points at first '/' or '\'
	for pos < len(s) && (s[pos] == '\\' || s[pos] == '/') {
		pos++
		// Scan a segment. A segment may contain spaces only if another separator follows
		// without crossing delimiters or another drive prefix.
		segEnd := pos
		nextSep := -1
		for j := pos; j < len(s); j++ {
			ch := s[j]
			if ch == '\\' || ch == '/' {
				nextSep = j
				break
			}
			if ch == '"' || ch == '\'' || ch == '<' || ch == '>' || ch == '|' || ch == ';' || ch == ',' || ch == '\r' || ch == '\n' {
				break
			}
			if ch == ':' {
				break
			}
			if j > pos && s[j-1] == ' ' && isWinDriveStart(s, j) {
				break
			}
		}
		if nextSep >= 0 {
			pos = nextSep
			continue
		}
		// Final segment (no separator after it): stop at whitespace or delimiter.
		for segEnd < len(s) {
			ch := s[segEnd]
			if ch == ' ' || ch == '\t' || ch == '"' || ch == '\'' || ch == '<' || ch == '>' || ch == '|' || ch == ';' || ch == ',' || ch == ':' || ch == ')' || ch == '\r' || ch == '\n' {
				break
			}
			segEnd++
		}
		return segEnd
	}
	return pos
}

func sanitizeRuntimeStatus(status RuntimeStatus) RuntimeStatus {
	out := status
	if strings.TrimSpace(out.Progress.Action) == "" {
		out.Progress.Action = "idle"
	}
	out.ConflictDetail = SanitizeDiagnosticText(out.ConflictDetail)
	out.Notice = SanitizeDiagnosticText(out.Notice)
	out.Progress.Message = SanitizeDiagnosticText(out.Progress.Message)
	out.Progress.Error = SanitizeDiagnosticText(out.Progress.Error)
	if out.Warnings == nil {
		out.Warnings = []string{}
	} else {
		warnings := make([]string, 0, len(out.Warnings))
		for _, w := range out.Warnings {
			if sanitized := SanitizeDiagnosticText(w); sanitized != "" {
				warnings = append(warnings, sanitized)
			}
		}
		out.Warnings = warnings
	}
	if out.Spec != nil {
		specCopy := *out.Spec
		out.Spec = &specCopy
	}
	return out
}

func validateRemoteURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty url", ErrInvalidRemoteURL)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRemoteURL, err)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%w: embedded credentials are not allowed", ErrInvalidRemoteURL)
	}
	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrInvalidRemoteURL)
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	switch scheme {
	case "https":
		return parsed, nil
	case "http":
		if allowInsecureLoopbackURLsForTest.Load() && isLoopbackHost(host) {
			return parsed, nil
		}
		return nil, fmt.Errorf("%w: https scheme is required", ErrInvalidRemoteURL)
	default:
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidRemoteURL, scheme)
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// BuildMirroredURL validates rawURL and optionally rewrites it through mirrorBase.
// Both URLs must pass strict HTTPS validation (except loopback URLs when enabled in tests).
func BuildMirroredURL(rawURL, mirrorBase string) (string, error) {
	parsedRaw, err := validateRemoteURL(rawURL)
	if err != nil {
		return "", err
	}
	mirrorTrimmed := strings.TrimSpace(mirrorBase)
	if mirrorTrimmed == "" {
		return parsedRaw.String(), nil
	}
	parsedMirror, err := validateRemoteURL(mirrorTrimmed)
	if err != nil {
		return "", fmt.Errorf("mirror_base: %w", err)
	}
	if parsedMirror.RawQuery != "" || parsedMirror.Fragment != "" {
		return "", fmt.Errorf("%w: mirror_base must not include query or fragment", ErrInvalidRemoteURL)
	}
	base := strings.TrimRight(parsedMirror.String(), "/")
	rawStr := parsedRaw.String()
	if strings.HasPrefix(rawStr, base+"/") {
		return rawStr, nil
	}
	combined := base + "/" + rawStr
	validated, err := validateRemoteURL(combined)
	if err != nil {
		return "", err
	}
	return validated.String(), nil
}

// ValidateSHA256Hex validates and normalizes a 64-character hexadecimal SHA-256 digest.
func ValidateSHA256Hex(raw string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if len(normalized) != 64 {
		return "", fmt.Errorf("%w: expected 64 hex characters, got %d", ErrInvalidSHA256, len(normalized))
	}
	for i := 0; i < len(normalized); i++ {
		c := normalized[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", fmt.Errorf("%w: invalid hex character at position %d", ErrInvalidSHA256, i)
		}
	}
	return normalized, nil
}

func defaultHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			if _, err := validateRemoteURL(req.URL.String()); err != nil {
				return fmt.Errorf("redirect target rejected: %w", err)
			}
			return nil
		},
	}
}

// FetchRuntimeManifest downloads and parses a plugins-manifest.json document from manifestURL
// (optionally via mirrorBase).
func FetchRuntimeManifest(ctx context.Context, client *http.Client, manifestURL, mirrorBase string) (RuntimeManifest, error) {
	targetURL, err := BuildMirroredURL(manifestURL, mirrorBase)
	if err != nil {
		return RuntimeManifest{}, err
	}
	if client == nil {
		client = defaultHTTPClient()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return RuntimeManifest{}, fmt.Errorf("build manifest request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "LocalBridge")

	resp, err := client.Do(req)
	if err != nil {
		return RuntimeManifest{}, fmt.Errorf("fetch manifest: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return RuntimeManifest{}, fmt.Errorf("fetch manifest: unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestBytes+1))
	if err != nil {
		return RuntimeManifest{}, fmt.Errorf("read manifest: %w", err)
	}
	if len(body) > maxManifestBytes {
		return RuntimeManifest{}, fmt.Errorf("manifest exceeds %d bytes limit", maxManifestBytes)
	}

	var manifest RuntimeManifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		return RuntimeManifest{}, fmt.Errorf("parse manifest json: %w", err)
	}
	if manifest.SchemaVersion != runtimeManifestSchemaVersion {
		return RuntimeManifest{}, fmt.Errorf("unsupported manifest schema_version %d", manifest.SchemaVersion)
	}
	if manifest.Plugins == nil {
		manifest.Plugins = map[string]RuntimeManifestEntry{}
	}
	for id, entry := range manifest.Plugins {
		if strings.TrimSpace(entry.ID) == "" {
			entry.ID = id
		}
		if entry.Tags == nil {
			entry.Tags = []string{}
		}
		if entry.SHA256 != "" {
			if normalized, err := ValidateSHA256Hex(entry.SHA256); err == nil {
				entry.SHA256 = normalized
			}
		}
		manifest.Plugins[id] = entry
	}
	return manifest, nil
}

// DownloadAndVerifyFile streams a remote file to a temp file, verifies maxBytes and optional
// expectedSHA256, and atomically places it at destPath only upon verification success.
func DownloadAndVerifyFile(
	ctx context.Context,
	client *http.Client,
	rawURL string,
	expectedSHA256 string,
	destPath string,
	maxBytes int64,
	onProgress func(bytesDone, bytesTotal int64),
) (string, int64, error) {
	parsedURL, err := validateRemoteURL(rawURL)
	if err != nil {
		return "", 0, err
	}
	var normalizedExpected string
	if strings.TrimSpace(expectedSHA256) != "" {
		normalizedExpected, err = ValidateSHA256Hex(expectedSHA256)
		if err != nil {
			return "", 0, err
		}
	}
	if strings.TrimSpace(destPath) == "" {
		return "", 0, errors.New("destination path must not be empty")
	}
	if maxBytes <= 0 {
		maxBytes = defaultMaxPackageBytes
	}
	if client == nil {
		client = defaultHTTPClient()
		client.Timeout = 10 * time.Minute
	}
	if ctx == nil {
		ctx = context.Background()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return "", 0, fmt.Errorf("build download request: %w", err)
	}
	req.Header.Set("User-Agent", "LocalBridge")

	resp, err := client.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("download package: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("download package: unexpected status %d", resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return "", 0, fmt.Errorf("%w: content-length %d exceeds %d", ErrPackageTooLarge, resp.ContentLength, maxBytes)
	}

	destDir := filepath.Dir(destPath)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", 0, fmt.Errorf("create download dir: %w", err)
	}
	tmp, err := os.CreateTemp(destDir, ".localbridge-dl-*")
	if err != nil {
		return "", 0, fmt.Errorf("create temp download file: %w", err)
	}
	tmpPath := tmp.Name()
	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, maxBytes+1)
	buf := make([]byte, 32*1024)
	var bytesDone int64

	for {
		if err := ctx.Err(); err != nil {
			_ = tmp.Close()
			return "", bytesDone, err
		}
		n, readErr := limited.Read(buf)
		if n > 0 {
			bytesDone += int64(n)
			if bytesDone > maxBytes {
				_ = tmp.Close()
				return "", bytesDone, fmt.Errorf("%w: exceeds %d bytes", ErrPackageTooLarge, maxBytes)
			}
			if _, err := tmp.Write(buf[:n]); err != nil {
				_ = tmp.Close()
				return "", bytesDone, fmt.Errorf("write download temp file: %w", err)
			}
			_, _ = hasher.Write(buf[:n])
			if onProgress != nil {
				onProgress(bytesDone, resp.ContentLength)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = tmp.Close()
			return "", bytesDone, fmt.Errorf("read download stream: %w", readErr)
		}
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", bytesDone, fmt.Errorf("sync download temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", bytesDone, fmt.Errorf("close download temp file: %w", err)
	}

	actualSHA256 := hex.EncodeToString(hasher.Sum(nil))
	if normalizedExpected != "" && !strings.EqualFold(actualSHA256, normalizedExpected) {
		return "", bytesDone, fmt.Errorf("%w: got %s, want %s", ErrSHA256Mismatch, actualSHA256, normalizedExpected)
	}

	if err := replacePluginsFile(tmpPath, destPath); err != nil {
		return "", bytesDone, fmt.Errorf("commit verified package: %w", err)
	}
	keepTmp = true
	return actualSHA256, bytesDone, nil
}

// ExtractZipSafely extracts zipPath into destDir while enforcing Zip-Slip protection,
// rejecting symlinks/special files, and bounding file count and uncompressed sizes.
// On any error, destDir is left untouched.
func ExtractZipSafely(zipPath, destDir string, opts ZipExtractOptions) error {
	if strings.TrimSpace(zipPath) == "" || strings.TrimSpace(destDir) == "" {
		return fmt.Errorf("%w: zip path and destination directory must not be empty", ErrInvalidZip)
	}
	if opts.MaxFiles <= 0 {
		opts.MaxFiles = defaultMaxZipFiles
	}
	if opts.MaxTotalBytes <= 0 {
		opts.MaxTotalBytes = defaultMaxZipTotalBytes
	}
	if opts.MaxFileBytes <= 0 {
		opts.MaxFileBytes = defaultMaxZipFileBytes
	}

	absDest, err := filepath.Abs(filepath.Clean(destDir))
	if err != nil {
		return fmt.Errorf("%w: resolve destination: %v", ErrInvalidZip, err)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidZip, err)
	}
	defer zr.Close()

	if len(zr.File) > opts.MaxFiles {
		return fmt.Errorf("%w: archive contains %d entries (max %d)", ErrPackageTooLarge, len(zr.File), opts.MaxFiles)
	}

	if err := os.MkdirAll(filepath.Dir(absDest), 0o755); err != nil {
		return fmt.Errorf("prepare extract parent dir: %w", err)
	}
	stagingDir, err := os.MkdirTemp(filepath.Dir(absDest), ".localbridge-extract-*")
	if err != nil {
		return fmt.Errorf("create extract staging dir: %w", err)
	}
	defer os.RemoveAll(stagingDir)

	var totalExtracted int64
	for _, entry := range zr.File {
		relSlash, isDir, err := validateZipEntry(entry, opts.MaxFileBytes)
		if err != nil {
			return err
		}
		if relSlash == "" {
			continue
		}

		stageTarget := filepath.Join(stagingDir, filepath.FromSlash(relSlash))
		relCheck, err := filepath.Rel(stagingDir, stageTarget)
		if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%w: path escapes extraction root", ErrInvalidZip)
		}

		if isDir {
			if err := os.MkdirAll(stageTarget, 0o755); err != nil {
				return fmt.Errorf("create extracted dir: %w", err)
			}
			continue
		}

		if entry.UncompressedSize64 > uint64(opts.MaxFileBytes) {
			return fmt.Errorf("%w: entry exceeds max file size %d", ErrPackageTooLarge, opts.MaxFileBytes)
		}
		remaining := opts.MaxTotalBytes - totalExtracted
		if remaining <= 0 {
			return fmt.Errorf("%w: archive exceeds total extracted limit %d", ErrPackageTooLarge, opts.MaxTotalBytes)
		}
		entryLimit := opts.MaxFileBytes
		if remaining < entryLimit {
			entryLimit = remaining
		}

		if err := os.MkdirAll(filepath.Dir(stageTarget), 0o755); err != nil {
			return fmt.Errorf("create extracted file parent: %w", err)
		}
		if err := ensureNoSymlinkBetween(stagingDir, filepath.Dir(stageTarget)); err != nil {
			return err
		}

		rc, err := entry.Open()
		if err != nil {
			return fmt.Errorf("%w: open entry: %v", ErrInvalidZip, err)
		}
		outFile, err := os.OpenFile(stageTarget, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
		if err != nil {
			_ = rc.Close()
			return fmt.Errorf("create extracted file: %w", err)
		}
		written, copyErr := io.Copy(outFile, io.LimitReader(rc, entryLimit+1))
		closeOutErr := outFile.Close()
		closeInErr := rc.Close()
		if copyErr != nil {
			return fmt.Errorf("%w: extract entry: %v", ErrInvalidZip, copyErr)
		}
		if closeInErr != nil {
			return fmt.Errorf("%w: close zip entry: %v", ErrInvalidZip, closeInErr)
		}
		if closeOutErr != nil {
			return fmt.Errorf("close extracted file: %w", closeOutErr)
		}
		if written > entryLimit {
			return fmt.Errorf("%w: extracted bytes exceed limit", ErrPackageTooLarge)
		}
		totalExtracted += written
	}

	if err := os.MkdirAll(absDest, 0o755); err != nil {
		return fmt.Errorf("create destination dir: %w", err)
	}
	if err := ensureNoSymlinkBetween(filepath.Dir(absDest), absDest); err != nil {
		return err
	}
	return moveStagingContents(stagingDir, absDest)
}

func validateZipEntry(entry *zip.File, maxFileBytes int64) (string, bool, error) {
	raw := entry.Name
	if strings.ContainsRune(raw, 0) {
		return "", false, fmt.Errorf("%w: entry name contains null byte", ErrInvalidZip)
	}
	// Reject symlinks via both Go FileMode and Unix external attributes (S_IFLNK = 0120000).
	mode := entry.Mode()
	if mode&os.ModeSymlink != 0 || ((entry.ExternalAttrs>>16)&0o170000) == 0o120000 {
		return "", false, fmt.Errorf("%w: symlinks are not permitted in runtime archives", ErrInvalidZip)
	}
	isDir := strings.HasSuffix(raw, "/") || strings.HasSuffix(raw, `\`) || entry.FileInfo().IsDir()
	if mode&os.ModeType != 0 && !isDir {
		return "", false, fmt.Errorf("%w: special file entries are not permitted", ErrInvalidZip)
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return "", false, fmt.Errorf("%w: absolute archive paths are not permitted", ErrInvalidZip)
	}
	if filepath.VolumeName(raw) != "" {
		return "", false, fmt.Errorf("%w: drive-qualified archive paths are not permitted", ErrInvalidZip)
	}

	trimmed := strings.TrimRight(raw, `/\`)
	if trimmed == "" {
		if isDir {
			return "", true, nil
		}
		return "", false, fmt.Errorf("%w: empty entry name", ErrInvalidZip)
	}

	segments := strings.FieldsFunc(trimmed, func(r rune) bool { return r == '/' || r == '\\' })
	cleanSegments := make([]string, 0, len(segments))
	for i, seg := range segments {
		if seg == ".." {
			return "", false, fmt.Errorf("%w: parent traversal segment is not permitted", ErrInvalidZip)
		}
		if i == 0 && strings.ContainsRune(seg, ':') {
			return "", false, fmt.Errorf("%w: drive-qualified segment is not permitted", ErrInvalidZip)
		}
		if seg == "." || seg == "" {
			continue
		}
		cleanSegments = append(cleanSegments, seg)
	}
	if len(cleanSegments) == 0 {
		if isDir {
			return "", true, nil
		}
		return "", false, fmt.Errorf("%w: invalid empty path", ErrInvalidZip)
	}
	relSlash := path.Clean(strings.Join(cleanSegments, "/"))
	if relSlash == "." || relSlash == ".." || strings.HasPrefix(relSlash, "../") {
		return "", false, fmt.Errorf("%w: invalid normalized path", ErrInvalidZip)
	}
	if !isDir && entry.UncompressedSize64 > uint64(maxFileBytes) {
		return "", false, fmt.Errorf("%w: entry exceeds max file size %d", ErrPackageTooLarge, maxFileBytes)
	}
	return relSlash, isDir, nil
}

func ensureNoSymlinkBetween(root, target string) error {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return fmt.Errorf("%w: resolve relative path: %v", ErrInvalidZip, err)
	}
	if rel == "." {
		info, err := os.Lstat(root)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink encountered at root", ErrInvalidZip)
		}
		return nil
	}
	cur := root
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("inspect destination path: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: destination path contains symlink", ErrInvalidZip)
		}
	}
	return nil
}

func moveStagingContents(srcDir, dstDir string) error {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return fmt.Errorf("read staging dir: %w", err)
	}
	for _, entry := range entries {
		srcPath := filepath.Join(srcDir, entry.Name())
		dstPath := filepath.Join(dstDir, entry.Name())
		if entry.IsDir() {
			info, err := os.Lstat(dstPath)
			if errors.Is(err, os.ErrNotExist) {
				if err := os.Rename(srcPath, dstPath); err == nil {
					continue
				}
			} else if err != nil {
				return fmt.Errorf("inspect destination subdir: %w", err)
			} else {
				if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
					return fmt.Errorf("%w: destination collision with non-directory or symlink", ErrInvalidZip)
				}
			}
			if err := os.MkdirAll(dstPath, 0o755); err != nil {
				return fmt.Errorf("create destination subdir: %w", err)
			}
			if err := moveStagingContents(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}
		if info, err := os.Lstat(dstPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: destination file is a symlink", ErrInvalidZip)
		}
		if err := replacePluginsFile(srcPath, dstPath); err != nil {
			return fmt.Errorf("place extracted file: %w", err)
		}
	}
	return nil
}

func computeFileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", fmt.Errorf("open file for sha256: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash file: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// IsVersionCompatible checks whether appVersion satisfies minAppVersion (semver comparison).
// Dev or empty appVersion is treated as compatible.
func IsVersionCompatible(appVersion, minAppVersion string) bool {
	minTrim := strings.TrimSpace(minAppVersion)
	if minTrim == "" {
		return true
	}
	appTrim := strings.TrimSpace(appVersion)
	if appTrim == "" || strings.EqualFold(appTrim, "dev") {
		return true
	}
	appParts, appOK := parseSemverParts(appTrim)
	minParts, minOK := parseSemverParts(minTrim)
	if !appOK || !minOK {
		return true
	}
	for i := 0; i < 3; i++ {
		if appParts[i] > minParts[i] {
			return true
		}
		if appParts[i] < minParts[i] {
			return false
		}
	}
	return true
}

func parseSemverParts(raw string) ([3]int, bool) {
	var parts [3]int
	cleaned := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "v"), "V")
	if idx := strings.IndexAny(cleaned, "-+"); idx >= 0 {
		cleaned = cleaned[:idx]
	}
	if cleaned == "" {
		return parts, false
	}
	segs := strings.Split(cleaned, ".")
	if len(segs) > 3 {
		segs = segs[:3]
	}
	for i, seg := range segs {
		val, err := strconv.Atoi(seg)
		if err != nil || val < 0 {
			return parts, false
		}
		parts[i] = val
	}
	return parts, true
}

type installedRuntimeMeta struct {
	PluginID             string `json:"plugin_id"`
	Version              string `json:"version"`
	Source               string `json:"source"`
	Variant              string `json:"variant"`
	ManagedByLocalBridge bool   `json:"managed_by_localbridge"`
	SHA256               string `json:"sha256,omitempty"`
	InstalledAt          string `json:"installed_at"`
}

// GenericSidecarConfig configures a GenericSidecarRuntimeManager for sidecar_binary plugins.
type GenericSidecarConfig struct {
	Spec             RuntimePackageSpec
	InstallDir       string
	EntryBinary      string
	AppVersion       string
	HTTPClient       *http.Client
	MarketSettingsFn func() MarketSettings
	MaxDownloadBytes int64
	Logger           *slog.Logger
}

// GenericSidecarRuntimeManager implements RuntimeManager for standalone sidecar_binary plugins.
type GenericSidecarRuntimeManager struct {
	cfg      GenericSidecarConfig
	mu       sync.Mutex
	busy     bool
	progress RuntimeActionProgress
	logger   *slog.Logger
}

// NewGenericSidecarRuntimeManager creates a RuntimeManager for a sidecar_binary plugin.
func NewGenericSidecarRuntimeManager(cfg GenericSidecarConfig) (*GenericSidecarRuntimeManager, error) {
	if strings.TrimSpace(cfg.Spec.ID) == "" {
		return nil, errors.New("runtime spec id must not be empty")
	}
	if strings.TrimSpace(cfg.InstallDir) == "" {
		return nil, errors.New("runtime install_dir must not be empty")
	}
	if cfg.Spec.RuntimeKind == "" {
		cfg.Spec.RuntimeKind = RuntimeKindSidecarBinary
	}
	if cfg.MaxDownloadBytes <= 0 {
		cfg.MaxDownloadBytes = defaultMaxPackageBytes
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &GenericSidecarRuntimeManager{
		cfg:      cfg,
		progress: RuntimeActionProgress{Action: "idle"},
		logger:   logger,
	}, nil
}

func (m *GenericSidecarRuntimeManager) PluginID() string {
	return m.cfg.Spec.ID
}

func (m *GenericSidecarRuntimeManager) Status(context.Context) (RuntimeStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked(), nil
}

func (m *GenericSidecarRuntimeManager) statusLocked() RuntimeStatus {
	specCopy := m.cfg.Spec
	status := RuntimeStatus{
		PluginID:    m.cfg.Spec.ID,
		RuntimeKind: m.cfg.Spec.RuntimeKind,
		State:       RuntimeStateNotInstalled,
		Warnings:    []string{},
		Spec:        &specCopy,
		Progress:    m.progress,
	}

	meta, metaErr := m.readMeta()
	hasMeta := metaErr == nil
	binaryPresent := m.hasRuntimePayload()

	switch {
	case hasMeta && binaryPresent:
		status.State = RuntimeStateReady
		status.Source = meta.Source
		status.InstalledVersion = meta.Version
		status.Variant = meta.Variant
		status.ManagedByLocalBridge = meta.ManagedByLocalBridge
		status.CanRepair = true
		status.CanUninstall = true
	case hasMeta && !binaryPresent:
		status.State = RuntimeStateError
		status.Source = meta.Source
		status.InstalledVersion = meta.Version
		status.Variant = meta.Variant
		status.ManagedByLocalBridge = meta.ManagedByLocalBridge
		status.CanRepair = true
		status.CanUninstall = true
		status.Warnings = append(status.Warnings, "runtime binary is missing; re-install or import runtime package")
	case !hasMeta && binaryPresent:
		status.State = RuntimeStateBundledUninitialized
		status.Source = "bundled"
		status.CanProvision = true
		status.CanUninstall = true
		status.Notice = "bundled runtime files found; provision to initialize"
	default:
		status.State = RuntimeStateNotInstalled
	}

	return sanitizeRuntimeStatus(status)
}

func (m *GenericSidecarRuntimeManager) hasRuntimePayload() bool {
	if strings.TrimSpace(m.cfg.EntryBinary) != "" {
		info, err := os.Stat(filepath.Join(m.cfg.InstallDir, filepath.FromSlash(m.cfg.EntryBinary)))
		return err == nil && info.Mode().IsRegular()
	}
	entries, err := os.ReadDir(m.cfg.InstallDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.Name() == runtimeMetaFilename {
			continue
		}
		return true
	}
	return false
}

func (m *GenericSidecarRuntimeManager) readMeta() (installedRuntimeMeta, error) {
	data, err := os.ReadFile(filepath.Join(m.cfg.InstallDir, runtimeMetaFilename))
	if err != nil {
		return installedRuntimeMeta{}, err
	}
	var meta installedRuntimeMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return installedRuntimeMeta{}, err
	}
	return meta, nil
}

func (m *GenericSidecarRuntimeManager) writeMeta(dir string, meta installedRuntimeMeta) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create runtime meta dir: %w", err)
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".runtime-meta-*")
	if err != nil {
		return fmt.Errorf("create runtime meta temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return replacePluginsFile(tmpPath, filepath.Join(dir, runtimeMetaFilename))
}

func (m *GenericSidecarRuntimeManager) StartDownload(ctx context.Context, req RuntimeDownloadRequest) (RuntimeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var market MarketSettings
	if m.cfg.MarketSettingsFn != nil {
		market = m.cfg.MarketSettingsFn()
	}
	mirrorBase := strings.TrimSpace(req.MirrorBase)
	if mirrorBase == "" {
		mirrorBase = strings.TrimSpace(market.MirrorBase)
	}
	if !m.cfg.Spec.SupportsMirror {
		mirrorBase = ""
	}
	if mirrorBase != "" {
		if _, err := BuildMirroredURL("https://example.com/probe", mirrorBase); err != nil {
			return RuntimeStatus{}, err
		}
	}

	expectedSHA := strings.TrimSpace(req.ExpectedSHA256)
	if expectedSHA != "" {
		var err error
		expectedSHA, err = ValidateSHA256Hex(expectedSHA)
		if err != nil {
			return RuntimeStatus{}, err
		}
	}

	var resolvedURL string
	var resolvedVersion string
	if strings.TrimSpace(req.DownloadURL) != "" {
		var err error
		resolvedURL, err = BuildMirroredURL(req.DownloadURL, mirrorBase)
		if err != nil {
			return RuntimeStatus{}, err
		}
	} else {
		manifestURL := strings.TrimSpace(req.ManifestURL)
		if manifestURL == "" {
			manifestURL = strings.TrimSpace(market.ManifestURL)
		}
		if manifestURL == "" {
			manifestURL = strings.TrimSpace(m.cfg.Spec.DefaultManifestURL)
		}
		if manifestURL == "" {
			manifestURL = DefaultPluginsManifestURL
		}
		lookupCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		manifest, err := FetchRuntimeManifest(lookupCtx, m.cfg.HTTPClient, manifestURL, mirrorBase)
		cancel()
		if err != nil {
			return RuntimeStatus{}, err
		}
		entry, ok := manifest.Plugins[m.cfg.Spec.ID]
		if !ok {
			return RuntimeStatus{}, fmt.Errorf("%w: %s", ErrPluginNotInManifest, m.cfg.Spec.ID)
		}
		if !IsVersionCompatible(m.cfg.AppVersion, entry.MinAppVersion) {
			return RuntimeStatus{}, fmt.Errorf("%w: requires %s", ErrRuntimeIncompatible, entry.MinAppVersion)
		}
		if expectedSHA == "" && entry.SHA256 != "" {
			expectedSHA, err = ValidateSHA256Hex(entry.SHA256)
			if err != nil {
				return RuntimeStatus{}, err
			}
		}
		resolvedURL, err = BuildMirroredURL(entry.DownloadURL, mirrorBase)
		if err != nil {
			return RuntimeStatus{}, err
		}
		resolvedVersion = entry.Version
	}

	m.mu.Lock()
	if m.busy {
		m.mu.Unlock()
		return RuntimeStatus{}, ErrRuntimeBusy
	}
	m.busy = true
	m.progress = RuntimeActionProgress{
		Action:    "download",
		Percent:   0,
		Message:   "starting download",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	status := m.statusLocked()
	m.mu.Unlock()

	go m.runAsyncDownload(ctx, resolvedURL, expectedSHA, resolvedVersion)
	return status, nil
}

func (m *GenericSidecarRuntimeManager) runAsyncDownload(ctx context.Context, downloadURL, expectedSHA, version string) {
	defer func() {
		m.mu.Lock()
		m.busy = false
		m.mu.Unlock()
	}()

	dlCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()

	tmpDir, err := os.MkdirTemp("", "localbridge-sidecar-dl-*")
	if err != nil {
		m.setProgressError("download", err)
		return
	}
	defer os.RemoveAll(tmpDir)

	zipPath := filepath.Join(tmpDir, "package.zip")
	actualSHA, bytesDone, err := DownloadAndVerifyFile(
		dlCtx,
		m.cfg.HTTPClient,
		downloadURL,
		expectedSHA,
		zipPath,
		m.cfg.MaxDownloadBytes,
		func(done, total int64) {
			pct := 0
			if total > 0 {
				pct = int((done * 90) / total)
				if pct > 90 {
					pct = 90
				}
			}
			m.mu.Lock()
			m.progress.Action = "download"
			m.progress.Percent = pct
			m.progress.BytesDone = done
			m.progress.BytesTotal = total
			m.progress.Message = "downloading runtime package"
			m.progress.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			m.mu.Unlock()
		},
	)
	if err != nil {
		m.setProgressError("download", err)
		return
	}

	m.mu.Lock()
	m.progress.Action = "extract"
	m.progress.Percent = 95
	m.progress.BytesDone = bytesDone
	m.progress.Message = "extracting runtime package"
	m.progress.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	m.mu.Unlock()

	if err := m.installFromZip(zipPath, actualSHA, version, "downloaded"); err != nil {
		m.setProgressError("extract", err)
		return
	}

	m.mu.Lock()
	m.progress = RuntimeActionProgress{
		Action:     "idle",
		Percent:    100,
		BytesDone:  bytesDone,
		BytesTotal: bytesDone,
		Message:    "runtime ready",
		UpdatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	m.mu.Unlock()
}

func (m *GenericSidecarRuntimeManager) setProgressError(action string, err error) {
	msg := SanitizeDiagnosticText(err.Error())
	m.mu.Lock()
	m.progress.Action = "idle"
	m.progress.Error = msg
	m.progress.Message = action + " failed"
	m.progress.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	m.mu.Unlock()
	m.logger.Warn("sidecar runtime operation failed", "plugin_id", m.cfg.Spec.ID, "action", action, "error", msg)
}

func (m *GenericSidecarRuntimeManager) ImportZip(ctx context.Context, zipPath string, expectedSHA256 string) (RuntimeStatus, error) {
	if err := ctx.Err(); err != nil {
		return RuntimeStatus{}, err
	}
	var normalizedExpected string
	if strings.TrimSpace(expectedSHA256) != "" {
		var err error
		normalizedExpected, err = ValidateSHA256Hex(expectedSHA256)
		if err != nil {
			return RuntimeStatus{}, err
		}
	}

	m.mu.Lock()
	if m.busy {
		m.mu.Unlock()
		return RuntimeStatus{}, ErrRuntimeBusy
	}
	m.busy = true
	m.progress = RuntimeActionProgress{
		Action:    "import",
		Percent:   10,
		Message:   "verifying archive",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		m.busy = false
		m.mu.Unlock()
	}()

	actualSHA, err := computeFileSHA256(zipPath)
	if err != nil {
		m.setProgressError("import", err)
		return RuntimeStatus{}, err
	}
	if normalizedExpected != "" && !strings.EqualFold(actualSHA, normalizedExpected) {
		err := fmt.Errorf("%w: got %s, want %s", ErrSHA256Mismatch, actualSHA, normalizedExpected)
		m.setProgressError("import", err)
		return RuntimeStatus{}, err
	}

	if err := m.installFromZip(zipPath, actualSHA, "", "downloaded"); err != nil {
		m.setProgressError("import", err)
		return RuntimeStatus{}, err
	}

	m.mu.Lock()
	m.progress = RuntimeActionProgress{
		Action:    "idle",
		Percent:   100,
		Message:   "runtime imported",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	status := m.statusLocked()
	m.mu.Unlock()
	return status, nil
}

func (m *GenericSidecarRuntimeManager) installFromZip(zipPath, sha256Hex, version, source string) error {
	parentDir := filepath.Dir(m.cfg.InstallDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return fmt.Errorf("create runtime parent dir: %w", err)
	}
	stageDir, err := os.MkdirTemp(parentDir, ".localbridge-runtime-stage-*")
	if err != nil {
		return fmt.Errorf("create runtime stage dir: %w", err)
	}
	defer os.RemoveAll(stageDir)

	if err := ExtractZipSafely(zipPath, stageDir, ZipExtractOptions{}); err != nil {
		return err
	}
	if strings.TrimSpace(m.cfg.EntryBinary) != "" {
		entryPath := filepath.Join(stageDir, filepath.FromSlash(m.cfg.EntryBinary))
		info, err := os.Stat(entryPath)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: expected entry binary missing from archive", ErrInvalidZip)
		}
	}

	meta := installedRuntimeMeta{
		PluginID:             m.cfg.Spec.ID,
		Version:              version,
		Source:               source,
		Variant:              "",
		ManagedByLocalBridge: true,
		SHA256:               sha256Hex,
		InstalledAt:          time.Now().UTC().Format(time.RFC3339),
	}
	if err := m.writeMeta(stageDir, meta); err != nil {
		return err
	}

	backupDir := filepath.Join(parentDir, fmt.Sprintf(".localbridge-runtime-old-%d", time.Now().UnixNano()))
	hadExisting := false
	if _, err := os.Stat(m.cfg.InstallDir); err == nil {
		if err := os.Rename(m.cfg.InstallDir, backupDir); err != nil {
			return fmt.Errorf("backup previous runtime: %w", err)
		}
		hadExisting = true
	}
	if err := os.Rename(stageDir, m.cfg.InstallDir); err != nil {
		if hadExisting {
			_ = os.Rename(backupDir, m.cfg.InstallDir)
		}
		return fmt.Errorf("activate staged runtime: %w", err)
	}
	if hadExisting {
		_ = os.RemoveAll(backupDir)
	}
	return nil
}

func (m *GenericSidecarRuntimeManager) Provision(ctx context.Context, _ RuntimeProvisionOptions) (RuntimeStatus, error) {
	if err := ctx.Err(); err != nil {
		return RuntimeStatus{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy {
		return RuntimeStatus{}, ErrRuntimeBusy
	}
	if !m.hasRuntimePayload() {
		return RuntimeStatus{}, ErrRuntimeNotInstalled
	}
	meta, err := m.readMeta()
	if err != nil {
		meta = installedRuntimeMeta{
			PluginID:             m.cfg.Spec.ID,
			Source:               "bundled",
			ManagedByLocalBridge: true,
			InstalledAt:          time.Now().UTC().Format(time.RFC3339),
		}
	} else {
		meta.ManagedByLocalBridge = true
		if meta.Source == "" {
			meta.Source = "bundled"
		}
	}
	if err := m.writeMeta(m.cfg.InstallDir, meta); err != nil {
		return RuntimeStatus{}, err
	}
	m.progress = RuntimeActionProgress{
		Action:    "idle",
		Percent:   100,
		Message:   "runtime provisioned",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	return m.statusLocked(), nil
}

func (m *GenericSidecarRuntimeManager) Repair(ctx context.Context) (RuntimeStatus, error) {
	if err := ctx.Err(); err != nil {
		return RuntimeStatus{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy {
		return RuntimeStatus{}, ErrRuntimeBusy
	}
	if !m.hasRuntimePayload() {
		return RuntimeStatus{}, ErrRuntimeNotInstalled
	}
	meta, err := m.readMeta()
	if err != nil {
		meta = installedRuntimeMeta{
			PluginID:             m.cfg.Spec.ID,
			Source:               "bundled",
			ManagedByLocalBridge: true,
			InstalledAt:          time.Now().UTC().Format(time.RFC3339),
		}
	}
	if err := m.writeMeta(m.cfg.InstallDir, meta); err != nil {
		return RuntimeStatus{}, err
	}
	m.progress = RuntimeActionProgress{
		Action:    "idle",
		Percent:   100,
		Message:   "runtime repaired",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	return m.statusLocked(), nil
}

func (m *GenericSidecarRuntimeManager) Uninstall(ctx context.Context, opts RuntimeUninstallOptions) (RuntimeStatus, error) {
	if err := ctx.Err(); err != nil {
		return RuntimeStatus{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy {
		return RuntimeStatus{}, ErrRuntimeBusy
	}
	if opts.DeleteFiles {
		if err := os.RemoveAll(m.cfg.InstallDir); err != nil {
			return RuntimeStatus{}, fmt.Errorf("remove runtime directory: %w", err)
		}
	} else {
		metaPath := filepath.Join(m.cfg.InstallDir, runtimeMetaFilename)
		if err := os.Remove(metaPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return RuntimeStatus{}, fmt.Errorf("remove runtime metadata: %w", err)
		}
	}
	m.progress = RuntimeActionProgress{
		Action:    "idle",
		Percent:   100,
		Message:   "runtime uninstalled",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	return m.statusLocked(), nil
}
