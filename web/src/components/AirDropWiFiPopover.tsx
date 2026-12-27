import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import {
  connectAirDropWiFi,
  disconnectAirDropWiFi,
  fetchAirDropStatus,
  forgetAirDropWiFi,
  scanAirDropWiFi,
  setAirDropWiFiAuto,
} from '../api/client';
import { Icon } from './Icons';
import { t } from '../i18n/translations';
import type { AirDropStatus, AirDropWiFiNetwork, Locale } from '../types';

export function wifiBandLabel(channel?: number): '5G' | '2.4G' | '' {
  if (!channel || channel <= 0) return '';
  return channel > 14 ? '5G' : '2.4G';
}

export function wifiSignalBars(dbm?: number): 1 | 2 | 3 {
  if (typeof dbm !== 'number' || Number.isNaN(dbm)) return 2;
  if (dbm >= -60) return 3;
  if (dbm >= -75) return 2;
  return 1;
}

export function isWiFiNetworkSecured(security?: string): boolean {
  const s = (security || '').trim().toLowerCase();
  return Boolean(s && s !== 'open' && s !== 'none');
}

export function formatWiFiError(locale: Locale, raw?: string): string {
  const trimmed = (raw || '').trim();
  if (!trimmed) return '';
  const lower = trimmed.toLowerCase();
  if (lower.includes('tkip')) {
    return `${t(locale, 'airdropWifiErrTkip')} (${trimmed})`;
  }
  if (lower.includes('no compatible access point')) {
    return `${t(locale, 'airdropWifiErrNoCompatibleAp')} (${trimmed})`;
  }
  if (lower.includes('unsupported-network')) {
    return `${t(locale, 'airdropWifiErrUnsupported')} (${trimmed})`;
  }
  if (
    lower.includes('wrong-password') ||
    lower.includes('bad-password') ||
    lower.includes('auth-fail')
  ) {
    return `${t(locale, 'airdropWifiErrAuthFailed')} (${trimmed})`;
  }
  return trimmed;
}

export function sortWiFiNetworks(networks: AirDropWiFiNetwork[]): AirDropWiFiNetwork[] {
  return [...networks]
    .filter((net) => net.ssid && net.ssid.trim().length > 0)
    .sort((a, b) => {
      if (Boolean(a.connected) !== Boolean(b.connected)) {
        return a.connected ? -1 : 1;
      }
      if (Boolean(a.saved) !== Boolean(b.saved)) {
        return a.saved ? -1 : 1;
      }
      const dbmDiff = (b.dbm ?? -99) - (a.dbm ?? -99);
      if (dbmDiff !== 0) return dbmDiff;
      return a.ssid.localeCompare(b.ssid);
    });
}

function WiFiSignalIcon({ bars }: { bars: 1 | 2 | 3 }) {
  return (
    <svg class="wifi-signal-svg" viewBox="0 0 18 16" fill="none" aria-hidden="true">
      <path
        d="M1.5 5.5a11.5 11.5 0 0 1 15 0"
        stroke="currentColor"
        stroke-width="1.6"
        stroke-linecap="round"
        opacity={bars >= 3 ? 1 : 0.25}
      />
      <path
        d="M4.2 8.7a7.4 7.4 0 0 1 9.6 0"
        stroke="currentColor"
        stroke-width="1.6"
        stroke-linecap="round"
        opacity={bars >= 2 ? 1 : 0.25}
      />
      <circle cx="9" cy="12.5" r="1.4" fill="currentColor" />
    </svg>
  );
}

interface AirDropWiFiPopoverProps {
  locale: Locale;
  open: boolean;
  onClose: () => void;
  status: AirDropStatus;
  onStatusUpdated: (next: AirDropStatus) => void;
  notify: (message: string, tone?: 'info' | 'success' | 'error') => void;
}

