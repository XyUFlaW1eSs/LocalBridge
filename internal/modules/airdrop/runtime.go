package airdrop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"
)

// ErrInvalidInstallDir indicates an unsafe or unsupported sidecar installation directory.
var ErrInvalidInstallDir = errors.New("无效的运行时安装目录")

// ServiceDetails describes the registered Windows NekoDropService state and binary path.
type ServiceDetails struct {
	State      string `json:"state"`
	BinaryPath string `json:"binary_path,omitempty"`
	StartType  string `json:"start_type,omitempty"`
}

// RuntimePaths describes discovered sidecar runtime binaries and scripts.
type RuntimePaths struct {
	RootDir              string `json:"root_dir,omitempty"`
	ServiceExe           string `json:"service_exe,omitempty"`
	RestoreScript        string `json:"restore_script,omitempty"`
	InstallScript        string `json:"install_script,omitempty"`
	UninstallScript      string `json:"uninstall_script,omitempty"`
	DriverInf            string `json:"driver_inf,omitempty"`
	ManifestPath         string `json:"manifest_path,omitempty"`
	BundledDir           string `json:"bundled_dir,omitempty"`
	RuntimeVersion       string `json:"runtime_version,omitempty"`
	AppleIDVariant       string `json:"appleid_variant,omitempty"`
	ManifestSource       string `json:"manifest_source,omitempty"`
	MinAppVersion        string `json:"min_app_version,omitempty"`
	ManagedByLocalBridge bool   `json:"managed_by_localbridge"`
	DownloadedMarker     bool   `json:"downloaded_marker,omitempty"`
	EngineBinary         string `json:"engine_binary,omitempty"`
	PythonExe            string `json:"python_exe,omitempty"`
	EngineScript         string `json:"engine_script,omitempty"`
	OpenSSLDir           string `json:"openssl_dir,omitempty"`
	AppleIDExe           string `json:"appleid_exe,omitempty"`
	DiscoveredFrom       string `json:"discovered_from,omitempty"`
	Ready                bool   `json:"ready"`
}

// ResolveBundledRuntimeDir resolves the bundled/downloaded plugin runtime directory (<exeDir>/plugins/airdrop).
func ResolveBundledRuntimeDir(executablePath string) (string, error) {
	trimmed := strings.TrimSpace(executablePath)
	if trimmed == "" {
		return "", errors.New("executable path is required")
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", errors.New("executable path contains invalid null byte")
	}
	absExe, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", fmt.Errorf("resolve executable path: %w", err)
	}
	return filepath.Join(filepath.Dir(absExe), "plugins", "airdrop"), nil
}

// ValidateInplaceInstallDir checks whether dir is safe for ACL-hardened in-place runtime installation.
// Rejects empty, relative, UNC paths, symlinks/reparse points, and drive roots; returns non-fatal
// warnings when the path is under OneDrive or on a removable drive.
func ValidateInplaceInstallDir(dir string) ([]string, error) {
	return validateInplaceInstallDirWithRemovable(dir, isRemovableDrive)
}

func validateInplaceInstallDirWithRemovable(dir string, removableFn func(string) bool) ([]string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: 安装目录不能为空", ErrInvalidInstallDir)
	}
	if strings.ContainsRune(trimmed, 0) {
		return nil, fmt.Errorf("%w: 安装目录包含非法空字节", ErrInvalidInstallDir)
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
		return nil, fmt.Errorf("%w: 不支持 UNC 网络路径", ErrInvalidInstallDir)
	}
	for _, seg := range strings.FieldsFunc(trimmed, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return nil, fmt.Errorf("%w: 安装目录不能包含上级路径跳转 (..)", ErrInvalidInstallDir)
		}
	}

	cleaned := filepath.Clean(trimmed)
	if !filepath.IsAbs(cleaned) {
		return nil, fmt.Errorf("%w: 安装目录必须是绝对路径", ErrInvalidInstallDir)
	}

	vol := filepath.VolumeName(cleaned)
	if strings.HasPrefix(vol, `\\`) || strings.HasPrefix(vol, `//`) {
		return nil, fmt.Errorf("%w: 不支持 UNC 网络路径", ErrInvalidInstallDir)
	}
	if runtime.GOOS == "windows" && vol == "" {
		return nil, fmt.Errorf("%w: 安装目录必须包含有效的驱动器盘符", ErrInvalidInstallDir)
	}
	if vol != "" {
		if strings.EqualFold(cleaned, vol) || strings.EqualFold(cleaned, vol+string(filepath.Separator)) {
			return nil, fmt.Errorf("%w: 不能直接安装到磁盘根目录", ErrInvalidInstallDir)
		}
	} else if cleaned == string(filepath.Separator) {
		return nil, fmt.Errorf("%w: 不能直接安装到系统根目录", ErrInvalidInstallDir)
	}

	if err := checkNoReparsePoints(cleaned, vol); err != nil {
		return nil, err
	}

	warnings := []string{}
	if strings.Contains(strings.ToLower(cleaned), "onedrive") {
		warnings = append(warnings, "安装目录位于 OneDrive 同步路径下，文件锁定或云同步可能影响运行时稳定性。")
	}
	if removableFn != nil && removableFn(cleaned) {
		warnings = append(warnings, "安装目录位于可移动磁盘上，磁盘移除或休眠可能导致 NekoDropService 服务异常。")
	}
	return warnings, nil
}

