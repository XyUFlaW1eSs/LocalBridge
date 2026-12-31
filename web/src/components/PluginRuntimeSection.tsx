import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import {
  ApiError,
  downloadPluginRuntime,
  fetchPluginRuntime,
  importPluginRuntime,
  provisionPluginRuntime,
  repairPluginRuntime,
  startPluginRuntimeService,
  uninstallPluginRuntime,
} from '../api/client';
import { t, type TranslationKey } from '../i18n/translations';
import type {
  ConfirmDialogOptions,
  Locale,
  PluginItem,
  PluginRuntimeProgress,
  PluginRuntimeStatus,
} from '../types';
import { formatBytes } from '../utils/format';
import { Icon } from './Icons';

interface PluginRuntimeSectionProps {
  plugin: PluginItem;
  locale: Locale;
  defaultMirrorBase?: string;
  highlighted?: boolean;
  notify: (message: string, tone?: 'info' | 'success' | 'error') => void;
  openConfirm: (options: ConfirmDialogOptions) => void;
  onRuntimeChanged?: (runtime: PluginRuntimeStatus) => void;
}

const IDLE_PROGRESS: PluginRuntimeProgress = {
  action: 'idle',
  percent: 0,
  bytes_done: 0,
  bytes_total: 0,
  message: '',
  error: '',
  updated_at: '',
};

export function normalizeRuntimeStatus(raw: PluginRuntimeStatus): PluginRuntimeStatus {
  return {
    ...raw,
    warnings: Array.isArray(raw.warnings) ? raw.warnings : [],
    progress: raw.progress ? { ...IDLE_PROGRESS, ...raw.progress } : { ...IDLE_PROGRESS },
  };
}

export function isRuntimeActionActive(runtime: PluginRuntimeStatus | null | undefined): boolean {
  const action = runtime?.progress?.action;
  return Boolean(action && action !== 'idle');
}

export function runtimeStateBadgeInfo(state: string): {
  labelKey: TranslationKey;
  toneClass: string;
} {
  switch (state) {
    case 'ready':
      return { labelKey: 'pluginRuntimeStateReady', toneClass: 'status-pill-ok' };
    case 'bundled_uninitialized':
      return { labelKey: 'pluginRuntimeStateBundledUninit', toneClass: 'status-pill-accent' };
    case 'path_mismatch':
      return { labelKey: 'pluginRuntimeStatePathMismatch', toneClass: 'status-pill-warn' };
    case 'conflict':
      return { labelKey: 'pluginRuntimeStateConflict', toneClass: 'status-pill-warn' };
    case 'incompatible':
      return { labelKey: 'pluginRuntimeStateIncompatible', toneClass: 'status-pill-danger' };
    case 'error':
      return { labelKey: 'pluginRuntimeStateError', toneClass: 'status-pill-danger' };
    default:
      return { labelKey: 'pluginRuntimeStateNotInstalled', toneClass: 'status-pill-muted' };
  }
}

export function runtimeSourceLabelKey(source: string): TranslationKey | null {
  switch (source) {
    case 'bundled':
      return 'pluginRuntimeSourceBundled';
    case 'downloaded':
      return 'pluginRuntimeSourceDownloaded';
    case 'external_nekodrop':
      return 'pluginRuntimeSourceExternal';
    case 'configured':
      return 'pluginRuntimeSourceConfigured';
    default:
      return null;
  }
}

export function runtimeVariantBadgeInfo(variant: string): {
  labelKey: TranslationKey;
  toneClass: string;
} | null {
  switch (variant) {
    case 'localbridge-patched':
      return { labelKey: 'pluginRuntimeVariantPatched', toneClass: 'status-pill-ok' };
    case 'upstream':
      return { labelKey: 'pluginRuntimeVariantUpstream', toneClass: 'status-pill-subtle' };
    default:
      return null;
  }
}

