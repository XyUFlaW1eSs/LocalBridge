import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import {
  ApiError,
  applyRuntimeSettings as apiApplyRuntimeSettings,
  discardRuntimeSettings as apiDiscardRuntimeSettings,
  fetchPrivilegeService,
  fetchSettings,
  installPrivilegeService,
  pickReceiveDir,
  resetRuntimeSettings as apiResetRuntimeSettings,
  saveSettings as apiSaveSettings,
  setPrivilegeServiceMode,
  startPrivilegeService,
  stopPrivilegeService,
  uninstallPrivilegeService,
} from '../api/client';
import type { ToolViewProps } from '../registry';
import {
  normalizeTrayMemoryMode,
  type PrivilegeServiceStatus,
  type ServiceStartupMode,
  type SettingsPayload,
  type SettingsView as SettingsViewData,
  type TrayMemoryMode,
} from '../types';
import type { TranslationKey } from '../i18n/translations';
import { t } from '../i18n/translations';
import { Icon } from '../components/Icons';

type BooleanSettingKey =
  | 'auto_start'
  | 'minimize_to_tray'
  | 'explorer_context_menu'
  | 'auto_accept'
  | 'auto_save_receive_dir'
  | 'notification_sound'
  | 'send_sound'
  | 'receive_sound';

interface SettingToggleSpec {
  key: BooleanSettingKey;
  labelKey: TranslationKey;
  descKey: TranslationKey;
}

const DESKTOP_TOGGLES_BEFORE_TRAY_MODE: SettingToggleSpec[] = [
  { key: 'auto_start', labelKey: 'settingAutoStart', descKey: 'settingAutoStartDesc' },
  {
    key: 'minimize_to_tray',
    labelKey: 'settingMinimizeToTray',
    descKey: 'settingMinimizeToTrayDesc',
  },
];

const DESKTOP_TOGGLES_AFTER_TRAY_MODE: SettingToggleSpec[] = [
  {
    key: 'explorer_context_menu',
    labelKey: 'settingExplorerMenu',
    descKey: 'settingExplorerMenuDesc',
  },
];

export const TRAY_MEMORY_MODE_OPTIONS: ReadonlyArray<{
  value: TrayMemoryMode;
  labelKey: TranslationKey;
}> = [
  { value: 'hide', labelKey: 'trayMemoryModeHide' },
  { value: 'delayed_release', labelKey: 'trayMemoryModeDelayedRelease' },
  { value: 'immediate_release', labelKey: 'trayMemoryModeImmediateRelease' },
];

const TRANSFER_SETTINGS: SettingToggleSpec[] = [
  { key: 'auto_accept', labelKey: 'settingAutoAccept', descKey: 'settingAutoAcceptDesc' },
  {
    key: 'auto_save_receive_dir',
    labelKey: 'settingAutoSaveReceiveDir',
    descKey: 'settingAutoSaveReceiveDirDesc',
  },
  {
    key: 'notification_sound',
    labelKey: 'settingNotificationSound',
    descKey: 'settingNotificationSoundDesc',
  },
  { key: 'send_sound', labelKey: 'settingSendSound', descKey: 'settingSendSoundDesc' },
  { key: 'receive_sound', labelKey: 'settingReceiveSound', descKey: 'settingReceiveSoundDesc' },
];

export function buildSettingsPayload(
  current: SettingsViewData | null,
  overrides: Partial<SettingsPayload> = {}
): SettingsPayload {
  return {
    version: 1,
    auto_start: Boolean(current?.auto_start),
    minimize_to_tray: Boolean(current?.minimize_to_tray),
    tray_memory_mode: normalizeTrayMemoryMode(current?.tray_memory_mode),
    explorer_context_menu: Boolean(current?.explorer_context_menu),
    auto_accept: Boolean(current?.auto_accept),
    receive_dir: current?.receive_dir ?? '',
    auto_save_receive_dir:
      current?.auto_save_receive_dir === undefined ? true : Boolean(current.auto_save_receive_dir),
    notification_sound: Boolean(current?.notification_sound),
    send_sound: Boolean(current?.send_sound),
    receive_sound: Boolean(current?.receive_sound),
    lan_address: current?.configured_lan_address ?? current?.lan_address ?? '',
    ...overrides,
  };
}