func checkNoReparsePoints(cleaned, vol string) error {
	rootStop := string(filepath.Separator)
	if vol != "" {
		rootStop = vol + string(filepath.Separator)
	}

	cur := cleaned
	for step := 0; step < 64; step++ {
		if cur == "" || strings.EqualFold(cur, rootStop) || strings.EqualFold(cur, vol) || cur == "." {
			break
		}
		if info, err := os.Lstat(cur); err == nil {
			if info.Mode()&os.ModeSymlink != 0 || isReparsePoint(cur) {
				return fmt.Errorf("%w: 安装目录及父目录不能包含符号链接或重解析点", ErrInvalidInstallDir)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: 无法检查安装目录属性", ErrInvalidInstallDir)
		}

		// On non-Windows hosts (e.g. macOS /var -> /private/var), only inspect target and immediate parent.
		if runtime.GOOS != "windows" && step >= 1 {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil
}

// HasPythonEngine reports whether both python.exe and engine.py are resolved.
func (r RuntimePaths) HasPythonEngine() bool {
	return r.PythonExe != "" && r.EngineScript != ""
}

// RestoreResult records the outcome of NIC driver restoration to Windows OEM drivers.
type RestoreResult struct {
	Restored  bool   `json:"restored"`
	Method    string `json:"method"`
	Message   string `json:"message"`
	DriverOff bool   `json:"driver_off"`
}

// Restorer guarantees multi-layer restoration of the Wi-Fi NIC to Windows OEM drivers.
type Restorer interface {
	ResetAndGiveBack(ctx context.Context, paths RuntimePaths, pipe PipeClient) RestoreResult
}

// ValidateRuntimeDir checks user-configured runtime_dir for safety without allowing traversal.
func ValidateRuntimeDir(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", errors.New("runtime_dir contains invalid null byte")
	}
	for _, seg := range strings.FieldsFunc(trimmed, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", errors.New("runtime_dir must not contain parent directory traversal")
		}
	}
	cleaned := filepath.Clean(trimmed)
	if !filepath.IsAbs(cleaned) {
		return "", errors.New("runtime_dir must be an absolute directory path")
	}
	return cleaned, nil
}

// DiscoverRuntime locates sidecar executables in priority order:
// 1. User-configured runtime_dir
// 2. <ExecutableDir>/plugins/airdrop
// 3. %ProgramFiles%\nekodrop (Windows)
func DiscoverRuntime(configuredDir, executablePath string) RuntimePaths {
	type candidate struct {
		source string
		dir    string
	}
	bundledDir, bundledErr := ResolveBundledRuntimeDir(executablePath)
	candidates := make([]candidate, 0, 3)
	if validDir, err := ValidateRuntimeDir(configuredDir); err == nil && validDir != "" {
		candidates = append(candidates, candidate{source: "configured", dir: validDir})
	}
	if bundledErr == nil && bundledDir != "" {
		candidates = append(candidates, candidate{
			source: "bundled",
			dir:    bundledDir,
		})
	}
	if runtime.GOOS == "windows" {
		if pf := strings.TrimSpace(os.Getenv("ProgramFiles")); pf != "" {
			candidates = append(candidates, candidate{
				source: "nekodrop",
				dir:    filepath.Join(pf, "nekodrop"),
			})
		}
	}

	for _, cand := range candidates {
		if res, ok := inspectRuntimeDir(cand.dir, cand.source); ok {
			if bundledErr == nil && bundledDir != "" {
				res.BundledDir = bundledDir
			}
			return res
		}
	}
	return RuntimePaths{
		Ready:      false,
		BundledDir: bundledDir,
	}
}

type runtimeManifestJSON struct {
	Version        string `json:"version"`
	AppleIDVariant string `json:"appleid_variant"`
	Source         string `json:"source"`
	MinAppVersion  string `json:"min_app_version"`
}

func readSmallJSON(path string, dst any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64*1024))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func inspectRuntimeDir(dir, source string) (RuntimePaths, bool) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return RuntimePaths{}, false
	}
	out := RuntimePaths{
		RootDir:        dir,
		DiscoveredFrom: source,
	}
	serviceCandidates := []string{
		filepath.Join(dir, "NekoDropService.exe"),
		filepath.Join(dir, "service", "NekoDropService.exe"),
	}
	for _, p := range serviceCandidates {
		if isRegularFile(p) {
			out.ServiceExe = p
			break
		}
	}
	restoreCandidates := []string{
		filepath.Join(dir, "restore.ps1"),
		filepath.Join(dir, "installer", "restore.ps1"),
	}
	for _, p := range restoreCandidates {
		if isRegularFile(p) {
			out.RestoreScript = p
			break
		}
	}
	installScriptPath := filepath.Join(dir, "install-airdrop.ps1")
	if isRegularFile(installScriptPath) {
		out.InstallScript = installScriptPath
	}
	uninstallScriptPath := filepath.Join(dir, "uninstall-airdrop.ps1")
	if isRegularFile(uninstallScriptPath) {
		out.UninstallScript = uninstallScriptPath
	}
	driverInfPath := filepath.Join(dir, "driver", "winawdl_regproxy.inf")
	if isRegularFile(driverInfPath) {
		out.DriverInf = driverInfPath
	}
	managedMarkerPath := filepath.Join(dir, ".localbridge-managed.json")
	if isRegularFile(managedMarkerPath) {
		out.ManagedByLocalBridge = true
		var meta runtimeManifestJSON
		if err := readSmallJSON(managedMarkerPath, &meta); err == nil {
			out.RuntimeVersion = strings.TrimSpace(meta.Version)
			out.AppleIDVariant = strings.TrimSpace(meta.AppleIDVariant)
			out.ManifestSource = strings.TrimSpace(meta.Source)
		}
	}
	downloadedMarkerPath := filepath.Join(dir, ".localbridge-downloaded")
	if isRegularFile(downloadedMarkerPath) {
		out.DownloadedMarker = true
	}
	manifestPath := filepath.Join(dir, "manifest.json")
	if isRegularFile(manifestPath) {
		out.ManifestPath = manifestPath
		var manifest runtimeManifestJSON
		if err := readSmallJSON(manifestPath, &manifest); err == nil {
			if v := strings.TrimSpace(manifest.Version); v != "" {
				out.RuntimeVersion = v
			}
			if v := strings.TrimSpace(manifest.AppleIDVariant); v != "" {
				out.AppleIDVariant = v
			}
			if v := strings.TrimSpace(manifest.Source); v != "" {
				out.ManifestSource = v
			}
			if v := strings.TrimSpace(manifest.MinAppVersion); v != "" {
				out.MinAppVersion = v
			}
		}
	}
	engineScriptCandidates := []string{
		filepath.Join(dir, "airdrop", "engine.py"),
		filepath.Join(dir, "engine.py"),
	}
	for _, p := range engineScriptCandidates {
		if isRegularFile(p) {
			out.EngineScript = p
			break
		}
	}
	pythonCandidates := []string{
		filepath.Join(dir, "python", "python.exe"),
	}
	for _, p := range pythonCandidates {
		if isRegularFile(p) {
			out.PythonExe = p
			break
		}
	}
	if out.PythonExe == "" && out.EngineScript != "" {
		out.PythonExe = findSystemPython()
	}
	opensslCandidate := filepath.Join(dir, "openssl")
	if st, err := os.Stat(opensslCandidate); err == nil && st.IsDir() {
		out.OpenSSLDir = opensslCandidate
	}
	appleIDCandidates := []string{
		filepath.Join(dir, "appleid", "appleid.exe"),
		filepath.Join(dir, "appleid.exe"),
	}
	for _, p := range appleIDCandidates {
		if isRegularFile(p) {
			out.AppleIDExe = p
			break
		}
	}

	engineCandidates := []string{
		filepath.Join(dir, "nekodrop-airdrop.exe"),
		filepath.Join(dir, "airdrop.exe"),
		filepath.Join(dir, "opendrop.py"),
		filepath.Join(dir, "airdrop.py"),
	}
	for _, p := range engineCandidates {
		if isRegularFile(p) {
			out.EngineBinary = p
			break
		}
	}
	if out.EngineBinary == "" && out.HasPythonEngine() {
		out.EngineBinary = out.EngineScript
	}
	if out.ServiceExe != "" || out.RestoreScript != "" || out.EngineBinary != "" || out.EngineScript != "" {
		out.Ready = out.ServiceExe != ""
		return out, true
	}
	return RuntimePaths{}, false
}

