import { useEffect, useState } from 'preact/hooks';
import { ApiError, setAirDropIdentityMode } from '../api/client';
import { t } from '../i18n/translations';
import type { AirDropStatus, Locale } from '../types';
import { Icon } from './Icons';

export function isAppleIdentityReady(status?: AirDropStatus | null): boolean {
  return Boolean(status?.apple_identity?.present);
}

export function formatIdentityCapsuleLabel(
  locale: Locale,
  status?: AirDropStatus | null
): string {
  const ready = isAppleIdentityReady(status);
  const enabled = Boolean(status?.apple_id_enabled) && ready;
  if (!enabled) {
    return t(locale, 'airdropIdentityCapsuleAnon');
  }
  return status?.receive_mode === 'contacts'
    ? t(locale, 'airdropIdentityCapsuleContacts')
    : t(locale, 'airdropIdentityCapsuleEveryone');
}

interface AirDropIdentityPopoverProps {
  locale: Locale;
  open: boolean;
  onClose: () => void;
  status: AirDropStatus;
  onStatusUpdated: (next: AirDropStatus) => void;
  onOpenPluginSettings: () => void;
  notify: (message: string, tone?: 'info' | 'success' | 'error') => void;
}

export function AirDropIdentityPopover({
  locale,
  open,
  onClose,
  status,
  onStatusUpdated,
  onOpenPluginSettings,
  notify,
}: AirDropIdentityPopoverProps) {
  const [busy, setBusy] = useState(false);
  const [promptUnconfigured, setPromptUnconfigured] = useState(false);

  useEffect(() => {
    if (!open) {
      setPromptUnconfigured(false);
      return;
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, onClose]);

  if (!open) return null;

  const identity = status.apple_identity;
  const certPresent = Boolean(identity?.present);
  const appleIdActive = Boolean(status.apple_id_enabled) && certPresent;
  const receiveMode = appleIdActive && status.receive_mode === 'contacts' ? 'contacts' : 'everyone';

  const summaryText = !certPresent
    ? t(locale, 'airdropIdentitySummaryNone')
    : identity?.source === 'appleid' && identity?.account
      ? t(locale, 'airdropIdentitySummaryAppleId', { account: identity.account })
      : t(locale, 'airdropIdentitySummaryMac');

  const handleToggleEnabled = async (nextOn: boolean) => {
    if (nextOn && !certPresent) {
      setPromptUnconfigured(true);
      notify(t(locale, 'airdropIdentityUnconfiguredTitle'), 'info');
      return;
    }
    setBusy(true);
    try {
      const next = await setAirDropIdentityMode({
        apple_id_enabled: nextOn,
        receive_mode: nextOn ? receiveMode : 'everyone',
      });
      onStatusUpdated(next);
      notify(
        t(locale, nextOn ? 'airdropIdentityModeSaved' : 'airdropIdentityModeRestoredAnon'),
        'success'
      );
    } catch (err) {
      if (err instanceof ApiError && err.code === 'identity_not_configured') {
        setPromptUnconfigured(true);
      }
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusy(false);
    }
  };

  const handleSelectReceiveMode = async (target: 'everyone' | 'contacts') => {
    if (!certPresent) {
      setPromptUnconfigured(true);
      return;
    }
    if (!appleIdActive) return;
    setBusy(true);
    try {
      const next = await setAirDropIdentityMode({
        apple_id_enabled: true,
        receive_mode: target,
      });
      onStatusUpdated(next);
      notify(t(locale, 'airdropIdentityModeSaved'), 'success');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div
      class="glass-card airdrop-wifi-popover airdrop-identity-popover"
      role="dialog"
      aria-label={t(locale, 'airdropIdentityTitle')}
      onClick={(e) => e.stopPropagation()}
    >
      <div class="airdrop-wifi-popover-header">
        <div class="airdrop-wifi-popover-title-wrap">
          <Icon name="userCheck" className="icon-sm" />
          <div>
            <div class="airdrop-wifi-popover-title">{t(locale, 'airdropIdentityTitle')}</div>
            <div class="airdrop-wifi-popover-subtitle" title={summaryText}>
              {summaryText}
            </div>
          </div>
        </div>
      </div>

      <div class="airdrop-identity-toggle-row">
        <div class="airdrop-identity-toggle-copy">
          <div class="airdrop-identity-toggle-title">{t(locale, 'airdropIdentitySwitchLabel')}</div>
          <div class="airdrop-identity-toggle-desc">{t(locale, 'airdropIdentitySwitchDesc')}</div>
        </div>
        <label class="switch" aria-label={t(locale, 'airdropIdentitySwitchLabel')}>
          <input
            type="checkbox"
            checked={appleIdActive}
            disabled={busy}
            onChange={(e) => void handleToggleEnabled((e.target as HTMLInputElement).checked)}
          />
          <span class="slider" />
        </label>
      </div>

      {!certPresent && (
        <div
          class={`airdrop-identity-unconfigured ${promptUnconfigured ? 'is-emphasized' : ''}`}
          role="note"
        >
          <div class="airdrop-identity-unconfigured-title">
            <Icon name="alert" className="icon-xs" />
            <span>{t(locale, 'airdropIdentityUnconfiguredTitle')}</span>
          </div>
          <p class="airdrop-identity-unconfigured-desc">
            {t(locale, 'airdropIdentityUnconfiguredDesc')}
          </p>
          <button
            type="button"
            class="btn btn-primary btn-xs"
            onClick={() => {
              onClose();
              onOpenPluginSettings();
            }}
          >
            <Icon name="sliders" className="icon-xs" />
            <span>{t(locale, 'airdropIdentityGoConfigure')}</span>
          </button>
        </div>
      )}

      {certPresent && (
        <div
          class={`airdrop-identity-radio-section ${appleIdActive ? '' : 'is-disabled'}`}
          role="radiogroup"
          aria-label={t(locale, 'airdropIdentityWhoTitle')}
        >
          <div class="airdrop-identity-section-label">{t(locale, 'airdropIdentityWhoTitle')}</div>
          {(
            [
              {
                id: 'everyone' as const,
                titleKey: 'airdropIdentityEveryone' as const,
                descKey: 'airdropIdentityEveryoneDesc' as const,
              },
              {
                id: 'contacts' as const,
                titleKey: 'airdropIdentityContacts' as const,
                descKey: 'airdropIdentityContactsDesc' as const,
              },
            ] as const
          ).map((opt) => {
            const selected = receiveMode === opt.id;
            return (
              <button
                key={opt.id}
                type="button"
                role="radio"
                aria-checked={selected}
                disabled={busy || !appleIdActive}
                class={`airdrop-identity-radio-card ${selected ? 'is-selected' : ''}`}
                onClick={() => void handleSelectReceiveMode(opt.id)}
              >
                <span class={`airdrop-identity-radio-dot ${selected ? 'is-selected' : ''}`} />
                <span class="airdrop-identity-radio-copy">
                  <span class="airdrop-identity-radio-title">{t(locale, opt.titleKey)}</span>
                  <span class="airdrop-identity-radio-desc">{t(locale, opt.descKey)}</span>
                </span>
              </button>
            );
          })}
        </div>
      )}

      <div class="airdrop-identity-popover-footer">
        <button
          type="button"
          class="link-btn"
          onClick={() => {
            onClose();
            onOpenPluginSettings();
          }}
        >
          {t(locale, 'airdropIdentityManageLink')}
        </button>
      </div>
    </div>
  );
}
