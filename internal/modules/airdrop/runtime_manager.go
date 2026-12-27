package airdrop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrExternalServiceExists indicates an external standalone NekoDropService is already registered.
	ErrExternalServiceExists = errors.New("检测到系统已安装独立版 NekoDrop 服务，需确认接管后方可切换")
	// ErrExternalServiceProtected indicates uninstalling an external standalone NekoDropService requires force=true.
	ErrExternalServiceProtected = errors.New("当前 NekoDropService 属于独立安装版，受保护无法直接卸载")
	// ErrRuntimeConflict indicates a conflicting standalone nekodrop.exe process is running.
	ErrRuntimeConflict = errors.New("检测到独立版 NekoDrop 客户端 (nekodrop.exe) 正在运行，请先关闭后重试")
	// ErrOperationBusy indicates another runtime lifecycle operation is currently in progress.
	ErrOperationBusy = errors.New("运行时操作正在进行中，请稍候")
)

// RuntimeProgress reports progress for async download, import, provision, repair, or uninstall actions.
type RuntimeProgress struct {
	Action     string    `json:"action"`
	Percent    int       `json:"percent"`
	BytesDone  int64     `json:"bytes_done"`
	BytesTotal int64     `json:"bytes_total"`
	Message    string    `json:"message"`
	Error      string    `json:"error"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// RuntimeStatus is the sanitized, path-free runtime lifecycle snapshot for AirDrop.
type RuntimeStatus struct {
	PluginID             string          `json:"plugin_id"`
	RuntimeKind          string          `json:"runtime_kind"`
	State                string          `json:"state"`
	Source               string          `json:"source"`
	InstalledVersion     string          `json:"installed_version"`
	Variant              string          `json:"variant"`
	ManagedByLocalBridge bool            `json:"managed_by_localbridge"`
	ServiceInstalled     bool            `json:"service_installed"`
	ServiceRunning       bool            `json:"service_running"`
	ServicePathMismatch  bool            `json:"service_path_mismatch"`
	ConflictDetected     bool            `json:"conflict_detected"`
	ConflictDetail       string          `json:"conflict_detail"`
	CanProvision         bool            `json:"can_provision"`
	CanRepair            bool            `json:"can_repair"`
	CanUninstall         bool            `json:"can_uninstall"`
	CanSwitchToBundled   bool            `json:"can_switch_to_bundled"`
	PendingUpgrade       bool            `json:"pending_upgrade"`
	Warnings             []string        `json:"warnings"`
	Notice               string          `json:"notice"`
	Progress             RuntimeProgress `json:"progress"`
}

// ManifestEntry describes a single downloadable runtime entry in plugins-manifest.json.
type ManifestEntry struct {
	ID             string `json:"id"`
	Version        string `json:"version"`
	MinAppVersion  string `json:"min_app_version"`
	AssetName      string `json:"asset_name"`
	DownloadURL    string `json:"download_url"`
	SizeBytes      int64  `json:"size_bytes"`
	SHA256         string `json:"sha256"`
	AppleIDVariant string `json:"appleid_variant"`
}

// RuntimeManager coordinates AirDrop sidecar discovery, download, ZIP import, UAC provisioning, repair, and uninstall.
type RuntimeManager struct {
	Executable         string
	DataDir            string
	AppVersion         string
	Module             *Module
	QueryServiceFn     func(context.Context) ServiceDetails
	DetectConflictFn   func(context.Context) bool
	RunElevatedFn      func(ctx context.Context, scriptPath string, args []string, errorFile string) error
	StartServiceFn     func(ctx context.Context) error
	IsRemovableFn      func(dir string) bool
	ProbeWritableFn    func(dir string) bool
	Now                func() time.Time
	MarketSettingsFn   func() (manifestURL, mirrorBase string)
	FetchManifestFn    func(ctx context.Context, manifestURL, mirrorBase string) (ManifestEntry, error)
	BuildMirroredURLFn func(rawURL, mirrorBase string) (string, error)
	DownloadFileFn     func(ctx context.Context, downloadURL, destPath, expectedSHA256 string, onProgress func(done, total int64)) error
	ExtractZipFn       func(ctx context.Context, zipPath, destDir string) error
	DisablePluginFn    func(ctx context.Context) error

	mu       sync.Mutex
	busy     bool
	progress RuntimeProgress
}

// NewRuntimeManager creates a RuntimeManager with production OS defaults where not overridden.
func NewRuntimeManager(executable, dataDir string, mod *Module) *RuntimeManager {
	return &RuntimeManager{
		Executable: executable,
		DataDir:    dataDir,
		Module:     mod,
		Now:        func() time.Time { return time.Now().UTC() },
	}
}

func (rm *RuntimeManager) now() time.Time {
	if rm.Now != nil {
		return rm.Now()
	}
	return time.Now().UTC()
}

func (rm *RuntimeManager) queryService(ctx context.Context) ServiceDetails {
	if rm.QueryServiceFn != nil {
		return rm.QueryServiceFn(ctx)
	}
	return queryServiceDetails(ctx)
}

func (rm *RuntimeManager) detectConflict(ctx context.Context) bool {
	if rm.DetectConflictFn != nil {
		return rm.DetectConflictFn(ctx)
	}
	return detectStandaloneNekoDropClient(ctx)
}

func (rm *RuntimeManager) runElevated(ctx context.Context, scriptPath string, args []string, errorFile string) error {
	if rm.RunElevatedFn != nil {
		return rm.RunElevatedFn(ctx, scriptPath, args, errorFile)
	}
	return runElevatedPowerShellScript(ctx, scriptPath, args, errorFile)
}

func (rm *RuntimeManager) startService(ctx context.Context) error {
	if rm.StartServiceFn != nil {
		return rm.StartServiceFn(ctx)
	}
	return startServiceElevated(ctx)
}

func (rm *RuntimeManager) isRemovable(dir string) bool {
	if rm.IsRemovableFn != nil {
		return rm.IsRemovableFn(dir)
	}
	return isRemovableDrive(dir)
}

func (rm *RuntimeManager) isDirWritable(dir string) bool {
	if rm.ProbeWritableFn != nil {
		return rm.ProbeWritableFn(dir)
	}
	return probeDirWritable(dir)
}

func (rm *RuntimeManager) resolveExecutable() string {
	if strings.TrimSpace(rm.Executable) != "" {
		return rm.Executable
	}
	if rm.Module != nil && strings.TrimSpace(rm.Module.opts.Executable) != "" {
		return rm.Module.opts.Executable
	}
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return ""
}

func (rm *RuntimeManager) resolveBundledDir() (string, error) {
	return ResolveBundledRuntimeDir(rm.resolveExecutable())
}

func (rm *RuntimeManager) resolveConfiguredDir() string {
	if rm.Module == nil {
		return ""
	}
	raw := rm.Module.ConfiguredRuntimeDir()
	valid, err := ValidateRuntimeDir(raw)
	if err != nil {
		return ""
	}
	return valid
}

func (rm *RuntimeManager) resolveStageDir() string {
	if strings.TrimSpace(rm.DataDir) != "" {
		return filepath.Join(rm.DataDir, "staging", "airdrop", "ready")
	}
	if bundledDir, err := rm.resolveBundledDir(); err == nil && bundledDir != "" {
		return filepath.Join(filepath.Dir(bundledDir), ".airdrop-staging", "ready")
	}
	return filepath.Join(os.TempDir(), "localbridge-airdrop-staging", "ready")
}

func (rm *RuntimeManager) errorFilePath(filename string) string {
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		return filepath.Join(pd, "LocalBridge", filename)
	}
	if strings.TrimSpace(rm.DataDir) != "" {
		return filepath.Join(rm.DataDir, filename)
	}
	return filepath.Join(os.TempDir(), filename)
}

// Status computes the current sanitized runtime lifecycle status for AirDrop.
func (rm *RuntimeManager) Status(ctx context.Context) RuntimeStatus {
	if ctx == nil {
		ctx = context.Background()
	}

	bundledDir, bundledErr := rm.resolveBundledDir()
	configuredDir := rm.resolveConfiguredDir()
	stageDir := rm.resolveStageDir()

	var (
		bundledPaths    RuntimePaths
		bundledOK       bool
		configuredPaths RuntimePaths
		configuredOK    bool
		stagePaths      RuntimePaths
		stageOK         bool
	)
	if bundledErr == nil && bundledDir != "" {
		bundledPaths, bundledOK = inspectRuntimeDir(bundledDir, "bundled")
	}
	if configuredDir != "" {
		configuredPaths, configuredOK = inspectRuntimeDir(configuredDir, "configured")
	}
	if stageDir != "" {
		stagePaths, stageOK = inspectRuntimeDir(stageDir, "staged")
	}

	targetForValidation := bundledDir
	if configuredDir != "" && (configuredOK || !bundledOK) {
		targetForValidation = configuredDir
	}

	var dirWarnings []string
	var dirValidationErr error
	if targetForValidation != "" {
		dirWarnings, dirValidationErr = validateInplaceInstallDirWithRemovable(targetForValidation, rm.isRemovable)
	} else if bundledErr != nil {
		dirValidationErr = bundledErr
	}

	svc := rm.queryService(ctx)
	conflict := rm.detectConflict(ctx)

	eval := evaluateRuntimeState(runtimeEvalInput{
		BundledDir:       bundledDir,
		ConfiguredDir:    configuredDir,
		BundledPaths:     bundledPaths,
		BundledOK:        bundledOK,
		ConfiguredPaths:  configuredPaths,
		ConfiguredOK:     configuredOK,
		StagePaths:       stagePaths,
		StageOK:          stageOK,
		Service:          svc,
		Conflict:         conflict,
		AppVersion:       rm.AppVersion,
		DirValidationErr: dirValidationErr,
		DirWarnings:      dirWarnings,
	})

	rm.mu.Lock()
	prog := rm.progress
	rm.mu.Unlock()
	if prog.Action == "" {
		prog.Action = "idle"
	}
	if prog.UpdatedAt.IsZero() {
		prog.UpdatedAt = rm.now()
	}
	prog.Message = sanitizeDiagnosticText(prog.Message)
	prog.Error = sanitizeDiagnosticText(prog.Error)
	eval.Progress = prog

	if eval.Warnings == nil {
		eval.Warnings = []string{}
	}
	return eval
}

type runtimeEvalInput struct {
	BundledDir       string
	ConfiguredDir    string
	BundledPaths     RuntimePaths
	BundledOK        bool
	ConfiguredPaths  RuntimePaths
	ConfiguredOK     bool
	StagePaths       RuntimePaths
	StageOK          bool
	Service          ServiceDetails
	Conflict         bool
	AppVersion       string
	DirValidationErr error
	DirWarnings      []string
}

func evaluateRuntimeState(in runtimeEvalInput) RuntimeStatus {
	warnings := make([]string, 0, len(in.DirWarnings))
	for _, w := range in.DirWarnings {
		if sanitized := sanitizeDiagnosticText(w); sanitized != "" {
			warnings = append(warnings, sanitized)
		}
	}

	status := RuntimeStatus{
		PluginID:    "airdrop",
		RuntimeKind: "sidecar_service",
		Warnings:    warnings,
		Progress: RuntimeProgress{
			Action: "idle",
		},
	}

	svcInstalled := in.Service.State == "running" || in.Service.State == "stopped"
	svcRunning := in.Service.State == "running"
	pendingUpgrade := in.StageOK && in.StagePaths.ServiceExe != ""

	status.ServiceInstalled = svcInstalled
	status.ServiceRunning = svcRunning
	status.PendingUpgrade = pendingUpgrade

	var localPaths RuntimePaths
	var localSource string
	if in.ConfiguredDir != "" && in.ConfiguredOK && in.ConfiguredPaths.ServiceExe != "" {
		localPaths = in.ConfiguredPaths
		localSource = "configured"
	} else if in.BundledOK && in.BundledPaths.ServiceExe != "" {
		localPaths = in.BundledPaths
		localSource = determineBundledOrDownloadedSource(in.BundledPaths)
	}

	svcBin := strings.TrimSpace(in.Service.BinaryPath)
	svcDir := ""
	if svcBin != "" {
		svcDir = filepath.Dir(svcBin)
	}

	svcMatchesBundled := svcInstalled && in.BundledOK && in.BundledPaths.ServiceExe != "" && equalPaths(svcBin, in.BundledPaths.ServiceExe)
	svcMatchesConfigured := svcInstalled && in.ConfiguredOK && in.ConfiguredPaths.ServiceExe != "" && equalPaths(svcBin, in.ConfiguredPaths.ServiceExe)

	if svcInstalled {
		switch {
		case svcMatchesBundled:
			status.Source = determineBundledOrDownloadedSource(in.BundledPaths)
			status.InstalledVersion = in.BundledPaths.RuntimeVersion
			status.Variant = normalizeAppleIDVariant(in.BundledPaths.AppleIDVariant)
			status.ManagedByLocalBridge = in.BundledPaths.ManagedByLocalBridge
			status.ServicePathMismatch = false
			status.CanProvision = pendingUpgrade
			status.CanRepair = in.BundledPaths.InstallScript != "" || pendingUpgrade
			status.CanUninstall = in.BundledPaths.UninstallScript != "" || status.ManagedByLocalBridge
		case svcMatchesConfigured:
			status.Source = "configured"
			status.InstalledVersion = in.ConfiguredPaths.RuntimeVersion
			status.Variant = normalizeAppleIDVariant(in.ConfiguredPaths.AppleIDVariant)
			status.ManagedByLocalBridge = in.ConfiguredPaths.ManagedByLocalBridge
			status.ServicePathMismatch = false
			status.CanSwitchToBundled = (in.BundledOK && in.BundledPaths.ServiceExe != "") || pendingUpgrade
			status.CanRepair = in.ConfiguredPaths.InstallScript != ""
			status.CanUninstall = in.ConfiguredPaths.ManagedByLocalBridge && in.ConfiguredPaths.UninstallScript != ""
		default:
			if isExternalStandaloneService(in.Service, in.BundledDir, in.ConfiguredDir) {
				status.Source = "external_nekodrop"
				status.ManagedByLocalBridge = false
				status.ServicePathMismatch = false
				if extPaths, ok := inspectRuntimeDir(svcDir, "external_nekodrop"); ok {
					status.InstalledVersion = extPaths.RuntimeVersion
					status.Variant = normalizeAppleIDVariant(extPaths.AppleIDVariant)
				}
				status.CanSwitchToBundled = (in.BundledOK && in.BundledPaths.ServiceExe != "") || pendingUpgrade
				status.CanRepair = false
				status.CanUninstall = false
			} else {
				status.ServicePathMismatch = true
				svcManaged := svcDir != "" && isRegularFile(filepath.Join(svcDir, ".localbridge-managed.json"))
				status.ManagedByLocalBridge = svcManaged || looksLikeLocalBridgePluginDir(svcDir) || in.BundledPaths.ManagedByLocalBridge
				if localPaths.ServiceExe != "" {
					status.Source = localSource
					status.InstalledVersion = localPaths.RuntimeVersion
					status.Variant = normalizeAppleIDVariant(localPaths.AppleIDVariant)
				}
				status.CanRepair = (in.BundledOK && in.BundledPaths.InstallScript != "") ||
					(in.ConfiguredOK && in.ConfiguredPaths.InstallScript != "") ||
					(in.StageOK && in.StagePaths.InstallScript != "")
				status.CanUninstall = status.ManagedByLocalBridge &&
					((in.BundledOK && in.BundledPaths.UninstallScript != "") ||
						(in.ConfiguredOK && in.ConfiguredPaths.UninstallScript != ""))
			}
		}
	} else {
		if localPaths.ServiceExe != "" {
			status.Source = localSource
			status.InstalledVersion = localPaths.RuntimeVersion
			status.Variant = normalizeAppleIDVariant(localPaths.AppleIDVariant)
			status.ManagedByLocalBridge = localPaths.ManagedByLocalBridge
			status.CanProvision = true
		} else if pendingUpgrade {
			status.Source = "downloaded"
			status.InstalledVersion = in.StagePaths.RuntimeVersion
			status.Variant = normalizeAppleIDVariant(in.StagePaths.AppleIDVariant)
			status.CanProvision = true
		}
	}

	// State resolution (strict precedence)
	switch {
	case in.Service.State == "unsupported":
		status.State = "incompatible"
		status.CanProvision = false
		status.CanRepair = false
		status.CanUninstall = false
		status.CanSwitchToBundled = false
		status.Notice = "AirDrop 网卡侧车服务仅支持 Windows 平台。"
	case !isAppVersionCompatible(in.AppVersion, localPaths.MinAppVersion):
		status.State = "incompatible"
		status.CanProvision = false
		status.CanRepair = false
		status.CanSwitchToBundled = false
		status.Notice = fmt.Sprintf("当前运行时要求 LocalBridge >= %s，请先升级 LocalBridge 主程序。", localPaths.MinAppVersion)
	case in.Conflict:
		status.State = "conflict"
		status.ConflictDetected = true
		status.ConflictDetail = "检测到独立版 NekoDrop 客户端 (nekodrop.exe) 正在运行，可能争夺控制管道或网卡状态，请先退出独立版 NekoDrop 后刷新状态。"
		status.Notice = status.ConflictDetail
		status.CanProvision = false
		status.CanRepair = false
		status.CanUninstall = false
		status.CanSwitchToBundled = false
	case in.DirValidationErr != nil:
		status.State = "error"
		status.Notice = sanitizeDiagnosticText(in.DirValidationErr.Error())
		status.CanProvision = false
		status.CanRepair = false
	case status.ServicePathMismatch:
		status.State = "path_mismatch"
		status.Notice = "检测到 NekoDropService 服务注册路径与当前运行时目录不一致，请点击「修复服务」以重新注册到当前目录。"
	case svcInstalled:
		status.State = "ready"
		switch {
		case pendingUpgrade:
			status.Notice = "已下载新版 AirDrop 运行时并暂存，点击「初始化 / 升级」应用更新。"
		case !svcRunning:
			status.Notice = "NekoDropService 已安装但当前未运行；标准用户权限无法直接启动系统服务，请点击「启动服务（UAC）」启动。"
		case status.Source == "external_nekodrop":
			if status.CanSwitchToBundled {
				status.Notice = "当前正在复用系统已安装的独立版 NekoDropService 服务（非 LocalBridge 托管）；也可切换为 LocalBridge 内置运行时。"
			} else {
				status.Notice = "当前正在复用系统已安装的独立版 NekoDropService 服务（非 LocalBridge 托管）。"
			}
		}
	case localPaths.ServiceExe != "" || pendingUpgrade:
		status.State = "bundled_uninitialized"
		status.Notice = "检测到本地 AirDrop 运行时文件，但 NekoDropService 系统服务尚未初始化安装。点击「一键初始化」完成配置。"
	case bundledOrConfiguredIncomplete(in.BundledDir, in.ConfiguredDir, in.BundledOK, in.ConfiguredOK):
		status.State = "error"
		status.Notice = "检测到不完整的 AirDrop 运行时目录（缺少 NekoDropService.exe），请重新下载或导入完整运行时安装包。"
	default:
		status.State = "not_installed"
		status.Notice = "尚未安装 AirDrop 运行时。可点击「一键下载」或导入本地运行时 ZIP 安装包。"
	}

	return status
}

func bundledOrConfiguredIncomplete(bundledDir, configuredDir string, bundledOK, configuredOK bool) bool {
	if !bundledOK && bundledDir != "" {
		if isRegularFile(filepath.Join(bundledDir, "manifest.json")) || isRegularFile(filepath.Join(bundledDir, "install-airdrop.ps1")) {
			return true
		}
	}
	if !configuredOK && configuredDir != "" {
		if isRegularFile(filepath.Join(configuredDir, "manifest.json")) || isRegularFile(filepath.Join(configuredDir, "install-airdrop.ps1")) {
			return true
		}
	}
	return false
}

func determineBundledOrDownloadedSource(rp RuntimePaths) string {
	if rp.DownloadedMarker || strings.EqualFold(rp.ManifestSource, "downloaded") {
		return "downloaded"
	}
	return "bundled"
}

func normalizeAppleIDVariant(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "localbridge-patched", "upstream":
		return v
	default:
		return ""
	}
}

func isExternalStandaloneService(svc ServiceDetails, bundledDir, configuredDir string) bool {
	if svc.State != "running" && svc.State != "stopped" {
		return false
	}
	bin := strings.TrimSpace(svc.BinaryPath)
	if bin == "" || !isRegularFile(bin) {
		return false
	}
	svcDir := filepath.Dir(bin)
	if bundledDir != "" && equalPaths(svcDir, bundledDir) {
		return false
	}
	if configuredDir != "" && equalPaths(svcDir, configuredDir) {
		return false
	}
	if isRegularFile(filepath.Join(svcDir, ".localbridge-managed.json")) {
		return false
	}
	if looksLikeLocalBridgePluginDir(svcDir) {
		return false
	}
	return true
}

func looksLikeLocalBridgePluginDir(dir string) bool {
	slashed := strings.ToLower(filepath.ToSlash(filepath.Clean(dir)))
	return strings.HasSuffix(slashed, "/plugins/airdrop")
}

func equalPaths(a, b string) bool {
	ca := strings.TrimSpace(a)
	cb := strings.TrimSpace(b)
	if ca == "" || cb == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(ca), filepath.Clean(cb))
}

func (rm *RuntimeManager) tryBeginOp(action, message string) error {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if rm.busy {
		return ErrOperationBusy
	}
	rm.busy = true
	rm.progress = RuntimeProgress{
		Action:    action,
		Percent:   0,
		Message:   sanitizeDiagnosticText(message),
		UpdatedAt: rm.now(),
	}
	return nil
}

func (rm *RuntimeManager) setProgress(action string, percent int, done, total int64, message, errMsg string) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	rm.progress = RuntimeProgress{
		Action:     action,
		Percent:    percent,
		BytesDone:  done,
		BytesTotal: total,
		Message:    sanitizeDiagnosticText(message),
		Error:      sanitizeDiagnosticText(errMsg),
		UpdatedAt:  rm.now(),
	}
}

func (rm *RuntimeManager) endOp(message string, opErr error) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.busy = false
	pct := rm.progress.Percent
	if opErr == nil {
		pct = 100
	}
	errStr := ""
	if opErr != nil {
		errStr = sanitizeDiagnosticText(opErr.Error())
	}
	rm.progress = RuntimeProgress{
		Action:     "idle",
		Percent:    pct,
		BytesDone:  rm.progress.BytesDone,
		BytesTotal: rm.progress.BytesTotal,
		Message:    sanitizeDiagnosticText(message),
		Error:      errStr,
		UpdatedAt:  rm.now(),
	}
}

// StartDownload resolves the runtime package from manifestURL/downloadURL, downloads and verifies SHA-256
// asynchronously, and installs or stages it for UAC provisioning.
func (rm *RuntimeManager) StartDownload(ctx context.Context, manifestURL, mirrorBase, downloadURL, expectedSHA256 string) (RuntimeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	targetDir, err := rm.resolveBundledDir()
	if err != nil {
		return rm.Status(ctx), fmt.Errorf("%w: %v", ErrInvalidInstallDir, err)
	}
	if _, valErr := validateInplaceInstallDirWithRemovable(targetDir, rm.isRemovable); valErr != nil {
		return rm.Status(ctx), valErr
	}
	if rm.DownloadFileFn == nil || rm.ExtractZipFn == nil {
		return rm.Status(ctx), errors.New("运行时下载或解压依赖未配置")
	}

	manifestURL = strings.TrimSpace(manifestURL)
	mirrorBase = strings.TrimSpace(mirrorBase)
	downloadURL = strings.TrimSpace(downloadURL)
	expectedSHA256 = strings.TrimSpace(expectedSHA256)

	if rm.MarketSettingsFn != nil {
		defaultManifest, defaultMirror := rm.MarketSettingsFn()
		if manifestURL == "" {
			manifestURL = strings.TrimSpace(defaultManifest)
		}
		if mirrorBase == "" {
			mirrorBase = strings.TrimSpace(defaultMirror)
		}
	}
	if downloadURL == "" && manifestURL == "" {
		return rm.Status(ctx), errors.New("未配置 manifest_url 或 download_url")
	}
	if downloadURL == "" && rm.FetchManifestFn == nil {
		return rm.Status(ctx), errors.New("运行时清单获取器未配置")
	}

	if err := rm.tryBeginOp("downloading", "正在准备下载 AirDrop 运行时..."); err != nil {
		return rm.Status(ctx), err
	}

	go rm.runDownloadJob(manifestURL, mirrorBase, downloadURL, expectedSHA256, targetDir)
	return rm.Status(ctx), nil
}

func (rm *RuntimeManager) runDownloadJob(manifestURL, mirrorBase, downloadURL, expectedSHA256, targetDir string) {
	bgCtx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	resolvedURL := downloadURL
	resolvedSHA := expectedSHA256
	if resolvedURL == "" {
		rm.setProgress("downloading", 2, 0, 0, "正在获取运行时清单...", "")
		entry, err := rm.FetchManifestFn(bgCtx, manifestURL, mirrorBase)
		if err != nil {
			rm.endOp("", err)
			return
		}
		if !isAppVersionCompatible(rm.AppVersion, entry.MinAppVersion) {
			rm.endOp("", fmt.Errorf("当前运行时要求 LocalBridge >= %s，请先升级主程序", entry.MinAppVersion))
			return
		}
		resolvedURL = strings.TrimSpace(entry.DownloadURL)
		if resolvedSHA == "" {
			resolvedSHA = strings.TrimSpace(entry.SHA256)
		}
	}
	if resolvedURL == "" {
		rm.endOp("", errors.New("运行时清单中未包含有效的下载地址"))
		return
	}
	buildMirror := rm.BuildMirroredURLFn
	if buildMirror == nil {
		buildMirror = defaultBuildMirroredURL
	}
	mirroredURL, err := buildMirror(resolvedURL, mirrorBase)
	if err != nil {
		rm.endOp("", err)
		return
	}
	resolvedURL = mirroredURL

	dlDir := filepath.Dir(rm.resolveStageDir())
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		rm.endOp("", err)
		return
	}
	tmpZip, err := os.CreateTemp(dlDir, "airdrop-download-*.zip")
	if err != nil {
		rm.endOp("", err)
		return
	}
	tmpZipPath := tmpZip.Name()
	_ = tmpZip.Close()
	defer os.Remove(tmpZipPath)

	rm.setProgress("downloading", 5, 0, 0, "正在下载 AirDrop 运行时包...", "")
	err = rm.DownloadFileFn(bgCtx, resolvedURL, tmpZipPath, resolvedSHA, func(done, total int64) {
		pct := 10
		if total > 0 {
			pct = 5 + int((done*75)/total)
		}
		rm.setProgress("downloading", pct, done, total, "正在下载 AirDrop 运行时包...", "")
	})
	if err != nil {
		rm.endOp("", err)
		return
	}

	rm.setProgress("extracting", 85, 0, 0, "正在校验并解压 AirDrop 运行时...", "")
	if err := rm.installFromZip(bgCtx, tmpZipPath, targetDir); err != nil {
		rm.endOp("", err)
		return
	}

	if rm.Module != nil {
		rm.Module.ReloadRuntime(bgCtx)
	}
	rm.endOp("AirDrop 运行时已就绪", nil)
}

func defaultBuildMirroredURL(rawURL, mirrorBase string) (string, error) {
	trimmedRaw := strings.TrimSpace(rawURL)
	if _, err := validateStrictHTTPSURL(trimmedRaw, false); err != nil {
		return "", fmt.Errorf("下载地址不安全: %w", err)
	}
	base := strings.TrimSpace(mirrorBase)
	if base == "" {
		return trimmedRaw, nil
	}
	if _, err := validateStrictHTTPSURL(base, true); err != nil {
		return "", fmt.Errorf("镜像地址不安全: %w", err)
	}
	cleanBase := strings.TrimRight(base, "/")
	if strings.HasPrefix(trimmedRaw, cleanBase+"/") {
		return trimmedRaw, nil
	}
	return cleanBase + "/" + strings.TrimLeft(trimmedRaw, "/"), nil
}

func validateStrictHTTPSURL(raw string, rejectQueryFragment bool) (*url.URL, error) {
	if raw == "" {
		return nil, errors.New("URL 不能为空")
	}
	if strings.ContainsRune(raw, 0) || strings.ContainsAny(raw, " \t\r\n") {
		return nil, errors.New("URL 包含非法空白或控制字符")
	}
	if rejectQueryFragment && strings.ContainsAny(raw, "?#") {
		return nil, errors.New("镜像基础地址不允许包含查询参数或片段")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("URL 解析失败: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return nil, errors.New("仅允许使用 HTTPS 协议地址")
	}
	if strings.TrimSpace(u.Host) == "" {
		return nil, errors.New("URL 缺少有效主机名")
	}
	if u.User != nil {
		return nil, errors.New("URL 不允许包含内嵌凭据")
	}
	if rejectQueryFragment && (u.RawQuery != "" || u.Fragment != "") {
		return nil, errors.New("镜像基础地址不允许包含查询参数或片段")
	}
	return u, nil
}

// ImportZip validates a local runtime ZIP archive, extracts it safely, and installs or stages it.
func (rm *RuntimeManager) ImportZip(ctx context.Context, zipPath, expectedSHA256 string) (RuntimeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(zipPath) == "" {
		return rm.Status(ctx), errors.New("导入文件路径不能为空")
	}
	targetDir, err := rm.resolveBundledDir()
	if err != nil {
		return rm.Status(ctx), fmt.Errorf("%w: %v", ErrInvalidInstallDir, err)
	}
	if _, valErr := validateInplaceInstallDirWithRemovable(targetDir, rm.isRemovable); valErr != nil {
		return rm.Status(ctx), valErr
	}
	if rm.ExtractZipFn == nil {
		return rm.Status(ctx), errors.New("运行时解压依赖未配置")
	}

	if err := rm.tryBeginOp("importing", "正在校验本地安装包..."); err != nil {
		return rm.Status(ctx), err
	}

	var opErr error
	defer func() {
		if opErr != nil {
			rm.endOp("", opErr)
		} else {
			rm.endOp("本地运行时安装包导入完成", nil)
		}
	}()

	if sha := strings.TrimSpace(expectedSHA256); sha != "" {
		rm.setProgress("verifying", 20, 0, 0, "正在校验 SHA-256 摘要...", "")
		if opErr = verifyFileSHA256(zipPath, sha); opErr != nil {
			return rm.Status(ctx), opErr
		}
	}

	rm.setProgress("extracting", 55, 0, 0, "正在解压 AirDrop 运行时...", "")
	if opErr = rm.installFromZip(ctx, zipPath, targetDir); opErr != nil {
		return rm.Status(ctx), opErr
	}

	if rm.Module != nil {
		rm.Module.ReloadRuntime(ctx)
	}
	return rm.Status(ctx), nil
}

func (rm *RuntimeManager) installFromZip(ctx context.Context, zipPath, targetDir string) error {
	stageDir := rm.resolveStageDir()
	stagingParent := filepath.Dir(stageDir)
	if err := os.MkdirAll(stagingParent, 0o755); err != nil {
		return err
	}
	unpackDir, err := os.MkdirTemp(stagingParent, "unpack-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(unpackDir)

	if err := rm.ExtractZipFn(ctx, zipPath, unpackDir); err != nil {
		return err
	}

	extractedRoot := unpackDir
	rp, ok := inspectRuntimeDir(extractedRoot, "downloaded")
	if !ok || rp.ServiceExe == "" {
		nested := filepath.Join(unpackDir, "plugins", "airdrop")
		if nestedRP, nestedOK := inspectRuntimeDir(nested, "downloaded"); nestedOK && nestedRP.ServiceExe != "" {
			extractedRoot = nested
			rp = nestedRP
			ok = true
		}
	}
	if !ok || rp.ServiceExe == "" {
		return errors.New("运行时安装包缺少核心文件 NekoDropService.exe")
	}
	if !isAppVersionCompatible(rm.AppVersion, rp.MinAppVersion) {
		return fmt.Errorf("运行时要求 LocalBridge >= %s，请先升级主程序", rp.MinAppVersion)
	}

	markerPath := filepath.Join(extractedRoot, ".localbridge-downloaded")
	if err := os.WriteFile(markerPath, []byte("downloaded\n"), 0o600); err != nil {
		return err
	}

	// Determine whether in-place replacement is safe or must stage for elevated -StageDir sync.
	needStage := false
	svc := rm.queryService(ctx)
	if svc.State == "running" && equalPaths(svc.BinaryPath, filepath.Join(targetDir, "NekoDropService.exe")) {
		needStage = true
	}

	if !needStage {
		if mkErr := os.MkdirAll(targetDir, 0o755); mkErr != nil {
			if os.IsPermission(mkErr) {
				needStage = true
			} else {
				return mkErr
			}
		} else if !rm.isDirWritable(targetDir) {
			needStage = true
		}
	}

	if needStage {
		if err := os.RemoveAll(stageDir); err != nil {
			return err
		}
		if err := os.MkdirAll(stageDir, 0o755); err != nil {
			return err
		}
		if err := copyDirectoryContents(extractedRoot, stageDir); err != nil {
			_ = os.RemoveAll(stageDir)
			return err
		}
		return nil
	}

	if err := copyDirectoryContents(extractedRoot, targetDir); err != nil {
		if os.IsPermission(err) {
			_ = os.RemoveAll(stageDir)
			if mkErr := os.MkdirAll(stageDir, 0o755); mkErr != nil {
				return mkErr
			}
			if cpErr := copyDirectoryContents(extractedRoot, stageDir); cpErr != nil {
				_ = os.RemoveAll(stageDir)
				return cpErr
			}
			return nil
		}
		return err
	}
	_ = os.RemoveAll(stageDir)
	return nil
}

// Provision runs elevated install-airdrop.ps1 for initial setup, staged upgrade, or forced takeover.
func (rm *RuntimeManager) Provision(ctx context.Context, forceTakeover bool) (RuntimeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := rm.tryBeginOp("provisioning", "正在请求管理员权限初始化 AirDrop 服务..."); err != nil {
		return rm.Status(ctx), err
	}

	var opErr error
	defer func() {
		if opErr != nil {
			rm.endOp("", opErr)
		} else {
			rm.endOp("AirDrop 驱动与服务初始化完成", nil)
		}
	}()

	if rm.detectConflict(ctx) {
		opErr = ErrRuntimeConflict
		return rm.Status(ctx), opErr
	}

	targetDir, err := rm.resolveBundledDir()
	if err != nil {
		opErr = fmt.Errorf("%w: %v", ErrInvalidInstallDir, err)
		return rm.Status(ctx), opErr
	}
	if _, valErr := validateInplaceInstallDirWithRemovable(targetDir, rm.isRemovable); valErr != nil {
		opErr = valErr
		return rm.Status(ctx), opErr
	}

	svc := rm.queryService(ctx)
	if svc.State == "unsupported" {
		opErr = errors.New("AirDrop 网卡侧车服务仅支持 Windows 平台")
		return rm.Status(ctx), opErr
	}
	if isExternalStandaloneService(svc, targetDir, rm.resolveConfiguredDir()) && !forceTakeover {
		opErr = ErrExternalServiceExists
		return rm.Status(ctx), opErr
	}

	stageDir := rm.resolveStageDir()
	stageRP, stageOK := inspectRuntimeDir(stageDir, "staged")
	bundledRP, bundledOK := inspectRuntimeDir(targetDir, "bundled")

	hasStage := stageOK && stageRP.ServiceExe != ""
	if !hasStage && (!bundledOK || bundledRP.ServiceExe == "") {
		opErr = errors.New("未找到可初始化的 AirDrop 运行时文件")
		return rm.Status(ctx), opErr
	}

	scriptPath := ""
	if hasStage && stageRP.InstallScript != "" {
		scriptPath = stageRP.InstallScript
	} else if bundledOK && bundledRP.InstallScript != "" {
		scriptPath = bundledRP.InstallScript
	}
	if scriptPath == "" {
		opErr = errors.New("运行时目录缺少 install-airdrop.ps1 安装脚本")
		return rm.Status(ctx), opErr
	}

	args := []string{"-TargetDir", targetDir}
	if hasStage {
		args = append(args, "-StageDir", stageDir)
	}
	if forceTakeover {
		args = append(args, "-ForceTakeover")
	}

	rm.setProgress("provisioning", 40, 0, 0, "正在执行管理员权限安装脚本...", "")
	if opErr = rm.runElevated(ctx, scriptPath, args, rm.errorFilePath("airdrop-install-error.txt")); opErr != nil {
		return rm.Status(ctx), opErr
	}

	if hasStage {
		_ = os.RemoveAll(stageDir)
	}
	if rm.Module != nil {
		rm.Module.ReloadRuntime(ctx)
	}
	return rm.Status(ctx), nil
}

// Repair runs elevated install-airdrop.ps1 -RepairOnly to fix service path mismatch, certs, or firewall rules.
func (rm *RuntimeManager) Repair(ctx context.Context) (RuntimeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := rm.tryBeginOp("repairing", "正在请求管理员权限修复 AirDrop 服务..."); err != nil {
		return rm.Status(ctx), err
	}

	var opErr error
	defer func() {
		if opErr != nil {
			rm.endOp("", opErr)
		} else {
			rm.endOp("AirDrop 服务与驱动已修复", nil)
		}
	}()

	if rm.detectConflict(ctx) {
		opErr = ErrRuntimeConflict
		return rm.Status(ctx), opErr
	}

	targetDir, rp, err := rm.resolveRepairTarget()
	if err != nil {
		opErr = err
		return rm.Status(ctx), opErr
	}
	if _, valErr := validateInplaceInstallDirWithRemovable(targetDir, rm.isRemovable); valErr != nil {
		opErr = valErr
		return rm.Status(ctx), opErr
	}

	svc := rm.queryService(ctx)
	if svc.State == "unsupported" {
		opErr = errors.New("AirDrop 网卡侧车服务仅支持 Windows 平台")
		return rm.Status(ctx), opErr
	}
	if isExternalStandaloneService(svc, targetDir, rm.resolveConfiguredDir()) {
		opErr = ErrExternalServiceExists
		return rm.Status(ctx), opErr
	}

	if rp.InstallScript == "" {
		opErr = errors.New("运行时目录缺少 install-airdrop.ps1 修复脚本")
		return rm.Status(ctx), opErr
	}

	args := []string{"-TargetDir", targetDir, "-RepairOnly"}
	rm.setProgress("repairing", 45, 0, 0, "正在修复服务路径、驱动与防火墙规则...", "")
	if opErr = rm.runElevated(ctx, rp.InstallScript, args, rm.errorFilePath("airdrop-install-error.txt")); opErr != nil {
		return rm.Status(ctx), opErr
	}

	if rm.Module != nil {
		rm.Module.ReloadRuntime(ctx)
	}
	return rm.Status(ctx), nil
}

// StartService starts an installed stopped NekoDropService (falling back to UAC elevation) and reconnects the pipe.
func (rm *RuntimeManager) StartService(ctx context.Context) (RuntimeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := rm.tryBeginOp("starting", "正在启动 NekoDropService 系统服务..."); err != nil {
		return rm.Status(ctx), err
	}

	var opErr error
	defer func() {
		if opErr != nil {
			rm.endOp("", opErr)
		} else {
			rm.endOp("NekoDropService 系统服务已启动", nil)
		}
	}()

	if rm.detectConflict(ctx) {
		opErr = ErrRuntimeConflict
		return rm.Status(ctx), opErr
	}

	svc := rm.queryService(ctx)
	if svc.State == "unsupported" {
		opErr = errors.New("AirDrop 网卡侧车服务仅支持 Windows 平台")
		return rm.Status(ctx), opErr
	}
	if svc.State == "not_installed" {
		opErr = errors.New("未检测到已注册的 NekoDropService 系统服务，请先完成初始化安装")
		return rm.Status(ctx), opErr
	}

	if svc.State != "running" {
		rm.setProgress("starting", 45, 0, 0, "正在请求管理员权限启动 NekoDropService 服务...", "")
		if opErr = rm.startService(ctx); opErr != nil {
			return rm.Status(ctx), opErr
		}
	}

	if rm.Module != nil {
		rm.Module.ReloadRuntime(ctx)
	}
	return rm.Status(ctx), nil
}

func (rm *RuntimeManager) resolveRepairTarget() (string, RuntimePaths, error) {
	if configuredDir := rm.resolveConfiguredDir(); configuredDir != "" {
		if rp, ok := inspectRuntimeDir(configuredDir, "configured"); ok && rp.ServiceExe != "" {
			return configuredDir, rp, nil
		}
	}
	bundledDir, err := rm.resolveBundledDir()
	if err != nil {
		return "", RuntimePaths{}, fmt.Errorf("%w: %v", ErrInvalidInstallDir, err)
	}
	rp, ok := inspectRuntimeDir(bundledDir, "bundled")
	if !ok || rp.ServiceExe == "" {
		return "", RuntimePaths{}, errors.New("未找到可修复的 AirDrop 运行时文件")
	}
	return bundledDir, rp, nil
}

// Uninstall disables the AirDrop plugin, restores Windows OEM Wi-Fi drivers, and runs elevated uninstall-airdrop.ps1.
func (rm *RuntimeManager) Uninstall(ctx context.Context, deleteFiles, force bool) (RuntimeStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := rm.tryBeginOp("uninstalling", "正在准备卸载 AirDrop 服务..."); err != nil {
		return rm.Status(ctx), err
	}

	var opErr error
	defer func() {
		if opErr != nil {
			rm.endOp("", opErr)
		} else {
			rm.endOp("AirDrop 运行时服务已卸载", nil)
		}
	}()

	if rm.detectConflict(ctx) {
		opErr = ErrRuntimeConflict
		return rm.Status(ctx), opErr
	}

	bundledDir, bundledErr := rm.resolveBundledDir()
	configuredDir := rm.resolveConfiguredDir()

	svc := rm.queryService(ctx)
	if svc.State == "unsupported" {
		opErr = errors.New("AirDrop 网卡侧车服务仅支持 Windows 平台")
		return rm.Status(ctx), opErr
	}
	if isExternalStandaloneService(svc, bundledDir, configuredDir) && !force {
		opErr = ErrExternalServiceProtected
		return rm.Status(ctx), opErr
	}

	targetDir, scriptPath, err := rm.resolveUninstallTarget(bundledDir, bundledErr, configuredDir, svc)
	if err != nil {
		opErr = err
		return rm.Status(ctx), opErr
	}

	rm.setProgress("uninstalling", 25, 0, 0, "正在还原 Windows 原厂网卡驱动...", "")
	if rm.DisablePluginFn != nil {
		if err := rm.DisablePluginFn(ctx); err != nil {
			opErr = err
			return rm.Status(ctx), opErr
		}
	} else if rm.Module != nil {
		_ = rm.Module.SetEnabled(ctx, false)
	}

	args := []string{"-TargetDir", targetDir}
	if deleteFiles {
		args = append(args, "-DeleteFiles")
	}
	if force {
		args = append(args, "-Force")
	}

	rm.setProgress("uninstalling", 55, 0, 0, "正在请求管理员权限卸载服务与驱动...", "")
	if opErr = rm.runElevated(ctx, scriptPath, args, rm.errorFilePath("airdrop-uninstall-error.txt")); opErr != nil {
		return rm.Status(ctx), opErr
	}

	if deleteFiles {
		_ = os.RemoveAll(rm.resolveStageDir())
	}
	if rm.Module != nil {
		rm.Module.ReloadRuntime(ctx)
	}
	return rm.Status(ctx), nil
}

func (rm *RuntimeManager) resolveUninstallTarget(bundledDir string, bundledErr error, configuredDir string, svc ServiceDetails) (string, string, error) {
	if configuredDir != "" {
		if rp, ok := inspectRuntimeDir(configuredDir, "configured"); ok && rp.UninstallScript != "" {
			return configuredDir, rp.UninstallScript, nil
		}
	}
	if bundledErr == nil && bundledDir != "" {
		if rp, ok := inspectRuntimeDir(bundledDir, "bundled"); ok && rp.UninstallScript != "" {
			return bundledDir, rp.UninstallScript, nil
		}
	}
	if svcBin := strings.TrimSpace(svc.BinaryPath); svcBin != "" {
		svcDir := filepath.Dir(svcBin)
		if rp, ok := inspectRuntimeDir(svcDir, "service"); ok && rp.UninstallScript != "" {
			return svcDir, rp.UninstallScript, nil
		}
	}
	return "", "", errors.New("未找到 uninstall-airdrop.ps1 卸载脚本")
}

func verifyFileSHA256(path, expectedHex string) error {
	expected := strings.ToLower(strings.TrimSpace(expectedHex))
	if len(expected) != 64 {
		return errors.New("SHA-256 校验值格式无效")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if actual != expected {
		return fmt.Errorf("安装包 SHA-256 校验失败: expected %s, got %s", expected, actual)
	}
	return nil
}

func probeDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".localbridge-write-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func copyDirectoryContents(srcDir, dstDir string) error {
	return filepath.WalkDir(srcDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("运行时安装包不允许包含符号链接")
		}
		targetPath := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(targetPath, 0o755)
		}
		return copyRegularFile(path, targetPath)
	})
}

func copyRegularFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func isAppVersionCompatible(appVersion, minAppVersion string) bool {
	app := strings.TrimSpace(appVersion)
	min := strings.TrimSpace(minAppVersion)
	if app == "" || min == "" || strings.EqualFold(app, "dev") {
		return true
	}
	return compareSemver(app, min) >= 0
}

func compareSemver(a, b string) int {
	pa := parseSemverParts(a)
	pb := parseSemverParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSemverParts(raw string) [3]int {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if dash := strings.IndexAny(s, "-+"); dash >= 0 {
		s = s[:dash]
	}
	var out [3]int
	parts := strings.Split(s, ".")
	for i := 0; i < len(parts) && i < 3; i++ {
		if n, err := strconv.Atoi(parts[i]); err == nil && n >= 0 {
			out[i] = n
		}
	}
	return out
}