func findSystemPython() string {
	for _, name := range []string{"python.exe", "python3", "python"} {
		if p, err := exec.LookPath(name); err == nil {
			if !strings.Contains(strings.ToLower(p), "windowsapps") {
				return p
			}
		}
	}
	return ""
}

func isRegularFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular()
}

// SanitizeReceiveFilename enforces a strict single-segment filename suitable for Windows
// and rejects traversal, path separators, control characters, and Windows reserved device names.
func SanitizeReceiveFilename(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("filename must not be empty")
	}
	for _, r := range name {
		if r < 32 || r == 127 || unicode.IsControl(r) {
			return "", errors.New("filename contains control characters")
		}
	}
	if strings.ContainsAny(name, `/\:*?"<>|`) || strings.Contains(name, "..") {
		return "", errors.New("filename contains invalid path characters")
	}
	if name == "." || name == ".." || strings.HasSuffix(name, ".") {
		return "", errors.New("filename contains invalid path characters")
	}
	stem := strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name)))
	stem = strings.TrimRight(stem, ". ")
	switch stem {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return "", errors.New("filename uses a reserved device name")
	}
	return name, nil
}

// ResolveSafeReceivePath verifies receiveDir is clean and allocates a non-colliding
// destination path inside receiveDir without following symlinks outside it.
func ResolveSafeReceivePath(receiveDir, rawName string) (string, string, error) {
	if strings.TrimSpace(receiveDir) == "" {
		return "", "", errors.New("receive directory is not configured")
	}
	absDir, err := filepath.Abs(filepath.Clean(receiveDir))
	if err != nil {
		return "", "", fmt.Errorf("resolve receive directory: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o700); err != nil {
		return "", "", fmt.Errorf("create receive directory: %w", err)
	}
	safeName, err := SanitizeReceiveFilename(rawName)
	if err != nil {
		return "", "", err
	}
	ext := filepath.Ext(safeName)
	stem := strings.TrimSuffix(safeName, ext)
	for attempt := 0; attempt < 1000; attempt++ {
		candidateName := safeName
		if attempt > 0 {
			candidateName = fmt.Sprintf("%s (%d)%s", stem, attempt, ext)
		}
		candidatePath := filepath.Join(absDir, candidateName)
		rel, relErr := filepath.Rel(absDir, candidatePath)
		if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", "", errors.New("destination escapes receive directory")
		}
		if _, err := os.Lstat(candidatePath); errors.Is(err, os.ErrNotExist) {
			return candidatePath, candidateName, nil
		}
	}
	return "", "", errors.New("could not allocate unique receive filename")
}

