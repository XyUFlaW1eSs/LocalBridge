package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	airdropModule "github.com/XyUFlaW1eSs/LocalBridge/internal/modules/airdrop"
	pluginsModule "github.com/XyUFlaW1eSs/LocalBridge/internal/modules/plugins"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/privservice"
)

type airdropRuntimeAdapterConfig struct {
	Executable     string
	DataDir        string
	AppVersion     string
	AirDrop        *airdropModule.Module
	Plugins        *pluginsModule.Module
	PrivController privservice.Controller
	HTTPClient     *http.Client
	Manager        *airdropModule.RuntimeManager
}

// airdropRuntimeAdapter bridges airdropModule.RuntimeManager to pluginsModule.RuntimeManager.
type airdropRuntimeAdapter struct {
	rm      *airdropModule.RuntimeManager
	plugins *pluginsModule.Module
	priv    privservice.Controller
}

func newAirDropRuntimeAdapter(cfg airdropRuntimeAdapterConfig) *airdropRuntimeAdapter {
	rm := cfg.Manager
	if rm == nil {
		rm = airdropModule.NewRuntimeManager(cfg.Executable, cfg.DataDir, cfg.AirDrop)
	}
	appVer := strings.TrimSpace(cfg.AppVersion)
	if strings.EqualFold(appVer, "dev") {
		// Treat dev builds as compatible with manifest min_app_version, matching plugins.IsVersionCompatible.
		appVer = ""
	}
	if rm.AppVersion == "" {
		rm.AppVersion = appVer
	}
	if rm.MarketSettingsFn == nil && cfg.Plugins != nil {
		rm.MarketSettingsFn = func() (string, string) {
			ms := cfg.Plugins.Store().GetMarketSettings()
			return ms.ManifestURL, ms.MirrorBase
		}
	}
	if rm.FetchManifestFn == nil {
		rm.FetchManifestFn = func(ctx context.Context, manifestURL, mirrorBase string) (airdropModule.ManifestEntry, error) {
			manifest, err := pluginsModule.FetchRuntimeManifest(ctx, cfg.HTTPClient, manifestURL, mirrorBase)
			if err != nil {
				return airdropModule.ManifestEntry{}, err
			}
			entry, ok := manifest.Plugins["airdrop"]
			if !ok {
				return airdropModule.ManifestEntry{}, fmt.Errorf("%w: airdrop", pluginsModule.ErrPluginNotInManifest)
			}
			return airdropModule.ManifestEntry{
				ID:             entry.ID,
				Version:        entry.Version,
				MinAppVersion:  entry.MinAppVersion,
				AssetName:      entry.AssetName,
				DownloadURL:    entry.DownloadURL,
				SizeBytes:      entry.SizeBytes,
				SHA256:         entry.SHA256,
				AppleIDVariant: entry.AppleIDVariant,
			}, nil
		}
	}
	if rm.BuildMirroredURLFn == nil {
		rm.BuildMirroredURLFn = pluginsModule.BuildMirroredURL
	}
	if rm.DownloadFileFn == nil {
		rm.DownloadFileFn = func(ctx context.Context, downloadURL, destPath, expectedSHA256 string, onProgress func(done, total int64)) error {
			_, _, err := pluginsModule.DownloadAndVerifyFile(ctx, cfg.HTTPClient, downloadURL, expectedSHA256, destPath, 0, onProgress)
			return err
		}
	}
	if rm.ExtractZipFn == nil {
		rm.ExtractZipFn = func(_ context.Context, zipPath, destDir string) error {
			return pluginsModule.ExtractZipSafely(zipPath, destDir, pluginsModule.ZipExtractOptions{})
		}
	}
	if rm.DisablePluginFn == nil && cfg.Plugins != nil {
		rm.DisablePluginFn = func(ctx context.Context) error {
			_, err := cfg.Plugins.Store().SetEnabled(ctx, "airdrop", false)
			return err
		}
	}
	if rm.RunElevatedFn == nil && cfg.PrivController != nil {
		priv := cfg.PrivController
		rm.RunElevatedFn = func(ctx context.Context, scriptPath string, args []string, errorFile string) error {
			if priv.IsInstalled() {
				if ensureErr := priv.EnsureRunning(ctx); ensureErr == nil {
					err := priv.RunScript(ctx, "airdrop", scriptPath, args)
					if err == nil {
						return nil
					}
					errMsg := err.Error()
					// Fall back to hardened UAC only if the script was never executed
					// (e.g. older service binary or service allowed_roots mismatch).
					if !strings.Contains(errMsg, "unknown action") &&
						!strings.Contains(errMsg, "outside trusted plugin roots") {
						return err
					}
				}
			}
			return airdropModule.RunElevatedPowerShellScript(ctx, scriptPath, args, errorFile)
		}
	}
	return &airdropRuntimeAdapter{
		rm:      rm,
		plugins: cfg.Plugins,
		priv:    cfg.PrivController,
	}
}

