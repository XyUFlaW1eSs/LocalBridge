package main

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/brand"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/modules/settings"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/paths"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/privservice"
)

const setupMetaFileName = "setup-meta.json"

type SetupMeta struct {
	AppName    string `json:"app_name"`
	BrandID    string `json:"brand_id"`
	Version    string `json:"version"`
	Variant    string `json:"variant"`
	MainExe    string `json:"main_exe"`
	ServiceExe string `json:"service_exe"`
	StubBytes  int64  `json:"stub_bytes"`
}

type InstallRequest struct {
	InstallDir          string `json:"install_dir"`
	ReceiveDir          string `json:"receive_dir"`
	AutoSaveReceiveDir  bool   `json:"auto_save_receive_dir"`
	RegisterService     bool   `json:"register_service"`
	ServiceStartupMode  string `json:"service_startup_mode"`
	AutoStart           bool   `json:"auto_start"`
	ExplorerContextMenu bool   `json:"explorer_context_menu"`
	DesktopShortcut     bool   `json:"desktop_shortcut"`
	StartMenuShortcut   bool   `json:"start_menu_shortcut"`
}

type InstallResult struct {
	OK           bool     `json:"ok"`
	InstallDir   string   `json:"install_dir"`
	MainExePath  string   `json:"main_exe_path"`
	ReceiveDir   string   `json:"receive_dir"`
	UserDataDir  string   `json:"user_data_dir"`
	Warnings     []string `json:"warnings,omitempty"`
	Error        string   `json:"error,omitempty"`
	FilesWritten int      `json:"files_written"`
}

type UninstallRequest struct {
	InstallDir string `json:"install_dir"`
	RemoveData bool   `json:"remove_data"`
}

type progressReporter func(percent int, message string)

// openPayloadArchive opens the embedded ZIP payload appended to selfExePath
// (or an explicit payloadZipPath during testing).
func openPayloadArchive(sourcePath string) (*zip.Reader, *os.File, SetupMeta, error) {
	f, err := os.Open(sourcePath)
	if err != nil {
		return nil, nil, SetupMeta{}, fmt.Errorf("open installer payload: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, SetupMeta{}, err
	}
	zr, err := zip.NewReader(f, info.Size())
	if err != nil {
		_ = f.Close()
		return nil, nil, SetupMeta{}, fmt.Errorf("installer payload archive not found or invalid: %w", err)
	}
	meta := SetupMeta{
		AppName:    brand.Default().AppName,
		BrandID:    brand.Default().ID,
		Version:    "dev",
		Variant:    "standard",
		MainExe:    "prismdock.exe",
		ServiceExe: "prismdock-service.exe",
	}
	for _, zf := range zr.File {
		if strings.EqualFold(filepath.ToSlash(zf.Name), setupMetaFileName) {
			rc, err := zf.Open()
			if err == nil {
				raw, _ := io.ReadAll(io.LimitReader(rc, 64*1024))
				_ = rc.Close()
				_ = json.Unmarshal(raw, &meta)
			}
			break
		}
	}
	return zr, f, meta, nil
}

func validateTargetDir(dir, label string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "", fmt.Errorf("%s不能为空", label)
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", fmt.Errorf("%s包含非法字符", label)
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		return "", fmt.Errorf("%s不能使用 UNC 网络路径", label)
	}
	cleaned := filepath.Clean(trimmed)
	if !filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("%s必须是绝对路径", label)
	}
	// Refuse filesystem root (e.g. C:\)
	if filepath.Dir(cleaned) == cleaned {
		return "", fmt.Errorf("%s不能直接设为磁盘根目录", label)
	}
	return cleaned, nil
}

func extractPayloadSafely(zr *zip.Reader, destDir string, report progressReporter) (int, error) {
	destAbs, err := filepath.Abs(filepath.Clean(destDir))
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(destAbs, 0o755); err != nil {
		return 0, fmt.Errorf("create install directory: %w", err)
	}
	prefix := destAbs + string(filepath.Separator)

	total := len(zr.File)
	written := 0
	for i, zf := range zr.File {
		name := filepath.ToSlash(strings.TrimSpace(zf.Name))
		if name == "" || strings.EqualFold(name, setupMetaFileName) {
			continue
		}
		if strings.ContainsRune(name, 0) || strings.HasPrefix(name, "/") || strings.Contains(name, ":") {
			return written, fmt.Errorf("unsafe archive entry path: %q", zf.Name)
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			return written, fmt.Errorf("symlink entry rejected in installer archive: %q", zf.Name)
		}
		target := filepath.Join(destAbs, filepath.FromSlash(name))
		targetAbs, err := filepath.Abs(filepath.Clean(target))
		if err != nil || (targetAbs != destAbs && !strings.HasPrefix(strings.ToLower(targetAbs), strings.ToLower(prefix))) {
			return written, fmt.Errorf("archive entry escapes target directory: %q", zf.Name)
		}
		if zf.FileInfo().IsDir() || strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(targetAbs, 0o755); err != nil {
				return written, err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(targetAbs), 0o755); err != nil {
			return written, err
		}
		rc, err := zf.Open()
		if err != nil {
			return written, err
		}
		tmp := targetAbs + ".setup.tmp"
		out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
		if err != nil {
			_ = rc.Close()
			return written, err
		}
		_, copyErr := io.Copy(out, rc)
		closeOutErr := out.Close()
		closeInErr := rc.Close()
		if copyErr != nil || closeOutErr != nil || closeInErr != nil {
			_ = os.Remove(tmp)
			return written, errors.Join(copyErr, closeOutErr, closeInErr)
		}
		if err := os.Rename(tmp, targetAbs); err != nil {
			_ = os.Remove(tmp)
			return written, fmt.Errorf("replace %s (please close running app first): %w", filepath.Base(targetAbs), err)
		}
		written++
		if report != nil && total > 0 {
			pct := 15 + (i+1)*55/total
			report(pct, fmt.Sprintf("正在释放文件 (%d/%d): %s", i+1, total, filepath.Base(targetAbs)))
		}
	}
	return written, nil
}