export default function SettingsView({
  locale,
  notify,
  openConfirm,
  onBadgeChange,
  onConnectionChange,
  onSettingsSynced,
}: ToolViewProps) {
  const [settings, setSettings] = useState<SettingsViewData | null>(null);
  const [settingsBusy, setSettingsBusy] = useState(false);
  const [privSvc, setPrivSvc] = useState<PrivilegeServiceStatus | null>(null);
  const [privSvcBusy, setPrivSvcBusy] = useState(false);
  const [desiredSvcMode, setDesiredSvcMode] = useState<ServiceStartupMode>('auto');
  const settingsBusyRef = useRef(false);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    void (async () => {
      try {
        const res = await fetchSettings();
        if (!mountedRef.current) return;
        setSettings(res);
        onBadgeChange({ hasUnsavedSettings: Boolean(res.has_unsaved_changes) });
        onConnectionChange('connected');
        onSettingsSynced(res);
      } catch (err) {
        if (!mountedRef.current) return;
        onConnectionChange('error');
        notify(err instanceof Error ? err.message : String(err), 'error');
      }
    })();
    void fetchPrivilegeService()
      .then((svc) => {
        if (!mountedRef.current) return;
        setPrivSvc(svc);
        if (svc.startup_mode === 'auto' || svc.startup_mode === 'on_demand') {
          setDesiredSvcMode(svc.startup_mode);
        }
      })
      .catch(() => {
        // Optional endpoint in minimal mocks.
      });

    return () => {
      mountedRef.current = false;
    };
  }, [notify, onBadgeChange, onConnectionChange, onSettingsSynced]);

  const applyUpdatedSettings = useCallback(
    (updated: SettingsViewData, message: string) => {
      setSettings(updated);
      onBadgeChange({ hasUnsavedSettings: Boolean(updated.has_unsaved_changes) });
      onConnectionChange('connected');
      onSettingsSynced(updated);
      notify(message, 'success');
    },
    [notify, onBadgeChange, onConnectionChange, onSettingsSynced]
  );

  const runSettingsAction = useCallback(
    async (
      action: () => Promise<SettingsViewData>,
      resolveMessage: (updated: SettingsViewData) => string
    ) => {
      if (settingsBusyRef.current) return;
      settingsBusyRef.current = true;
      setSettingsBusy(true);
      try {
        const updated = await action();
        if (!mountedRef.current) return;
        applyUpdatedSettings(updated, resolveMessage(updated));
      } catch (err) {
        if (!mountedRef.current) return;
        if (!(err instanceof ApiError)) {
          onConnectionChange('error');
        }
        notify(err instanceof Error ? err.message : String(err), 'error');
      } finally {
        settingsBusyRef.current = false;
        if (mountedRef.current) {
          setSettingsBusy(false);
        }
      }
    },
    [applyUpdatedSettings, notify, onConnectionChange]
  );

  const configured = settings?.configured_lan_address ?? settings?.lan_address ?? '';
  const effective = settings?.effective_lan_address || '';
  const unsaved = Boolean(settings?.has_unsaved_changes);
  const candidates = settings?.lan_address_candidates || [];
  const hasConfigured = candidates.some((c) => c.address === configured);
  const isStale = Boolean(configured && !hasConfigured);
  const lanAvailable = Boolean(settings?.lan_address_available);
  const trayMemoryMode = normalizeTrayMemoryMode(settings?.tray_memory_mode);
  const controlsDisabled = settingsBusy || !settings;

  const handleToggleChange = (key: BooleanSettingKey, checked: boolean) => {
    void runSettingsAction(
      () => apiApplyRuntimeSettings(buildSettingsPayload(settings, { [key]: checked })),
      (updated) =>
        t(locale, updated.has_unsaved_changes ? 'settingsAppliedUnsaved' : 'settingsAppliedSynced')
    );
  };

  const handleTrayMemoryModeChange = (mode: TrayMemoryMode) => {
    void runSettingsAction(
      () => apiApplyRuntimeSettings(buildSettingsPayload(settings, { tray_memory_mode: mode })),
      (updated) =>
        t(locale, updated.has_unsaved_changes ? 'settingsAppliedUnsaved' : 'settingsAppliedSynced')
    );
  };

  const handleLanChange = (value: string) => {
    void runSettingsAction(
      () => apiApplyRuntimeSettings(buildSettingsPayload(settings, { lan_address: value })),
      (updated) =>
        t(locale, updated.has_unsaved_changes ? 'settingsAppliedUnsaved' : 'settingsAppliedSynced')
    );
  };

  const handleBrowseReceiveDir = async () => {
    if (controlsDisabled) return;
    try {
      const res = await pickReceiveDir();
      if (!mountedRef.current || !res.selected || !res.path) return;
      void runSettingsAction(
        () => apiApplyRuntimeSettings(buildSettingsPayload(settings, { receive_dir: res.path })),
        (updated) =>
          t(locale, updated.has_unsaved_changes ? 'settingsAppliedUnsaved' : 'settingsAppliedSynced')
      );
    } catch (err) {
      if (!mountedRef.current) return;
      notify(err instanceof Error ? err.message : String(err), 'error');
    }
  };

  const handleResetReceiveDir = () => {
    if (controlsDisabled) return;
    void runSettingsAction(
      () => apiApplyRuntimeSettings(buildSettingsPayload(settings, { receive_dir: '' })),
      (updated) =>
        t(locale, updated.has_unsaved_changes ? 'settingsAppliedUnsaved' : 'settingsAppliedSynced')
    );
  };

  const runPrivServiceAction = async (
    action: () => Promise<PrivilegeServiceStatus>,
    successMsg: string
  ) => {
    if (privSvcBusy) return;
    setPrivSvcBusy(true);
    try {
      const updated = await action();
      if (!mountedRef.current) return;
      setPrivSvc(updated);
      if (updated.startup_mode === 'auto' || updated.startup_mode === 'on_demand') {
        setDesiredSvcMode(updated.startup_mode);
      }
      notify(successMsg, 'success');
    } catch (err) {
      if (!mountedRef.current) return;
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      if (mountedRef.current) {
        setPrivSvcBusy(false);
      }
    }
  };

  const handlePrivServiceModeChange = (mode: ServiceStartupMode) => {
    setDesiredSvcMode(mode);
    if (privSvc?.installed) {
      void runPrivServiceAction(
        () => setPrivilegeServiceMode(mode),
        t(locale, 'privServiceModeUpdatedToast')
      );
    }
  };

  const handleSave = () => {
    void runSettingsAction(
      () => apiSaveSettings(buildSettingsPayload(settings)),
      () => t(locale, 'settingsSaved')
    );
  };

  const handleDiscard = () => {
    void runSettingsAction(
      () => apiDiscardRuntimeSettings(),
      () => t(locale, 'settingsDiscarded')
    );
  };

  const handleReset = () => {
    if (controlsDisabled) return;
    openConfirm({
      title: t(locale, 'settingsResetModalTitle'),
      description: t(locale, 'settingsResetModalDesc'),
      confirmLabel: t(locale, 'settingsResetModalConfirm'),
      tone: 'danger',
      onConfirm: async () => {
        await runSettingsAction(
          () => apiResetRuntimeSettings(),
          () => t(locale, 'settingsResetApplied')
        );
      },
    });
  };

  const renderToggleRow = (spec: SettingToggleSpec) => {
    const checked = Boolean(settings?.[spec.key]);
    return (
      <div key={spec.key} class="setting-row">
        <div class="setting-copy">
          <label class="setting-name" for={`setting-${spec.key}`}>
            {t(locale, spec.labelKey)}
          </label>
          <div class="setting-desc">{t(locale, spec.descKey)}</div>
        </div>
        <label class="switch">
          <input
            id={`setting-${spec.key}`}
            type="checkbox"
            data-setting={spec.key}
            checked={checked}
            disabled={controlsDisabled}
            onChange={(e) => handleToggleChange(spec.key, e.currentTarget.checked)}
          />
          <span class="slider" />
        </label>
      </div>
    );
  };

  return (
    <div id="view-settings" class="single-column-stage" data-view="settings">
      <header class="view-header">
        <div class="view-header-text">
          <h1 class="view-title">{t(locale, 'settingsTitle')}</h1>
          <p class="view-subtitle">{t(locale, 'settingsSubtitle')}</p>
        </div>
      </header>

      {unsaved && (
        <div class="unsaved-banner glass-card" role="status">
          <Icon name="alert" className="icon-sm banner-icon" />
          <span>{t(locale, 'settingsUnsavedBanner')}</span>
        </div>
      )}

      <section class="settings-group">
        <h2 class="group-heading">{t(locale, 'settingsGroupNetwork')}</h2>
        <div class="glass-card settings-card">
          <div class="setting-row setting-row-select">
            <div class="setting-copy">
              <label class="setting-name" for="lan-address">
                {t(locale, 'settingLanAddress')}
              </label>
              <div class="setting-desc">
                {effective
                  ? t(locale, 'settingLanEffective', { address: effective })
                  : t(locale, 'settingLanNone')}
                {settings?.lan_address_notice ? ` ${settings.lan_address_notice}` : ''}
              </div>
            </div>
            <select
              id="lan-address"
              class="address-select"
              value={configured}
              disabled={controlsDisabled || !lanAvailable}
              onChange={(e) => handleLanChange(e.currentTarget.value)}
            >
              <option value="">
                {effective
                  ? t(locale, 'settingLanAutoWithCurrent', { address: effective })
                  : t(locale, 'settingLanAuto')}
              </option>
              {isStale && (
                <option value={configured} disabled>
                  {t(locale, 'settingLanStale', { address: configured })}
                </option>
              )}
              {candidates.map((cand) => (
                <option key={`${cand.address}-${cand.interface}`} value={cand.address}>
                  {cand.address} · {cand.interface || t(locale, 'settingLanFallbackInterface')}{' '}
                  {cand.family || ''}
                  {cand.virtual ? ` · ${t(locale, 'settingLanVirtual')}` : ''}
                </option>
              ))}
            </select>
          </div>
        </div>
      </section>

      <section class="settings-group">
        <h2 class="group-heading">{t(locale, 'settingsGroupDesktop')}</h2>
        <div class="glass-card settings-card">
          {DESKTOP_TOGGLES_BEFORE_TRAY_MODE.map(renderToggleRow)}
          <div class="setting-row setting-row-select">
            <div class="setting-copy">
              <label class="setting-name" for="setting-tray_memory_mode">
                {t(locale, 'settingTrayMemoryMode')}
              </label>
              <div class="setting-desc">{t(locale, 'settingTrayMemoryModeDesc')}</div>
            </div>
            <select
              id="setting-tray_memory_mode"
              class="address-select"
              data-setting="tray_memory_mode"
              value={trayMemoryMode}
              disabled={controlsDisabled}
              onChange={(e) =>
                handleTrayMemoryModeChange(normalizeTrayMemoryMode(e.currentTarget.value))
              }
            >
              {TRAY_MEMORY_MODE_OPTIONS.map((opt) => (
                <option key={opt.value} value={opt.value}>
                  {t(locale, opt.labelKey)}
                </option>
              ))}
            </select>
          </div>
          {DESKTOP_TOGGLES_AFTER_TRAY_MODE.map(renderToggleRow)}
        </div>
      </section>

      <section class="settings-group">
        <h2 class="group-heading">{t(locale, 'settingsGroupTransfer')}</h2>
        <div class="glass-card settings-card">
          <div class="setting-row setting-row-select">
            <div class="setting-copy">
              <label class="setting-name" for="setting-receive_dir">
                {t(locale, 'settingReceiveDir')}
              </label>
              <div class="setting-desc">{t(locale, 'settingReceiveDirDesc')}</div>
            </div>
            <div class="setting-path-controls">
              <input
                id="setting-receive_dir"
                type="text"
                class="setting-path-input"
                value={settings?.receive_dir || settings?.effective_receive_dir || ''}
                placeholder={
                  settings?.default_receive_dir || t(locale, 'settingReceiveDirPlaceholder')
                }
                readOnly
              />
              <button
                type="button"
                class="btn btn-secondary btn-xs"
                disabled={controlsDisabled}
                onClick={() => void handleBrowseReceiveDir()}
              >
                {t(locale, 'settingReceiveDirBrowse')}
              </button>
              {Boolean(settings?.receive_dir) && (
                <button
                  type="button"
                  class="btn btn-secondary btn-xs"
                  disabled={controlsDisabled}
                  onClick={handleResetReceiveDir}
                >
                  {t(locale, 'settingReceiveDirReset')}
                </button>
              )}
            </div>
          </div>
          {TRANSFER_SETTINGS.map(renderToggleRow)}
        </div>
      </section>

      {privSvc && privSvc.supported && (
        <section class="settings-group">
          <h2 class="group-heading">{t(locale, 'settingsGroupPrivilegeService')}</h2>
          <div class="glass-card settings-card">
            <div class="setting-row setting-row-select">
              <div class="setting-copy">
                <div class="setting-name">
                  {t(locale, 'privServiceNameLabel')} · <code>{privSvc.service_name}</code>
                </div>
                <div class="setting-desc">
                  {privSvc.binary_available
                    ? t(locale, 'privServiceDesc')
                    : t(locale, 'privServiceBinaryMissing')}
                </div>
              </div>
              <div class="setting-path-controls">
                <span
                  class={`status-pill ${
                    privSvc.running
                      ? 'status-ok'
                      : privSvc.installed
                        ? 'status-warn'
                        : 'status-neutral'
                  }`}
                >
                  {privSvc.running
                    ? t(locale, 'privServiceRunning')
                    : privSvc.installed
                      ? t(locale, 'privServiceStopped')
                      : t(locale, 'privServiceNotInstalled')}
                </span>
                {!privSvc.installed ? (
                  <button
                    type="button"
                    class="btn btn-primary btn-xs"
                    disabled={privSvcBusy || !privSvc.binary_available}
                    onClick={() =>
                      void runPrivServiceAction(
                        () => installPrivilegeService(desiredSvcMode),
                        t(locale, 'privServiceInstalledToast')
                      )
                    }
                  >
                    {t(locale, 'privServiceInstallBtn')}
                  </button>
                ) : (
                  <>
                    {privSvc.running ? (
                      <button
                        type="button"
                        class="btn btn-secondary btn-xs"
                        disabled={privSvcBusy}
                        onClick={() =>
                          void runPrivServiceAction(
                            () => stopPrivilegeService(),
                            t(locale, 'privServiceStoppedToast')
                          )
                        }
                      >
                        {t(locale, 'privServiceStopBtn')}
                      </button>
                    ) : (
                      <button
                        type="button"
                        class="btn btn-primary btn-xs"
                        disabled={privSvcBusy}
                        onClick={() =>
                          void runPrivServiceAction(
                            () => startPrivilegeService(),
                            t(locale, 'privServiceStartedToast')
                          )
                        }
                      >
                        {t(locale, 'privServiceStartBtn')}
                      </button>
                    )}
                    <button
                      type="button"
                      class="btn btn-danger-ghost btn-xs"
                      disabled={privSvcBusy}
                      onClick={() =>
                        void runPrivServiceAction(
                          () => uninstallPrivilegeService(),
                          t(locale, 'privServiceUninstalledToast')
                        )
                      }
                    >
                      {t(locale, 'privServiceUninstallBtn')}
                    </button>
                  </>
                )}
              </div>
            </div>

            <div class="setting-row setting-row-select">
              <div class="setting-copy">
                <label class="setting-name" for="setting-priv_service_mode">
                  {t(locale, 'privServiceModeLabel')}
                </label>
                <div class="setting-desc">{t(locale, 'privServiceModeDesc')}</div>
              </div>
              <select
                id="setting-priv_service_mode"
                class="address-select"
                value={desiredSvcMode}
                disabled={privSvcBusy}
                onChange={(e) =>
                  handlePrivServiceModeChange(
                    e.currentTarget.value === 'on_demand' ? 'on_demand' : 'auto'
                  )
                }
              >
                <option value="auto">{t(locale, 'privServiceModeAuto')}</option>
                <option value="on_demand">{t(locale, 'privServiceModeOnDemand')}</option>
              </select>
            </div>
          </div>
        </section>
      )}

      <div class="settings-action-bar">
        <button
          id="save-settings"
          type="button"
          class="btn btn-primary"
          disabled={controlsDisabled}
          onClick={handleSave}
        >
          {t(locale, 'settingsSave')}
        </button>
        {unsaved && (
          <button
            id="discard-settings"
            type="button"
            class="btn btn-secondary"
            disabled={controlsDisabled}
            onClick={handleDiscard}
          >
            {t(locale, 'settingsDiscard')}
          </button>
        )}
        <button
          id="reset-settings"
          type="button"
          class="btn btn-danger-ghost"
          disabled={controlsDisabled}
          onClick={handleReset}
        >
          {t(locale, 'settingsReset')}
        </button>
      </div>
    </div>
  );
}