func (a *airdropRuntimeAdapter) PluginID() string {
	return "airdrop"
}

func (a *airdropRuntimeAdapter) Status(ctx context.Context) (pluginsModule.RuntimeStatus, error) {
	return a.convertStatus(a.rm.Status(ctx)), nil
}

func (a *airdropRuntimeAdapter) StartDownload(ctx context.Context, req pluginsModule.RuntimeDownloadRequest) (pluginsModule.RuntimeStatus, error) {
	if strings.TrimSpace(req.ExpectedSHA256) != "" {
		normalized, err := pluginsModule.ValidateSHA256Hex(req.ExpectedSHA256)
		if err != nil {
			return pluginsModule.RuntimeStatus{}, err
		}
		req.ExpectedSHA256 = normalized
	}
	if strings.TrimSpace(req.DownloadURL) != "" {
		if _, err := pluginsModule.BuildMirroredURL(req.DownloadURL, req.MirrorBase); err != nil {
			return pluginsModule.RuntimeStatus{}, err
		}
	} else if strings.TrimSpace(req.ManifestURL) != "" {
		if _, err := pluginsModule.BuildMirroredURL(req.ManifestURL, req.MirrorBase); err != nil {
			return pluginsModule.RuntimeStatus{}, err
		}
	} else if strings.TrimSpace(req.MirrorBase) != "" && a.plugins != nil {
		market := a.plugins.Store().GetMarketSettings()
		if strings.TrimSpace(market.ManifestURL) != "" {
			if _, err := pluginsModule.BuildMirroredURL(market.ManifestURL, req.MirrorBase); err != nil {
				return pluginsModule.RuntimeStatus{}, err
			}
		}
	}
	st, err := a.rm.StartDownload(ctx, req.ManifestURL, req.MirrorBase, req.DownloadURL, req.ExpectedSHA256)
	return a.convertStatus(st), mapAirDropRuntimeError(err)
}

func (a *airdropRuntimeAdapter) ImportZip(ctx context.Context, zipPath string, expectedSHA256 string) (pluginsModule.RuntimeStatus, error) {
	if strings.TrimSpace(expectedSHA256) != "" {
		normalized, err := pluginsModule.ValidateSHA256Hex(expectedSHA256)
		if err != nil {
			return pluginsModule.RuntimeStatus{}, err
		}
		expectedSHA256 = normalized
	}
	st, err := a.rm.ImportZip(ctx, zipPath, expectedSHA256)
	return a.convertStatus(st), mapAirDropRuntimeError(err)
}

func (a *airdropRuntimeAdapter) Provision(ctx context.Context, opts pluginsModule.RuntimeProvisionOptions) (pluginsModule.RuntimeStatus, error) {
	st, err := a.rm.Provision(ctx, opts.ForceTakeover)
	return a.convertStatus(st), mapAirDropRuntimeError(err)
}

func (a *airdropRuntimeAdapter) Repair(ctx context.Context) (pluginsModule.RuntimeStatus, error) {
	st, err := a.rm.Repair(ctx)
	return a.convertStatus(st), mapAirDropRuntimeError(err)
}

func (a *airdropRuntimeAdapter) StartService(ctx context.Context) (pluginsModule.RuntimeStatus, error) {
	if a.priv != nil && a.priv.IsInstalled() {
		if err := a.priv.ControlService(ctx, "NekoDropService", "start"); err == nil {
			return a.Status(ctx)
		}
	}
	st, err := a.rm.StartService(ctx)
	return a.convertStatus(st), mapAirDropRuntimeError(err)
}

func (a *airdropRuntimeAdapter) Uninstall(ctx context.Context, opts pluginsModule.RuntimeUninstallOptions) (pluginsModule.RuntimeStatus, error) {
	st, err := a.rm.Uninstall(ctx, opts.DeleteFiles, opts.Force)
	return a.convertStatus(st), mapAirDropRuntimeError(err)
}