// writeUninstallerStub copies the pure-Go setup stub prefix (without the ZIP payload)
// into <installDir>\uninstall.exe so Windows Add/Remove Programs can invoke it directly.
func writeUninstallerStub(selfExePath string, stubBytes int64, installDir string) (string, error) {
	if stubBytes <= 0 {
		return "", nil
	}
	in, err := os.Open(selfExePath)
	if err != nil {
		return "", err
	}
	defer in.Close()

	dst := filepath.Join(installDir, "uninstall.exe")
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return "", err
	}
	if _, err := io.CopyN(out, in, stubBytes); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return dst, nil
}

func applyUserSettings(layout paths.Layout, req InstallRequest) error {
	if err := os.MkdirAll(layout.DataDir, 0o700); err != nil {
		return err
	}
	if req.ReceiveDir != "" {
		if err := os.MkdirAll(req.ReceiveDir, 0o700); err != nil {
			return err
		}
	}
	store, err := settings.NewStore(filepath.Join(layout.DataDir, "settings.json"))
	if err != nil {
		return err
	}
	cur := store.Get()
	cur.ReceiveDir = req.ReceiveDir
	cur.AutoSaveReceiveDir = req.AutoSaveReceiveDir
	cur.AutoStart = req.AutoStart
	cur.ExplorerContextMenu = req.ExplorerContextMenu
	_, err = store.Set(cur)
	return err
}

func executeInstall(payloadPath string, selfExePath string, req InstallRequest, report progressReporter) InstallResult {
	if report == nil {
		report = func(int, string) {}
	}
	installDir, err := validateTargetDir(req.InstallDir, "安装目录")
	if err != nil {
		return InstallResult{OK: false, Error: err.Error()}
	}
	receiveDir := strings.TrimSpace(req.ReceiveDir)
	if receiveDir != "" {
		receiveDir, err = validateTargetDir(receiveDir, "文件默认保存目录")
		if err != nil {
			return InstallResult{OK: false, Error: err.Error()}
		}
	}
	req.InstallDir = installDir
	req.ReceiveDir = receiveDir

	svcMode, err := privservice.NormalizeStartupMode(req.ServiceStartupMode)
	if err != nil {
		svcMode = privservice.StartupModeAuto
	}
	req.ServiceStartupMode = svcMode

	report(5, "正在校验安装包内容...")
	zr, f, meta, err := openPayloadArchive(payloadPath)
	if err != nil {
		return InstallResult{OK: false, Error: err.Error()}
	}
	defer f.Close()

	report(10, "正在检查已运行进程...")
	stopRunningProcesses(meta.MainExe, "localbridge.exe")

	written, err := extractPayloadSafely(zr, installDir, report)
	if err != nil {
		return InstallResult{OK: false, Error: err.Error()}
	}

	// Load brand from extracted brand.json so every shortcut/registry key follows decoupled branding.
	activeBrand, bErr := brand.Load(filepath.Join(installDir, "brand.json"))
	if bErr != nil {
		activeBrand = brand.Default()
	}
	activeBrand = brand.SetCurrent(activeBrand)
	layout := paths.Resolve(installDir, activeBrand.DataDirName)
	if req.ReceiveDir == "" {
		req.ReceiveDir = layout.DefaultReceiveDir
	}

	var warnings []string

	report(75, "正在写入用户配置目录...")
	if err := applyUserSettings(layout, req); err != nil {
		warnings = append(warnings, "写入用户设置失败: "+err.Error())
	}

	mainExePath := resolveMainExecutable(installDir, meta.MainExe)

	report(80, "正在配置系统集成与快捷方式...")
	if err := syncDesktopIntegrations(activeBrand, meta, mainExePath, selfExePath, installDir, req); err != nil {
		warnings = append(warnings, err.Error())
	}

	if req.RegisterService {
		svcExe := filepath.Join(installDir, meta.ServiceExe)
		if info, err := os.Stat(svcExe); err == nil && !info.IsDir() {
			report(88, "正在注册系统权限服务（免 UAC）...")
			if err := registerPrivilegeService(svcExe, installDir, req.ServiceStartupMode); err != nil {
				warnings = append(warnings, "注册权限服务未完成（后续可在设置中一键注册）: "+err.Error())
			}
		}
	}

	report(100, "安装完成！")
	return InstallResult{
		OK:           true,
		InstallDir:   installDir,
		MainExePath:  mainExePath,
		ReceiveDir:   req.ReceiveDir,
		UserDataDir:  layout.RootDir,
		Warnings:     warnings,
		FilesWritten: written,
	}
}

func resolveMainExecutable(installDir, preferred string) string {
	for _, name := range []string{preferred, "prismdock.exe", "localbridge.exe"} {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		p := filepath.Join(installDir, name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return filepath.Join(installDir, "prismdock.exe")
}