func waitForPipeOff(ctx context.Context, pipe PipeClient, timeout time.Duration) bool {
	if pipe == nil {
		return false
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return false
		}
		status, err := pipe.Status(ctx)
		if err != nil {
			// If service stopped/exited, pipe unavailability is consistent with off; keep checking briefly or treat handled
			return false
		}
		if status.Radio == "" || status.Radio == "off" {
			return true
		}
		time.Sleep(150 * time.Millisecond)
	}
	return false
}

var (
	reQuotedWinPath       = regexp.MustCompile(`"[a-zA-Z]:[\\/][^"\r\n]*"`)
	reSingleQuotedWinPath = regexp.MustCompile(`'[a-zA-Z]:[\\/][^'\r\n]*'`)
	reQuotedUNCPath       = regexp.MustCompile(`"\\\\[^"\r\n]+"`)
	reSingleQuotedUNCPath = regexp.MustCompile(`'\\\\[^'\r\n]+'`)
	reUnquotedUNCPath     = regexp.MustCompile(`\\\\[^\s"'<>|\r\n]+`)
	reUnquotedWinPath     = regexp.MustCompile(`[a-zA-Z]:[\\/][^\s"'<>|;,()\r\n]*`)
	reUnixSensitivePath   = regexp.MustCompile(`/(?:Users|home|tmp|var|private)/[^\s"'<>|;,()\r\n]+`)
)