func (a *airdropRuntimeAdapter) convertStatus(st airdropModule.RuntimeStatus) pluginsModule.RuntimeStatus {
	pluginID := strings.TrimSpace(st.PluginID)
	if pluginID == "" {
		pluginID = "airdrop"
	}
	runtimeKind := pluginsModule.RuntimeKind(strings.TrimSpace(st.RuntimeKind))
	if runtimeKind == "" {
		runtimeKind = pluginsModule.RuntimeKindSidecarService
	}
	warnings := make([]string, len(st.Warnings))
	copy(warnings, st.Warnings)

	updatedAt := ""
	if !st.Progress.UpdatedAt.IsZero() {
		updatedAt = st.Progress.UpdatedAt.UTC().Format(time.RFC3339)
	}
	action := strings.TrimSpace(st.Progress.Action)
	if action == "" {
		action = "idle"
	}

	var spec *pluginsModule.RuntimePackageSpec
	if a.plugins != nil {
		if rec, ok := a.plugins.Store().Get(pluginID); ok && rec.RuntimeSpec != nil {
			specCopy := *rec.RuntimeSpec
			spec = &specCopy
		}
	}

	return pluginsModule.RuntimeStatus{
		PluginID:             pluginID,
		RuntimeKind:          runtimeKind,
		State:                pluginsModule.RuntimeState(st.State),
		Source:               st.Source,
		InstalledVersion:     st.InstalledVersion,
		Variant:              st.Variant,
		ManagedByLocalBridge: st.ManagedByLocalBridge,
		ServiceInstalled:     st.ServiceInstalled,
		ServiceRunning:       st.ServiceRunning,
		ServicePathMismatch:  st.ServicePathMismatch,
		ConflictDetected:     st.ConflictDetected,
		ConflictDetail:       st.ConflictDetail,
		CanProvision:         st.CanProvision,
		CanRepair:            st.CanRepair,
		CanUninstall:         st.CanUninstall,
		CanSwitchToBundled:   st.CanSwitchToBundled,
		PendingUpgrade:       st.PendingUpgrade,
		Warnings:             warnings,
		Notice:               st.Notice,
		Spec:                 spec,
		Progress: pluginsModule.RuntimeActionProgress{
			Action:     action,
			Percent:    st.Progress.Percent,
			BytesDone:  st.Progress.BytesDone,
			BytesTotal: st.Progress.BytesTotal,
			Message:    st.Progress.Message,
			Error:      st.Progress.Error,
			UpdatedAt:  updatedAt,
		},
	}
}

func mapAirDropRuntimeError(err error) error {
	if err == nil {
		return nil
	}
	msg := pluginsModule.SanitizeDiagnosticText(err.Error())
	switch {
	case errors.Is(err, airdropModule.ErrExternalServiceExists):
		return fmt.Errorf("%w: %s", pluginsModule.ErrTakeoverRequired, msg)
	case errors.Is(err, airdropModule.ErrExternalServiceProtected):
		return fmt.Errorf("%w: %s", pluginsModule.ErrProtectedExternalService, msg)
	case errors.Is(err, airdropModule.ErrRuntimeConflict):
		return fmt.Errorf("%w: %s", pluginsModule.ErrRuntimeConflict, msg)
	case errors.Is(err, airdropModule.ErrOperationBusy):
		return fmt.Errorf("%w: %s", pluginsModule.ErrRuntimeBusy, msg)
	case errors.Is(err, airdropModule.ErrInvalidInstallDir):
		return fmt.Errorf("%w: %s", pluginsModule.ErrInvalidMarketSettings, msg)
	case strings.Contains(msg, "SHA-256 校验失败"):
		return fmt.Errorf("%w: %s", pluginsModule.ErrSHA256Mismatch, msg)
	case strings.Contains(msg, "SHA-256 校验值格式无效"):
		return fmt.Errorf("%w: %s", pluginsModule.ErrInvalidSHA256, msg)
	case strings.Contains(msg, "缺少核心文件"):
		return fmt.Errorf("%w: %s", pluginsModule.ErrInvalidZip, msg)
	case strings.Contains(msg, "要求 PrismDock >=") || strings.Contains(msg, "要求 LocalBridge >="):
		return fmt.Errorf("%w: %s", pluginsModule.ErrRuntimeIncompatible, msg)
	case strings.Contains(msg, "未找到可初始化的") || strings.Contains(msg, "未找到可修复的") || strings.Contains(msg, "未检测到已注册的"):
		return fmt.Errorf("%w: %s", pluginsModule.ErrRuntimeNotInstalled, msg)
	case strings.Contains(msg, "未配置 manifest_url"):
		return fmt.Errorf("%w: %s", pluginsModule.ErrInvalidMarketSettings, msg)
	default:
		return err
	}
}
