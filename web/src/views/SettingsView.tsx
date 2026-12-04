import type { ToolViewProps } from '../registry';
import type { SettingsPayload, SettingsView as SettingsViewData } from '../types';
import type { TranslationKey } from '../i18n/translations';
import { t } from '../i18n/translations';
import { Icon } from '../components/Icons';

type BooleanSettingKey =
  | 'auto_start'
  | 'minimize_to_tray'
  | 'explorer_context_menu'
  | 'auto_accept'
  | 'notification_sound'
  | 'send_sound'
  | 'receive_sound';

interface SettingToggleSpec {
  key: BooleanSettingKey;
  labelKey: TranslationKey;
  descKey: TranslationKey;
}

const DESKTOP_SETTINGS: SettingToggleSpec[] = [
  { key: 'auto_start', labelKey: 'settingAutoStart', descKey: 'settingAutoStartDesc' },
  {
    key: 'minimize_to_tray',
    labelKey: 'settingMinimizeToTray',
    descKey: 'settingMinimizeToTrayDesc',
  },
  {
    key: 'explorer_context_menu',
    labelKey: 'settingExplorerMenu',
    descKey: 'settingExplorerMenuDesc',
  },
];

const TRANSFER_SETTINGS: SettingToggleSpec[] = [
  { key: 'auto_accept', labelKey: 'settingAutoAccept', descKey: 'settingAutoAcceptDesc' },
  {
    key: 'notification_sound',
    labelKey: 'settingNotificationSound',
    descKey: 'settingNotificationSoundDesc',
  },
  { key: 'send_sound', labelKey: 'settingSendSound', descKey: 'settingSendSoundDesc' },
  { key: 'receive_sound', labelKey: 'settingReceiveSound', descKey: 'settingReceiveSoundDesc' },
];

function buildPayload(
  current: SettingsViewData | null,
  overrides: Partial<SettingsPayload> = {}
): SettingsPayload {
  return {
    version: 1,
    auto_start: Boolean(current?.auto_start),
    minimize_to_tray: Boolean(current?.minimize_to_tray),
    explorer_context_menu: Boolean(current?.explorer_context_menu),
    auto_accept: Boolean(current?.auto_accept),
    notification_sound: Boolean(current?.notification_sound),
    send_sound: Boolean(current?.send_sound),
    receive_sound: Boolean(current?.receive_sound),
    lan_address: current?.configured_lan_address ?? current?.lan_address ?? '',
    ...overrides,
  };
}

export default function SettingsView({
  locale,
  settings,
  settingsBusy,
  openConfirm,
  onApplyRuntimeSettings,
  onSaveSettings,
  onDiscardSettings,
  onResetSettings,
}: ToolViewProps) {
  const configured = settings?.configured_lan_address ?? settings?.lan_address ?? '';
  const effective = settings?.effective_lan_address || '';
  const unsaved = Boolean(settings?.has_unsaved_changes);
  const candidates = settings?.lan_address_candidates || [];
  const hasConfigured = candidates.some((c) => c.address === configured);
  const isStale = Boolean(configured && !hasConfigured);
  const lanAvailable = Boolean(settings?.lan_address_available);

  const handleToggleChange = (key: BooleanSettingKey, checked: boolean) => {
    void onApplyRuntimeSettings(buildPayload(settings, { [key]: checked }));
  };

  const handleLanChange = (value: string) => {
    void onApplyRuntimeSettings(buildPayload(settings, { lan_address: value }));
  };

  const handleSave = () => {
    void onSaveSettings(buildPayload(settings));
  };

  const handleReset = () => {
    if (settingsBusy) return;
    openConfirm({
      title: t(locale, 'settingsResetModalTitle'),
      description: t(locale, 'settingsResetModalDesc'),
      confirmLabel: t(locale, 'settingsResetModalConfirm'),
      tone: 'danger',
      onConfirm: async () => {
        await onResetSettings();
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
            disabled={settingsBusy}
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
              disabled={settingsBusy || !lanAvailable}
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
          {DESKTOP_SETTINGS.map(renderToggleRow)}
        </div>
      </section>

      <section class="settings-group">
        <h2 class="group-heading">{t(locale, 'settingsGroupTransfer')}</h2>
        <div class="glass-card settings-card">
          {TRANSFER_SETTINGS.map(renderToggleRow)}
        </div>
      </section>

      <div class="settings-action-bar">
        <button
          id="save-settings"
          type="button"
          class="btn btn-primary"
          disabled={settingsBusy}
          onClick={handleSave}
        >
          {t(locale, 'settingsSave')}
        </button>
        {unsaved && (
          <button
            id="discard-settings"
            type="button"
            class="btn btn-secondary"
            disabled={settingsBusy}
            onClick={() => void onDiscardSettings()}
          >
            {t(locale, 'settingsDiscard')}
          </button>
        )}
        <button
          id="reset-settings"
          type="button"
          class="btn btn-danger-ghost"
          disabled={settingsBusy}
          onClick={handleReset}
        >
          {t(locale, 'settingsReset')}
        </button>
      </div>
    </div>
  );
}