// sanitizeDiagnosticText strips raw host drive, UNC, and user home paths from error/diagnostic strings.
func sanitizeDiagnosticText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = reQuotedUNCPath.ReplaceAllString(s, `"<unc-path>"`)
	s = reSingleQuotedUNCPath.ReplaceAllString(s, `'<unc-path>'`)
	s = reQuotedWinPath.ReplaceAllString(s, `"<path>"`)
	s = reSingleQuotedWinPath.ReplaceAllString(s, `'<path>'`)
	s = reUnquotedUNCPath.ReplaceAllString(s, `<unc-path>`)
	s = reUnquotedWinPath.ReplaceAllString(s, `<path>`)
	s = reUnixSensitivePath.ReplaceAllString(s, `<path>`)
	if len(s) > 1000 {
		s = s[:1000] + "..."
	}
	return s
}

func parseSCQueryConfig(out string) (binaryPath, startType string) {
	lines := strings.Split(out, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		upper := strings.ToUpper(trimmed)
		colonIdx := strings.IndexByte(trimmed, ':')
		if colonIdx < 0 {
			continue
		}
		key := strings.ToUpper(strings.TrimSpace(trimmed[:colonIdx]))
		val := strings.TrimSpace(trimmed[colonIdx+1:])

		switch {
		case strings.Contains(key, "BINARY_PATH_NAME") || strings.Contains(upper, "BINARY_PATH_NAME"):
			binaryPath = extractServiceExecutablePath(val)
		case strings.Contains(key, "START_TYPE") || strings.Contains(upper, "START_TYPE"):
			upperVal := strings.ToUpper(val)
			switch {
			case strings.Contains(upperVal, "AUTO_START") || strings.HasPrefix(upperVal, "2"):
				startType = "auto"
			case strings.Contains(upperVal, "DEMAND_START") || strings.HasPrefix(upperVal, "3"):
				startType = "demand"
			case strings.Contains(upperVal, "DISABLED") || strings.HasPrefix(upperVal, "4"):
				startType = "disabled"
			}
		}
	}
	return binaryPath, startType
}

// extractServiceExecutablePath extracts the executable path from a Windows service
// BINARY_PATH_NAME value, handling quoted paths with spaces and Unicode characters.
func extractServiceExecutablePath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, `"`) {
		rest := s[1:]
		if end := strings.IndexByte(rest, '"'); end >= 0 {
			p := strings.TrimSpace(rest[:end])
			if p == "" {
				return ""
			}
			return filepath.Clean(p)
		}
		return filepath.Clean(strings.TrimSpace(rest))
	}
	lower := strings.ToLower(s)
	searchFrom := 0
	for {
		idx := strings.Index(lower[searchFrom:], ".exe")
		if idx < 0 {
			break
		}
		endIdx := searchFrom + idx + 4
		if endIdx == len(s) || s[endIdx] == ' ' || s[endIdx] == '\t' {
			return filepath.Clean(strings.TrimSpace(s[:endIdx]))
		}
		searchFrom = endIdx
	}
	if sp := strings.IndexAny(s, " \t"); sp > 0 {
		return filepath.Clean(s[:sp])
	}
	return filepath.Clean(s)
}