export function isSafeHttpUrl(url?: string): boolean {
  if (!url) return false;
  const trimmed = url.trim().toLowerCase();
  return trimmed.startsWith('https://') || trimmed.startsWith('http://');
}

export function PluginRuntimeSection({
  plugin,
  locale,
  defaultMirrorBase = '',
  highlighted = false,
  notify,
  openConfirm,
  onRuntimeChanged,
}: PluginRuntimeSectionProps) {
  const [runtime, setRuntime] = useState<PluginRuntimeStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [mirrorInput, setMirrorInput] = useState(defaultMirrorBase);
  const [expectedSha256, setExpectedSha256] = useState('');
  const [importPercent, setImportPercent] = useState<number | null>(null);
  const [deleteFiles, setDeleteFiles] = useState(false);

  const zipInputRef = useRef<HTMLInputElement | null>(null);
  const lastErrorRef = useRef<string>('');
  const prevActionRef = useRef<string>('idle');
  const mountedRef = useRef(true);
  const notifyRef = useRef(notify);
  notifyRef.current = notify;
  const localeRef = useRef(locale);
  localeRef.current = locale;
  const onRuntimeChangedRef = useRef(onRuntimeChanged);
  onRuntimeChangedRef.current = onRuntimeChanged;

  useEffect(() => {
    setMirrorInput(defaultMirrorBase);
  }, [defaultMirrorBase]);

  const applyRuntime = useCallback((raw: PluginRuntimeStatus) => {
    if (!mountedRef.current) return;
    const normalized = normalizeRuntimeStatus(raw);
    const currError = (normalized.progress?.error || '').trim();
    const currAction = normalized.progress?.action || 'idle';
    const prevAction = prevActionRef.current;

    if (currError) {
      if (currError !== lastErrorRef.current) {
        lastErrorRef.current = currError;
        notifyRef.current(currError, 'error');
      }
    } else {
      lastErrorRef.current = '';
    }

    prevActionRef.current = currAction;
    setRuntime(normalized);

    if (prevAction !== 'idle' && currAction === 'idle' && !currError) {
      notifyRef.current(t(localeRef.current, 'pluginRuntimeActionDone'), 'success');
      onRuntimeChangedRef.current?.(normalized);
    }
  }, []);

  const loadRuntime = useCallback(
    async (silent = false) => {
      try {
        const res = await fetchPluginRuntime(plugin.id);
        applyRuntime(res.runtime);
      } catch (err) {
        if (!silent && mountedRef.current) {
          notifyRef.current(err instanceof Error ? err.message : String(err), 'error');
        }
      } finally {
        if (mountedRef.current) {
          setLoading(false);
        }
      }
    },
    [applyRuntime, plugin.id]
  );

  useEffect(() => {
    mountedRef.current = true;
    lastErrorRef.current = '';
    prevActionRef.current = 'idle';
    setLoading(true);
    void loadRuntime(false);
    return () => {
      mountedRef.current = false;
    };
  }, [loadRuntime]);

  const progressActive = isRuntimeActionActive(runtime);

  useEffect(() => {
    if (!progressActive) return;
    const timer = window.setInterval(() => {
      void loadRuntime(true);
    }, 800);
    return () => window.clearInterval(timer);
  }, [loadRuntime, progressActive]);

  const handleDownload = async () => {
    setBusy(true);
    try {
      const mirror = mirrorInput.trim();
      const res = await downloadPluginRuntime(
        plugin.id,
        mirror ? { mirror_base: mirror } : {}
      );
      applyRuntime(res.runtime);
      notify(t(locale, 'pluginRuntimeDownloadStarted'), 'info');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      if (mountedRef.current) setBusy(false);
    }
  };

  const handleImportZip = async (file: File) => {
    setBusy(true);
    setImportPercent(0);
    try {
      const res = await importPluginRuntime(
        plugin.id,
        file,
        expectedSha256.trim() || undefined,
        (pct) => {
          if (mountedRef.current) setImportPercent(pct);
        }
      );
      const normalized = normalizeRuntimeStatus(res.runtime);
      applyRuntime(normalized);
      onRuntimeChanged?.(normalized);
      notify(t(locale, 'pluginRuntimeImportDone'), 'success');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      if (mountedRef.current) {
        setBusy(false);
        setImportPercent(null);
      }
    }
  };

  const executeProvision = async (forceTakeover = false) => {
    setBusy(true);
    try {
      const res = await provisionPluginRuntime(plugin.id, { force_takeover: forceTakeover });
      const normalized = normalizeRuntimeStatus(res.runtime);
      applyRuntime(normalized);
      onRuntimeChanged?.(normalized);
      notify(t(locale, 'pluginRuntimeActionDone'), 'success');
    } catch (err) {
      if (!forceTakeover && err instanceof ApiError && err.status === 409) {
        openConfirm({
          title: t(locale, 'pluginRuntimeForceTakeoverConfirmTitle'),
          description: t(locale, 'pluginRuntimeForceTakeoverConfirmDesc'),
          confirmLabel: t(locale, 'pluginRuntimeForceTakeoverConfirmBtn'),
          tone: 'primary',
          onConfirm: async () => {
            await executeProvision(true);
          },
        });
        return;
      }
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      if (mountedRef.current) setBusy(false);
    }
  };

  const handleSwitchToBundled = () => {
    openConfirm({
      title: t(locale, 'pluginRuntimeSwitchBundledConfirmTitle'),
      description: t(locale, 'pluginRuntimeSwitchBundledConfirmDesc'),
      confirmLabel: t(locale, 'pluginRuntimeSwitchBundledConfirmBtn'),
      tone: 'primary',
      onConfirm: async () => {
        await executeProvision(true);
      },
    });
  };

  const handleRepair = async () => {
    setBusy(true);
    try {
      const res = await repairPluginRuntime(plugin.id);
      const normalized = normalizeRuntimeStatus(res.runtime);
      applyRuntime(normalized);
      onRuntimeChanged?.(normalized);
      notify(t(locale, 'pluginRuntimeActionDone'), 'success');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      if (mountedRef.current) setBusy(false);
    }
  };

  const handleStartService = async () => {
    setBusy(true);
    try {
      const res = await startPluginRuntimeService(plugin.id);
      const normalized = normalizeRuntimeStatus(res.runtime);
      applyRuntime(normalized);
      onRuntimeChanged?.(normalized);
      notify(t(locale, 'pluginRuntimeServiceStarted'), 'success');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      if (mountedRef.current) setBusy(false);
    }
  };

  const executeUninstall = async (force = false) => {
    setBusy(true);
    try {
      const res = await uninstallPluginRuntime(plugin.id, {
        delete_files: deleteFiles,
        force,
      });
      const normalized = normalizeRuntimeStatus(res.runtime);
      applyRuntime(normalized);
      onRuntimeChanged?.(normalized);
      notify(t(locale, 'pluginRuntimeUninstallDone'), 'success');
    } catch (err) {
      if (!force && err instanceof ApiError && err.status === 409) {
        openConfirm({
          title: t(locale, 'pluginRuntimeForceUninstallConfirmTitle'),
          description: t(locale, 'pluginRuntimeForceUninstallConfirmDesc'),
          confirmLabel: t(locale, 'pluginRuntimeForceUninstallConfirmBtn'),
          tone: 'danger',
          onConfirm: async () => {
            await executeUninstall(true);
          },
        });
        return;
      }
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      if (mountedRef.current) setBusy(false);
    }
  };

  const handleUninstallClick = () => {
    openConfirm({
      title: t(locale, 'pluginRuntimeUninstallConfirmTitle'),
      description: t(
        locale,
        deleteFiles
          ? 'pluginRuntimeUninstallConfirmDeleteDesc'
          : 'pluginRuntimeUninstallConfirmKeepDesc'
      ),
      confirmLabel: t(locale, 'pluginRuntimeUninstallConfirmBtn'),
      tone: 'danger',
      onConfirm: async () => {
        await executeUninstall(false);
      },
    });
  };

  const spec = runtime?.spec || plugin.runtime_spec;
  const state = runtime?.state || 'not_installed';
  const stateInfo = runtimeStateBadgeInfo(state);
  const sourceKey = runtimeSourceLabelKey(runtime?.source || '');
  const variantInfo = runtimeVariantBadgeInfo(runtime?.variant || '');
  const warnings = Array.isArray(runtime?.warnings) ? runtime.warnings : [];
  const noticeText = (runtime?.notice || '').trim();
  const progress = runtime?.progress || IDLE_PROGRESS;
  const progressPercent =
    progress.bytes_total > 0
      ? Math.min(100, Math.round((progress.bytes_done / progress.bytes_total) * 100))
      : Math.min(100, Math.max(0, Math.round(progress.percent || 0)));

  const showInstallControls =
    state === 'not_installed' ||
    state === 'bundled_uninitialized' ||
    state === 'ready' ||
    state === 'path_mismatch' ||
    state === 'error' ||
    state === 'incompatible';
  const showProvisionButton =
    state === 'bundled_uninitialized' || Boolean(runtime?.pending_upgrade);
  const showStartServiceButton =
    runtime?.runtime_kind === 'sidecar_service' &&
    state === 'ready' &&
    Boolean(runtime?.service_installed) &&
    !runtime?.service_running;
  const releaseUrl = spec?.default_release_page_url;
  const upstreamUrl = spec?.upstream_repo_url;

  return (
    <section
      class={
        highlighted
          ? 'plugin-apple-section plugin-runtime-section is-highlighted'
          : 'plugin-apple-section plugin-runtime-section'
      }
      data-runtime-state={state}
    >
      <div class="plugin-apple-head">
        <div>
          <h3 class="plugin-apple-title">{t(locale, 'pluginRuntimeTitle')}</h3>
          <p class="plugin-apple-subtitle">{t(locale, 'pluginRuntimeSubtitle')}</p>
        </div>
        <button
          type="button"
          class="btn btn-secondary btn-xs"
          disabled={loading || busy}
          onClick={() => void loadRuntime(false)}
        >
          <Icon name="refresh" className="icon-xs" />
          <span>{t(locale, 'pluginRuntimeRefresh')}</span>
        </button>
      </div>

      {loading && !runtime ? (
        <div class="plugin-runtime-status-card">
          <span class="plugin-apple-status-meta">{t(locale, 'loadingModule')}</span>
        </div>
      ) : (
        <div class="plugin-runtime-status-card">
          <div class="status-pill-group plugin-runtime-badges">
            <span class={`status-pill ${stateInfo.toneClass}`}>
              {t(locale, stateInfo.labelKey)}
            </span>
            {sourceKey && (
              <span class="status-pill status-pill-subtle">{t(locale, sourceKey)}</span>
            )}
            {runtime?.installed_version && (
              <span class="plugin-version-badge">v{runtime.installed_version}</span>
            )}
            {variantInfo && (
              <span class={`status-pill ${variantInfo.toneClass}`}>
                {t(locale, variantInfo.labelKey)}
              </span>
            )}
            {runtime?.runtime_kind === 'sidecar_service' && state !== 'not_installed' && (
              <span
                class={
                  runtime.service_running
                    ? 'status-pill status-pill-ok'
                    : runtime.service_installed
                      ? 'status-pill status-pill-warn'
                      : 'status-pill status-pill-muted'
                }
              >
                {t(
                  locale,
                  runtime.service_running
                    ? 'pluginRuntimeServiceRunning'
                    : runtime.service_installed
                      ? 'pluginRuntimeServiceStopped'
                      : 'pluginRuntimeServiceMissing'
                )}
              </span>
            )}
          </div>

          {state === 'conflict' && (
            <div class="plugin-apple-warn">
              <Icon name="alert" className="icon-xs" />
              <div>
                <strong>{t(locale, 'pluginRuntimeConflictTitle')}</strong>
                <div>
                  {runtime?.conflict_detail || t(locale, 'pluginRuntimeConflictFallback')}
                </div>
              </div>
            </div>
          )}

          {noticeText && (
            <p class="plugin-runtime-notice">{noticeText}</p>
          )}

          {runtime?.pending_upgrade && !noticeText && (
            <p class="plugin-runtime-notice">{t(locale, 'pluginRuntimePendingUpgradeNotice')}</p>
          )}

          {warnings.length > 0 && (
            <ul class="plugin-runtime-warnings">
              {warnings.map((w, idx) => (
                <li key={idx} class="plugin-apple-warn">
                  <Icon name="alert" className="icon-xs" />
                  <span>{w}</span>
                </li>
              ))}
            </ul>
          )}

          {progressActive && (
            <div class="plugin-runtime-progress-box">
              <div class="plugin-runtime-progress-head">
                <span>{progress.message || t(locale, 'pluginRuntimeDownloading')}</span>
                <span class="plugin-runtime-progress-meta">
                  {progress.bytes_total > 0
                    ? `${formatBytes(progress.bytes_done)} / ${formatBytes(progress.bytes_total)} (${progressPercent}%)`
                    : `${progressPercent}%`}
                </span>
              </div>
              <progress class="upload-progress" max={100} value={progressPercent} />
            </div>
          )}

          {importPercent !== null && (
            <div class="plugin-runtime-progress-box">
              <div class="plugin-runtime-progress-head">
                <span>{t(locale, 'pluginRuntimeImporting', { percent: importPercent })}</span>
              </div>
              <progress class="upload-progress" max={100} value={importPercent} />
            </div>
          )}

          {showInstallControls && (
            <div class="plugin-runtime-install-pane">
              {spec?.supports_mirror !== false && (
                <input
                  type="url"
                  class="glass-input"
                  value={mirrorInput}
                  placeholder={t(locale, 'pluginRuntimeMirrorPlaceholder')}
                  onInput={(e) => setMirrorInput((e.target as HTMLInputElement).value)}
                />
              )}

              <input
                type="text"
                class="glass-input"
                value={expectedSha256}
                placeholder={t(locale, 'pluginRuntimeSha256Placeholder')}
                onInput={(e) => setExpectedSha256((e.target as HTMLInputElement).value)}
              />

              <div class="plugin-runtime-actions">
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  disabled={busy || progressActive}
                  onClick={() => void handleDownload()}
                >
                  <Icon name="download" className="icon-xs" />
                  <span>
                    {progressActive
                      ? t(locale, 'pluginRuntimeDownloading')
                      : t(locale, 'pluginRuntimeDownloadBtn')}
                  </span>
                </button>

                <input
                  ref={zipInputRef}
                  type="file"
                  accept=".zip,application/zip"
                  class="sr-only"
                  onChange={(e) => {
                    const input = e.target as HTMLInputElement;
                    const file = input.files?.[0];
                    input.value = '';
                    if (file) {
                      void handleImportZip(file);
                    }
                  }}
                />
                <button
                  type="button"
                  class="btn btn-secondary btn-sm"
                  disabled={busy || progressActive}
                  onClick={() => zipInputRef.current?.click()}
                >
                  <Icon name="upload" className="icon-xs" />
                  <span>{t(locale, 'pluginRuntimeImportBtn')}</span>
                </button>
              </div>
            </div>
          )}

          {(showProvisionButton || showStartServiceButton || state === 'path_mismatch' || state === 'conflict' || state === 'ready') && (
            <div class="plugin-runtime-actions">
              {showProvisionButton && (
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  disabled={busy || progressActive}
                  onClick={() => void executeProvision(false)}
                >
                  <Icon name="shield" className="icon-xs" />
                  <span>
                    {t(
                      locale,
                      runtime?.pending_upgrade
                        ? 'pluginRuntimeUpgradeUacBtn'
                        : 'pluginRuntimeInitUacBtn'
                    )}
                  </span>
                </button>
              )}

              {showStartServiceButton && (
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  disabled={busy || progressActive}
                  onClick={() => void handleStartService()}
                >
                  <Icon name="shield" className="icon-xs" />
                  <span>{t(locale, 'pluginRuntimeStartServiceBtn')}</span>
                </button>
              )}

              {(state === 'path_mismatch' || (state === 'ready' && (runtime?.can_repair || runtime?.managed_by_localbridge))) && (
                <button
                  type="button"
                  class={state === 'path_mismatch' ? 'btn btn-primary btn-sm' : 'btn btn-secondary btn-sm'}
                  disabled={busy || progressActive}
                  onClick={() => void handleRepair()}
                >
                  <Icon name="wrench" className="icon-xs" />
                  <span>{t(locale, 'pluginRuntimeRepairUacBtn')}</span>
                </button>
              )}

              {state === 'ready' && runtime?.can_switch_to_bundled && (
                <button
                  type="button"
                  class="btn btn-secondary btn-sm"
                  disabled={busy || progressActive}
                  onClick={handleSwitchToBundled}
                >
                  <Icon name="refresh" className="icon-xs" />
                  <span>{t(locale, 'pluginRuntimeSwitchBundledBtn')}</span>
                </button>
              )}

              {state === 'conflict' && (
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  disabled={loading || busy}
                  onClick={() => void loadRuntime(false)}
                >
                  <Icon name="refresh" className="icon-xs" />
                  <span>{t(locale, 'pluginRuntimeRefresh')}</span>
                </button>
              )}
            </div>
          )}

          {spec?.requires_elevation && (showProvisionButton || showStartServiceButton || state === 'path_mismatch') && (
            <p class="plugin-apple-guide">{t(locale, 'pluginRuntimeElevationHint')}</p>
          )}

          {(state === 'ready' || state === 'bundled_uninitialized' || state === 'path_mismatch' || state === 'error') &&
            (runtime?.managed_by_localbridge || runtime?.can_uninstall) && (
            <div class="plugin-runtime-uninstall-box">
              <label class="plugin-checkbox-row">
                <input
                  type="checkbox"
                  checked={deleteFiles}
                  disabled={busy}
                  onChange={(e) => setDeleteFiles((e.target as HTMLInputElement).checked)}
                />
                <span>{t(locale, 'pluginRuntimeUninstallDeleteFiles')}</span>
              </label>
              <p class="plugin-apple-guide">{t(locale, 'pluginRuntimeUninstallAclHint')}</p>
              <div class="plugin-runtime-actions">
                <button
                  type="button"
                  class="btn btn-danger-ghost btn-sm"
                  disabled={busy || progressActive}
                  onClick={handleUninstallClick}
                >
                  <Icon name="trash" className="icon-xs" />
                  <span>{t(locale, 'pluginRuntimeUninstallBtn')}</span>
                </button>
              </div>
            </div>
          )}

          {(isSafeHttpUrl(releaseUrl) || isSafeHttpUrl(upstreamUrl)) && (
            <div class="plugin-runtime-links">
              {isSafeHttpUrl(releaseUrl) && (
                <a
                  class="link-btn plugin-external-link"
                  href={releaseUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  <span>{t(locale, 'pluginRuntimeReleasesLink')}</span>
                  <Icon name="externalLink" className="icon-xs" />
                </a>
              )}
              {isSafeHttpUrl(upstreamUrl) && (
                <a
                  class="link-btn plugin-external-link"
                  href={upstreamUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  <span>{t(locale, 'pluginRuntimeUpstreamLink')}</span>
                  <Icon name="externalLink" className="icon-xs" />
                </a>
              )}
            </div>
          )}
        </div>
      )}
    </section>
  );
}