export function AirDropWiFiPopover({
  locale,
  open,
  onClose,
  status,
  onStatusUpdated,
  notify,
}: AirDropWiFiPopoverProps) {
  const [busySsid, setBusySsid] = useState<string | null>(null);
  const [scanningLocal, setScanningLocal] = useState(false);
  const [pendingSsid, setPendingSsid] = useState<string | null>(null);
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [autoConnect, setAutoConnect] = useState(true);
  const [localError, setLocalError] = useState('');

  const inputRef = useRef<HTMLInputElement | null>(null);

  const sortedNetworks = useMemo(
    () => sortWiFiNetworks(status.wifi_networks || []),
    [status.wifi_networks]
  );

  const triggerScan = async () => {
    setScanningLocal(true);
    setLocalError('');
    try {
      const next = await scanAirDropWiFi();
      onStatusUpdated(next);
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setLocalError(msg);
    } finally {
      setScanningLocal(false);
    }
  };

  useEffect(() => {
    if (!open) {
      setPendingSsid(null);
      setPassword('');
      setShowPassword(false);
      setLocalError('');
      return;
    }
    void triggerScan();

    let cancelled = false;
    const timer = window.setInterval(() => {
      void fetchAirDropStatus()
        .then((next) => {
          if (!cancelled) {
            onStatusUpdated(next);
          }
        })
        .catch(() => {
          // Ignore transient polling errors while popover is open
        });
    }, 1500);

    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, onClose]);

  useEffect(() => {
    if (pendingSsid) {
      inputRef.current?.focus();
    }
  }, [pendingSsid]);

  if (!open) return null;

  const isScanning = Boolean(status.wifi_scanning || scanningLocal);
  const errorMessage = formatWiFiError(locale, localError || status.wifi_error);

  const handleConnect = async (ssid: string, pass = '', auto = true) => {
    setBusySsid(ssid);
    setLocalError('');
    try {
      const next = await connectAirDropWiFi({ ssid, password: pass, auto });
      onStatusUpdated(next);
      setPendingSsid(null);
      setPassword('');
      setShowPassword(false);
      notify(t(locale, 'airdropWifiConnectingTo', { ssid }), 'info');
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setLocalError(msg);
    } finally {
      setPassword('');
      setBusySsid(null);
    }
  };

  const handleDisconnect = async () => {
    setBusySsid('__disconnect__');
    setLocalError('');
    try {
      const next = await disconnectAirDropWiFi();
      onStatusUpdated(next);
    } catch (err) {
      setLocalError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusySsid(null);
    }
  };

  const handleForget = async (ssid: string) => {
    setBusySsid(ssid);
    setLocalError('');
    try {
      const next = await forgetAirDropWiFi(ssid);
      onStatusUpdated(next);
      if (pendingSsid === ssid) {
        setPendingSsid(null);
        setPassword('');
      }
    } catch (err) {
      setLocalError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusySsid(null);
    }
  };

  const handleToggleAuto = async (ssid: string, nextAuto: boolean) => {
    setBusySsid(ssid);
    setLocalError('');
    try {
      const next = await setAirDropWiFiAuto(ssid, nextAuto);
      onStatusUpdated(next);
    } catch (err) {
      setLocalError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusySsid(null);
    }
  };

  return (
    <div
      class="glass-card airdrop-wifi-popover"
      role="dialog"
      aria-label={t(locale, 'airdropWifiTitle')}
      onClick={(e) => e.stopPropagation()}
    >
      <div class="airdrop-wifi-popover-header">
        <div class="airdrop-wifi-popover-title-wrap">
          <Icon name="wifi" className="icon-sm" />
          <div>
            <div class="airdrop-wifi-popover-title">{t(locale, 'airdropWifiTitle')}</div>
            <div class="airdrop-wifi-popover-subtitle">
              {status.wifi_state === 'connected' && status.wifi_ssid
                ? t(locale, 'airdropWifiConnectedLabel', { ssid: status.wifi_ssid })
                : status.wifi_state === 'connecting'
                  ? t(locale, 'airdropWifiConnecting')
                  : t(locale, 'airdropWifiDisconnected')}
            </div>
          </div>
        </div>
        <button
          type="button"
          class={`btn-icon-glass ${isScanning ? 'is-spinning' : ''}`}
          title={t(locale, 'airdropWifiScan')}
          aria-label={t(locale, 'airdropWifiScan')}
          disabled={isScanning}
          onClick={() => void triggerScan()}
        >
          <Icon name="refresh" className="icon-xs" />
        </button>
      </div>

      {errorMessage && (
        <div class="airdrop-wifi-error" role="alert">
          <Icon name="alert" className="icon-xs" />
          <span>{errorMessage}</span>
        </div>
      )}

      <div class="airdrop-wifi-list">
        {sortedNetworks.length === 0 ? (
          <div class="airdrop-wifi-empty">
            {isScanning ? t(locale, 'airdropWifiScanning') : t(locale, 'airdropWifiEmpty')}
          </div>
        ) : (
          sortedNetworks.map((net) => {
            const band = wifiBandLabel(net.channel);
            const bars = wifiSignalBars(net.dbm);
            const secured = isWiFiNetworkSecured(net.security);
            const isExpanded = pendingSsid === net.ssid;
            const isBusy = busySsid === net.ssid || busySsid === '__disconnect__';
            const isConnected = Boolean(net.connected) || (status.wifi_state === 'connected' && status.wifi_ssid === net.ssid);
            const isConnecting =
              !isConnected &&
              (busySsid === net.ssid ||
                (status.wifi_state === 'connecting' && status.wifi_ssid === net.ssid));
            const securityLabel = (net.security || '').trim();

            return (
              <div
                key={net.ssid}
                class={`airdrop-wifi-row ${isConnected ? 'is-connected' : ''} ${isExpanded ? 'is-expanded' : ''}`}
              >
                <button
                  type="button"
                  class="airdrop-wifi-row-main"
                  disabled={isBusy}
                  onClick={() => {
                    if (isConnected) return;
                    if (net.saved || !secured) {
                      void handleConnect(net.ssid, '', net.auto ?? true);
                      return;
                    }
                    setPendingSsid(isExpanded ? null : net.ssid);
                    setPassword('');
                    setAutoConnect(true);
                    setLocalError('');
                  }}
                >
                  <span class="airdrop-wifi-signal">
                    <WiFiSignalIcon bars={bars} />
                  </span>
                  <span class="airdrop-wifi-ssid-wrap">
                    <span class="airdrop-wifi-ssid" title={net.ssid}>
                      {net.ssid}
                    </span>
                    <span class="airdrop-wifi-meta">
                      {band && <span class="airdrop-wifi-band">{band}</span>}
                      {securityLabel && (
                        <span class="airdrop-wifi-band">{securityLabel}</span>
                      )}
                      {typeof net.dbm === 'number' && !Number.isNaN(net.dbm) && (
                        <span class="airdrop-wifi-dbm">{net.dbm} dBm</span>
                      )}
                      {isConnected && (
                        <span class="airdrop-wifi-badge-ok">{t(locale, 'airdropWifiConnectedShort')}</span>
                      )}
                      {isConnecting && (
                        <span class="airdrop-wifi-badge-saved">{t(locale, 'airdropWifiConnectingShort')}</span>
                      )}
                      {!isConnected && !isConnecting && net.saved && (
                        <span class="airdrop-wifi-badge-saved">{t(locale, 'airdropWifiSaved')}</span>
                      )}
                    </span>
                  </span>
                  <span class="airdrop-wifi-row-right">
                    {secured && <Icon name="lock" className="icon-xs" />}
                    {isConnected && (
                      <span class="airdrop-wifi-check">
                        <Icon name="check" className="icon-xs" />
                      </span>
                    )}
                  </span>
                </button>

                {isConnected && (
                  <div class="airdrop-wifi-connected-actions">
                    <label class="airdrop-wifi-auto-toggle">
                      <input
                        type="checkbox"
                        checked={Boolean(net.auto)}
                        disabled={isBusy}
                        onChange={(e) =>
                          void handleToggleAuto(net.ssid, (e.target as HTMLInputElement).checked)
                        }
                      />
                      <span>{t(locale, 'airdropWifiAutoJoin')}</span>
                    </label>
                    <div class="airdrop-wifi-action-btns">
                      <button
                        type="button"
                        class="btn btn-secondary btn-xs"
                        disabled={isBusy}
                        onClick={() => void handleDisconnect()}
                      >
                        {t(locale, 'airdropWifiDisconnect')}
                      </button>
                      <button
                        type="button"
                        class="btn btn-danger-ghost btn-xs"
                        disabled={isBusy}
                        onClick={() => void handleForget(net.ssid)}
                      >
                        {t(locale, 'airdropWifiForget')}
                      </button>
                    </div>
                  </div>
                )}

                {!isConnected && net.saved && (
                  <div class="airdrop-wifi-saved-bar">
                    <button
                      type="button"
                      class="link-btn"
                      disabled={isBusy}
                      onClick={() => void handleForget(net.ssid)}
                    >
                      {t(locale, 'airdropWifiForget')}
                    </button>
                  </div>
                )}

                {!isConnected && isExpanded && (
                  <form
                    class="airdrop-wifi-pwd-drawer"
                    onSubmit={(e) => {
                      e.preventDefault();
                      void handleConnect(net.ssid, password, autoConnect);
                    }}
                  >
                    <div class="airdrop-wifi-pwd-input-row">
                      <input
                        ref={inputRef}
                        type={showPassword ? 'text' : 'password'}
                        class="airdrop-wifi-pwd-input"
                        placeholder={t(locale, 'airdropWifiPasswordPlaceholder')}
                        value={password}
                        onInput={(e) => setPassword((e.target as HTMLInputElement).value)}
                      />
                      <button
                        type="button"
                        class="btn-icon-glass"
                        aria-label={t(locale, 'airdropWifiTogglePassword')}
                        onClick={() => setShowPassword((prev) => !prev)}
                      >
                        <Icon name={showPassword ? 'eyeOff' : 'eye'} className="icon-xs" />
                      </button>
                    </div>
                    <div class="airdrop-wifi-pwd-footer">
                      <label class="airdrop-wifi-auto-toggle">
                        <input
                          type="checkbox"
                          checked={autoConnect}
                          onChange={(e) => setAutoConnect((e.target as HTMLInputElement).checked)}
                        />
                        <span>{t(locale, 'airdropWifiAutoJoin')}</span>
                      </label>
                      <div class="airdrop-wifi-action-btns">
                        <button
                          type="button"
                          class="btn btn-secondary btn-xs"
                          onClick={() => {
                            setPendingSsid(null);
                            setPassword('');
                          }}
                        >
                          {t(locale, 'cancel')}
                        </button>
                        <button
                          type="submit"
                          class="btn btn-primary btn-xs"
                          disabled={isBusy || password.length === 0}
                        >
                          {t(locale, 'airdropWifiConnectBtn')}
                        </button>
                      </div>
                    </div>
                  </form>
                )}
              </div>
            );
          })
        )}
      </div>
    </div>
  );
}
