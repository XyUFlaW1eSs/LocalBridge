import type { JSX } from 'preact';
import { useCallback, useEffect, useMemo, useRef, useState } from 'preact/hooks';
import {
  clearAirDropQueue,
  decideAirDropReceive,
  fetchAirDropStatus,
  refreshAirDropStatus,
  resetAirDropDriver,
  sendAirDropQueuedFiles,
  sendAirDropUpload,
  setAirDropDiscoverable,
  setAirDropMode,
  setAirDropPeerDeviceType,
  startPluginRuntimeService,
} from '../api/client';
import {
  AirDropIdentityPopover,
  formatIdentityCapsuleLabel,
} from '../components/AirDropIdentityPopover';
import { AirDropWiFiPopover } from '../components/AirDropWiFiPopover';
import { DeviceAvatar } from '../components/DeviceAvatar';
import { Icon } from '../components/Icons';
import { t } from '../i18n/translations';
import type { ToolViewProps } from '../registry';
import type { AirDropPeer, AirDropStatus, AirDropTransfer } from '../types';
import { formatBytes, formatDateTime } from '../utils/format';
import { requestOpenPluginModal } from '../utils/pluginModal';

export function computePeerRadarPosition(
  index: number,
  total: number
): { leftPercent: number; topPercent: number } {
  const count = Math.max(1, total);
  const angleDeg = -60 + (index * 360) / count;
  const rad = (angleDeg * Math.PI) / 180;
  const radius = index % 2 === 0 ? 31 : 38;
  return {
    leftPercent: Math.round((50 + Math.cos(rad) * radius) * 10) / 10,
    topPercent: Math.round((50 + Math.sin(rad) * radius) * 10) / 10,
  };
}

function driverBadgeInfo(
  driverState: string
): { labelKey: Parameters<typeof t>[1]; toneClass: string } {
  switch (driverState) {
    case 'awdl_active':
      return { labelKey: 'airdropDriverAwdl', toneClass: 'status-pill-accent' };
    case 'restoring':
      return { labelKey: 'airdropDriverRestoring', toneClass: 'status-pill-warn' };
    case 'unavailable':
      return { labelKey: 'airdropDriverUnavailable', toneClass: 'status-pill-danger' };
    default:
      return { labelKey: 'airdropDriverOem', toneClass: 'status-pill-ok' };
  }
}

export default function AirDropView({
  locale,
  airdropEnabled,
  notify,
  openConfirm,
  onNavigate,
  onBadgeChange,
  onConnectionChange,
}: ToolViewProps) {
  const [status, setStatus] = useState<AirDropStatus | null>(null);
  const [selectedPeerId, setSelectedPeerId] = useState<string>('');
  const [dragActive, setDragActive] = useState(false);
  const [uploadPercent, setUploadPercent] = useState<number | null>(null);
  const [busyAction, setBusyAction] = useState(false);
  const [wifiOpen, setWifiOpen] = useState(false);
  const [identityOpen, setIdentityOpen] = useState(false);

  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const wifiAnchorRef = useRef<HTMLDivElement | null>(null);
  const identityAnchorRef = useRef<HTMLDivElement | null>(null);
  const mountedRef = useRef(true);

  const applyStatus = useCallback(
    (raw: AirDropStatus) => {
      if (!mountedRef.current) return;
      const next: AirDropStatus = {
        ...raw,
        cards: Array.isArray(raw.cards) ? raw.cards : [],
        peers: Array.isArray(raw.peers) ? raw.peers : [],
        transfers: Array.isArray(raw.transfers) ? raw.transfers : [],
        queued_files: Array.isArray(raw.queued_files) ? raw.queued_files : [],
        wifi_networks: Array.isArray(raw.wifi_networks) ? raw.wifi_networks : [],
        wifi_known_networks: Array.isArray(raw.wifi_known_networks) ? raw.wifi_known_networks : [],
      };
      setStatus(next);
      const pendingReceives = next.transfers.filter(
        (tr) => tr.direction === 'receive' && tr.status === 'pending_approval'
      ).length;
      onBadgeChange({
        airdropEnabled: next.enabled,
        airdropPendingReceives: pendingReceives,
      });
      onConnectionChange('connected');
    },
    [onBadgeChange, onConnectionChange]
  );

  const refreshStatus = useCallback(async () => {
    try {
      const next = await fetchAirDropStatus();
      applyStatus(next);
    } catch (err) {
      if (!mountedRef.current) return;
      onConnectionChange('error');
      notify(err instanceof Error ? err.message : String(err), 'error');
    }
  }, [applyStatus, notify, onConnectionChange]);

  useEffect(() => {
    mountedRef.current = true;
    void refreshStatus();

    let source: EventSource | null = null;
    let pollTimer: number | null = null;

    if (typeof EventSource !== 'undefined') {
      source = new EventSource('/api/v1/airdrop/events');
      source.addEventListener('status', (evt) => {
        try {
          const parsed = JSON.parse((evt as MessageEvent<string>).data) as AirDropStatus;
          applyStatus(parsed);
        } catch {
          // Ignore malformed keepalive/SSE message
        }
      });
      source.onerror = () => {
        if (pollTimer === null) {
          pollTimer = window.setInterval(() => {
            void refreshStatus();
          }, 4000);
        }
      };
    } else {
      pollTimer = window.setInterval(() => {
        void refreshStatus();
      }, 4000);
    }

    return () => {
      mountedRef.current = false;
      source?.close();
      if (pollTimer !== null) {
        window.clearInterval(pollTimer);
      }
    };
  }, [applyStatus, refreshStatus]);

  useEffect(() => {
    if (!wifiOpen && !identityOpen) return;
    const handleOutside = (e: MouseEvent) => {
      const target = e.target as Node;
      if (wifiOpen && wifiAnchorRef.current && !wifiAnchorRef.current.contains(target)) {
        setWifiOpen(false);
      }
      if (identityOpen && identityAnchorRef.current && !identityAnchorRef.current.contains(target)) {
        setIdentityOpen(false);
      }
    };
    window.addEventListener('mousedown', handleOutside);
    return () => window.removeEventListener('mousedown', handleOutside);
  }, [wifiOpen, identityOpen]);

  const handleUploadFiles = useCallback(
    async (files: File[]) => {
      if (files.length === 0) return;
      setBusyAction(true);
      setUploadPercent(0);
      try {
        const res = await sendAirDropUpload(selectedPeerId, files, (pct) => setUploadPercent(pct));
        applyStatus(res.status);
        const firstFailed = res.transfers.find((tr) => tr.status === 'failed' && tr.error);
        if (firstFailed?.error) {
          notify(firstFailed.error, 'error');
        }
      } catch (err) {
        notify(err instanceof Error ? err.message : String(err), 'error');
      } finally {
        setBusyAction(false);
        setUploadPercent(null);
      }
    },
    [applyStatus, notify, selectedPeerId]
  );

  // Support Ctrl+V file paste when AirDrop workspace is active
  useEffect(() => {
    const onPaste = (e: ClipboardEvent) => {
      if (!status?.enabled) return;
      const files = Array.from(e.clipboardData?.files || []);
      if (files.length > 0) {
        e.preventDefault();
        void handleUploadFiles(files);
      }
    };
    window.addEventListener('paste', onPaste);
    return () => window.removeEventListener('paste', onPaste);
  }, [handleUploadFiles, status?.enabled]);

  const handleToggleDiscoverable = async () => {
    if (!status) return;
    const targetMode = status.discoverable === 'everyone' ? 'off' : 'everyone';
    setBusyAction(true);
    try {
      const next = await setAirDropDiscoverable(targetMode, 0);
      applyStatus(next);
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusyAction(false);
    }
  };

  const handleToggleRadioMode = async () => {
    if (!status) return;
    const nextMode = status.mode === 'concurrent' ? 'ondemand' : 'concurrent';
    setBusyAction(true);
    try {
      const next = await setAirDropMode(nextMode);
      applyStatus(next);
      notify(
        t(
          locale,
          nextMode === 'concurrent'
            ? 'airdropModeSwitchedConcurrent'
            : 'airdropModeSwitchedOnDemand'
        ),
        'success'
      );
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusyAction(false);
    }
  };

  const handleOpenAirDropPluginSettings = useCallback(() => {
    requestOpenPluginModal('airdrop');
    onNavigate('plugins');
  }, [onNavigate]);

  const handleRefreshSidecar = async () => {
    setBusyAction(true);
    try {
      const next = await refreshAirDropStatus();
      applyStatus(next);
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusyAction(false);
    }
  };

  const handleStartSidecarService = async () => {
    setBusyAction(true);
    try {
      await startPluginRuntimeService('airdrop');
      const next = await refreshAirDropStatus();
      applyStatus(next);
      notify(t(locale, 'pluginRuntimeServiceStarted'), 'success');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusyAction(false);
    }
  };

  const handleSendStaged = async () => {
    if (!status) return;
    const currentQueued = Array.isArray(status.queued_files) ? status.queued_files : [];
    if (currentQueued.length === 0) return;
    setBusyAction(true);
    try {
      const res = await sendAirDropQueuedFiles(
        selectedPeerId,
        currentQueued.map((q) => q.id)
      );
      applyStatus(res.status);
      const firstFailed = (res.transfers || []).find((tr) => tr.status === 'failed' && tr.error);
      if (firstFailed?.error) {
        notify(firstFailed.error, 'error');
      }
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusyAction(false);
    }
  };

  const handleClearQueue = async () => {
    try {
      await clearAirDropQueue();
      await refreshStatus();
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    }
  };

  const handleReceiveDecision = async (id: string, action: 'accept' | 'decline') => {
    try {
      const res = await decideAirDropReceive(id, action);
      applyStatus(res.status);
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    }
  };

  const handleSetPeerDeviceType = async (peer: AirDropPeer, deviceType: string) => {
    setBusyAction(true);
    try {
      const next = await setAirDropPeerDeviceType(peer.id, peer.name, deviceType);
      applyStatus(next);
      notify(
        deviceType === 'auto'
          ? t(locale, 'airdropPeerTypeReset', { name: peer.name })
          : t(locale, 'airdropPeerTypeSaved', { name: peer.name }),
        'success'
      );
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusyAction(false);
    }
  };

  const handleResetDriverClick = () => {
    openConfirm({
      title: t(locale, 'airdropResetConfirmTitle'),
      description: t(locale, 'airdropResetConfirmDesc'),
      confirmLabel: t(locale, 'airdropResetConfirmBtn'),
      tone: 'danger',
      onConfirm: async () => {
        const res = await resetAirDropDriver();
        applyStatus(res.status);
        notify(
          t(locale, 'airdropResetDone', { message: res.restore.message }),
          res.restore.restored ? 'success' : 'error'
        );
      },
    });
  };

  const handleDrop = (e: JSX.TargetedDragEvent<HTMLDivElement>) => {
    e.preventDefault();
    setDragActive(false);
    if (!status?.enabled) return;
    const files = Array.from(e.dataTransfer?.files || []);
    if (files.length > 0) {
      void handleUploadFiles(files);
    }
  };

  const enabled = status ? status.enabled : airdropEnabled;
  const peers = useMemo(
    () => (Array.isArray(status?.peers) ? status.peers : []),
    [status?.peers]
  );
  const transfers = Array.isArray(status?.transfers) ? status.transfers : [];
  const queuedFiles = Array.isArray(status?.queued_files) ? status.queued_files : [];
  const driverMeta = driverBadgeInfo(status?.driver_state || 'oem_windows');
  const selectedPeer: AirDropPeer | null = useMemo(
    () => peers.find((p) => p.id === selectedPeerId) || null,
    [peers, selectedPeerId]
  );

  if (!enabled) {
    return (
      <div class="single-column-stage">
        <header class="view-header">
          <div class="view-header-text">
            <h1 class="view-title">{t(locale, 'airdropTitle')}</h1>
            <p class="view-subtitle">{t(locale, 'airdropSubtitle')}</p>
          </div>
        </header>

        <div class="glass-card airdrop-disabled-card">
          <div class="airdrop-disabled-icon">
            <Icon name="shield" className="icon-lg" />
          </div>
          <p class="airdrop-disabled-copy">{t(locale, 'airdropDisabledBanner')}</p>
          <button
            type="button"
            class="btn btn-primary"
            onClick={() => onNavigate('plugins')}
          >
            <Icon name="plugins" className="icon-xs" />
            <span>{t(locale, 'airdropGoPlugins')}</span>
          </button>
        </div>
      </div>
    );
  }

  const isDiscovering = status?.discoverable === 'everyone';
  const radarSweeping = isDiscovering || status?.driver_state === 'awdl_active';
  const noticeText = status?.notice?.trim() ?? '';
  const hasRuntimeDiagnostic = Boolean(
    status &&
      (status.standalone_conflict ||
        status.service_path_mismatch ||
        !status.runtime_found ||
        status.service_state === 'not_installed')
  );
  const showDiagnosticCard = Boolean(
    status && (!status.service_connected || hasRuntimeDiagnostic || noticeText.length > 0)
  );
  const isConcurrentMode =
    status?.mode === 'concurrent' || status?.effective_mode === 'concurrent';

  return (
    <div class="airdrop-stage">
      <header class="view-header">
        <div class="view-header-text">
          <h1 class="view-title">{t(locale, 'airdropTitle')}</h1>
          <p class="view-subtitle">{t(locale, 'airdropSubtitle')}</p>
        </div>
      </header>

      {/* Top Glass Hardware & Visibility Control Bar */}
      <section class="glass-card airdrop-status-bar">
        <div class="airdrop-status-pills">
          <span
            class={`status-pill airdrop-driver-pill ${driverMeta.toneClass}`}
            title={`${t(locale, driverMeta.labelKey)}${status?.active_nic ? ` · ${status.active_nic}` : ''}`}
          >
            {t(locale, driverMeta.labelKey)}
            {status?.active_nic ? ` · ${status.active_nic}` : ''}
          </span>
          <span
            class={
              status?.service_connected
                ? 'status-pill status-pill-ok'
                : 'status-pill status-pill-warn'
            }
          >
            <Icon name="radar" className="icon-xs" />
            <span>
              {t(locale, status?.service_connected ? 'airdropServiceOnline' : 'airdropServiceOffline')}
            </span>
          </span>
          <button
            type="button"
            class={`status-pill status-pill-clickable airdrop-mode-pill ${
              status?.mode === 'concurrent' ? 'status-pill-accent' : 'status-pill-subtle'
            }`}
            disabled={busyAction || !status}
            title={t(locale, 'airdropModeToggleHint')}
            onClick={() => void handleToggleRadioMode()}
          >
            <Icon name="sliders" className="icon-xs" />
            <span>
              {t(
                locale,
                status?.mode === 'concurrent' ? 'airdropModeConcurrent' : 'airdropModeOnDemand'
              )}
            </span>
          </button>

          {status && (
            <div class="airdrop-wifi-anchor" ref={identityAnchorRef}>
              <button
                type="button"
                class={`status-pill status-pill-clickable airdrop-identity-pill ${
                  status.apple_id_enabled && status.apple_identity?.present
                    ? status.receive_mode === 'contacts'
                      ? 'status-pill-accent'
                      : 'status-pill-ok'
                    : 'status-pill-subtle'
                }`}
                onClick={() => {
                  setWifiOpen(false);
                  setIdentityOpen((prev) => !prev);
                }}
              >
                <Icon name="userCheck" className="icon-xs" />
                <span class="airdrop-identity-pill-label">
                  {formatIdentityCapsuleLabel(locale, status)}
                </span>
                <Icon name={identityOpen ? 'chevronUp' : 'chevronDown'} className="icon-xs" />
              </button>
              <AirDropIdentityPopover
                locale={locale}
                open={identityOpen}
                onClose={() => setIdentityOpen(false)}
                status={status}
                onStatusUpdated={applyStatus}
                onOpenPluginSettings={handleOpenAirDropPluginSettings}
                notify={notify}
              />
            </div>
          )}

          {isConcurrentMode && status && (
            <div class="airdrop-wifi-anchor" ref={wifiAnchorRef}>
              <button
                type="button"
                class={`status-pill status-pill-clickable airdrop-wifi-pill ${
                  status.wifi_state === 'connected' && status.wifi_ssid
                    ? 'status-pill-ok'
                    : status.wifi_state === 'connecting'
                      ? 'status-pill-accent'
                      : 'status-pill-warn'
                }`}
                disabled={!status.service_connected}
                onClick={() => {
                  setIdentityOpen(false);
                  setWifiOpen((prev) => !prev);
                }}
              >
                <Icon name="wifi" className="icon-xs" />
                <span
                  class="airdrop-wifi-pill-label"
                  title={
                    status.wifi_state === 'connected' && status.wifi_ssid
                      ? `Wi-Fi · ${status.wifi_ssid}`
                      : status.wifi_state === 'connecting'
                        ? t(locale, 'airdropWifiConnecting')
                        : t(locale, 'airdropWifiSelect')
                  }
                >
                  {status.wifi_state === 'connected' && status.wifi_ssid
                    ? `Wi-Fi · ${status.wifi_ssid}`
                    : status.wifi_state === 'connecting'
                      ? t(locale, 'airdropWifiConnecting')
                      : t(locale, 'airdropWifiSelect')}
                </span>
                <Icon name={wifiOpen ? 'chevronUp' : 'chevronDown'} className="icon-xs" />
              </button>
              <AirDropWiFiPopover
                locale={locale}
                open={wifiOpen}
                onClose={() => setWifiOpen(false)}
                status={status}
                onStatusUpdated={applyStatus}
                notify={notify}
              />
            </div>
          )}
        </div>

        <div class="airdrop-status-actions">
          <button
            type="button"
            class={isDiscovering ? 'btn btn-primary btn-sm' : 'btn btn-secondary btn-sm'}
            disabled={busyAction || !status?.service_connected}
            title={!status?.service_connected ? t(locale, 'airdropDiscoverDisabledOffline') : undefined}
            onClick={() => void handleToggleDiscoverable()}
          >
            <Icon name="radar" className="icon-xs" />
            <span>
              {isDiscovering
                ? t(locale, 'airdropListeningPause')
                : t(locale, 'airdropListeningStart')}
            </span>
          </button>

          <button
            type="button"
            class="btn btn-danger-ghost btn-sm"
            disabled={busyAction}
            onClick={handleResetDriverClick}
          >
            <Icon name="rotateCcw" className="icon-xs" />
            <span>{t(locale, 'airdropResetDriverBtn')}</span>
          </button>
        </div>
      </section>

      {showDiagnosticCard && status && (
        <section class="glass-card airdrop-sidecar-card">
          <div class="airdrop-sidecar-header">
            <div class="airdrop-sidecar-title-row">
              <Icon name="alert" className="icon-sm" />
              <h2 class="panel-heading">
                {t(
                  locale,
                  status.standalone_conflict
                    ? 'airdropSidecarConflictTitle'
                    : status.service_path_mismatch
                      ? 'airdropSidecarPathMismatchTitle'
                      : !status.service_connected
                        ? 'airdropSidecarTitle'
                        : 'airdropNoticeTitle'
                )}
              </h2>
            </div>
            {(!status.service_connected || hasRuntimeDiagnostic) && (
              <div class="airdrop-sidecar-actions">
                {!status.service_connected &&
                  status.service_state === 'stopped' &&
                  !status.standalone_conflict &&
                  !status.service_path_mismatch && (
                    <button
                      type="button"
                      class="btn btn-primary btn-xs"
                      disabled={busyAction}
                      onClick={() => void handleStartSidecarService()}
                    >
                      <Icon name="shield" className="icon-xs" />
                      <span>{t(locale, 'pluginRuntimeStartServiceBtn')}</span>
                    </button>
                  )}
                <button
                  type="button"
                  data-sidecar-cta="true"
                  class={hasRuntimeDiagnostic ? 'btn btn-primary btn-xs' : 'btn btn-secondary btn-xs'}
                  onClick={handleOpenAirDropPluginSettings}
                >
                  <Icon name="sliders" className="icon-xs" />
                  <span>
                    {t(
                      locale,
                      status.standalone_conflict
                        ? 'airdropSidecarResolveConflict'
                        : status.service_path_mismatch
                          ? 'airdropSidecarRepairPath'
                          : !status.runtime_found || status.service_state === 'not_installed'
                            ? 'airdropSidecarInstallRuntime'
                            : 'airdropSidecarConfigure'
                    )}
                  </span>
                </button>
                <button
                  type="button"
                  class={hasRuntimeDiagnostic ? 'btn btn-secondary btn-xs' : 'btn btn-primary btn-xs'}
                  disabled={busyAction || !status}
                  onClick={() => void handleRefreshSidecar()}
                >
                  <Icon name="refresh" className="icon-xs" />
                  <span>{t(locale, 'airdropSidecarRefresh')}</span>
                </button>
              </div>
            )}
          </div>
          <p class="airdrop-sidecar-desc">
            {status.standalone_conflict
              ? noticeText || t(locale, 'airdropSidecarConflictDesc')
              : status.service_path_mismatch
                ? noticeText || t(locale, 'airdropSidecarPathMismatchDesc')
                : !status.service_connected
                  ? status.service_state === 'stopped'
                    ? t(locale, 'airdropSidecarStopped')
                    : !status.runtime_found || status.service_state === 'not_installed'
                      ? t(locale, 'airdropSidecarNotInstalled')
                      : noticeText || t(locale, 'airdropSidecarPipeOffline')
                  : !status.runtime_found || status.service_state === 'not_installed'
                    ? noticeText || t(locale, 'airdropSidecarNotInstalled')
                    : noticeText}
          </p>
          {!status.service_connected && !status.standalone_conflict && !status.service_path_mismatch && (
            <p class="airdrop-sidecar-steps">{t(locale, 'airdropSidecarSteps')}</p>
          )}
        </section>
      )}

      {/* Scheme 1: Spatial Radar Split */}
      <div class="airdrop-split">
        {/* Left Panel: Spatial Radar */}
        <section class="glass-card radar-panel">
          <div class="radar-panel-header">
            <h2 class="panel-heading">{t(locale, 'airdropRadarTitle')}</h2>
            {selectedPeer && (
              <button
                type="button"
                class="link-btn"
                onClick={() => setSelectedPeerId('')}
              >
                {t(locale, 'airdropRadarClearPeer')}
              </button>
            )}
          </div>

          <div
            class={
              radarSweeping ? 'radar-stage radar-stage-active' : 'radar-stage'
            }
          >
            <div class="radar-ring radar-ring-1" aria-hidden="true" />
            <div class="radar-ring radar-ring-2" aria-hidden="true" />
            <div class="radar-ring radar-ring-3" aria-hidden="true" />
            {radarSweeping && <div class="radar-sweep" aria-hidden="true" />}

            <div class="radar-center-node">
              <div class="radar-center-avatar">
                <DeviceAvatar
                  type="pc"
                  size="center"
                  label={status?.device_name || 'Windows PC'}
                />
              </div>
              <span class="radar-center-name">{status?.device_name || 'Windows PC'}</span>
            </div>

            {peers.map((peer, idx, arr) => {
              const pos = computePeerRadarPosition(idx, arr.length);
              const isSelected = selectedPeerId === peer.id;
              return (
                <button
                  key={peer.id}
                  type="button"
                  class={isSelected ? 'peer-bubble selected' : 'peer-bubble'}
                  style={{
                    left: `${pos.leftPercent}%`,
                    top: `${pos.topPercent}%`,
                  }}
                  onClick={() => setSelectedPeerId(isSelected ? '' : peer.id)}
                >
                  <DeviceAvatar
                    type={peer.device_type}
                    size="peer"
                    label={peer.name}
                  />
                  <span class="peer-bubble-name">{peer.name}</span>
                  <span class="peer-bubble-model">{peer.model}</span>
                </button>
              );
            })}
          </div>

          <div class="radar-peer-type-slot">
            {selectedPeer ? (
              <div class="radar-peer-type-bar">
                <span class="radar-peer-type-label">{t(locale, 'airdropPeerTypeLabel')}</span>
                <div class="radar-peer-type-pills" role="group" aria-label={t(locale, 'airdropPeerTypeLabel')}>
                  {(
                    [
                      { id: 'iphone', label: 'iPhone' },
                      { id: 'ipad', label: 'iPad' },
                      { id: 'mac', label: 'Mac' },
                      { id: 'android', label: 'Android' },
                      { id: 'other', label: t(locale, 'airdropPeerTypeOther') },
                    ] as const
                  ).map((opt) => {
                    const active = (selectedPeer.device_type || 'other') === opt.id;
                    return (
                      <button
                        key={opt.id}
                        type="button"
                        class={active ? 'radar-peer-type-pill active' : 'radar-peer-type-pill'}
                        disabled={busyAction || !status}
                        aria-pressed={active}
                        onClick={() => void handleSetPeerDeviceType(selectedPeer, opt.id)}
                      >
                        {opt.label}
                      </button>
                    );
                  })}
                  {selectedPeer.device_type_source === 'custom' && (
                    <button
                      type="button"
                      class="radar-peer-type-pill reset"
                      disabled={busyAction || !status}
                      onClick={() => void handleSetPeerDeviceType(selectedPeer, 'auto')}
                    >
                      {t(locale, 'airdropPeerTypeAuto')}
                    </button>
                  )}
                </div>
              </div>
            ) : (
              <span class="radar-peer-type-hint">{t(locale, 'airdropPeerTypeHint')}</span>
            )}
          </div>

          <p class="radar-status-footnote">
            {selectedPeer
              ? t(locale, 'airdropRadarSelected', { name: selectedPeer.name })
              : isDiscovering
                ? t(locale, 'airdropRadarSearching')
                : t(locale, 'airdropRadarIdle')}
          </p>
        </section>

        {/* Right Panel: Dropzone + Transfer & Approval Feed */}
        <section class="airdrop-workbench-col">
          {queuedFiles.length > 0 && (
            <div class="glass-card airdrop-staged-card">
              <div class="airdrop-staged-header">
                <span class="setting-title">
                  {t(locale, 'airdropStagedBanner', { count: queuedFiles.length })}
                </span>
                <button
                  type="button"
                  class="link-btn"
                  onClick={() => void handleClearQueue()}
                >
                  {t(locale, 'airdropClearQueue')}
                </button>
              </div>
              <ul class="airdrop-staged-list">
                {queuedFiles.map((item) => (
                  <li key={item.id} class="airdrop-staged-item">
                    <Icon name="file" className="icon-xs" />
                    <span class="airdrop-staged-name">{item.name}</span>
                    <span class="airdrop-staged-size">{formatBytes(item.size)}</span>
                  </li>
                ))}
              </ul>
              <div class="airdrop-staged-actions">
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  disabled={busyAction || !status}
                  onClick={() => void handleSendStaged()}
                >
                  <Icon name="send" className="icon-xs" />
                  <span>{t(locale, 'airdropSendNowBtn')}</span>
                </button>
              </div>
            </div>
          )}

          <div
            class={
              dragActive ? 'glass-card dropzone airdrop-dropzone drag-over' : 'glass-card dropzone airdrop-dropzone'
            }
            onDragOver={(e) => {
              e.preventDefault();
              setDragActive(true);
            }}
            onDragLeave={() => setDragActive(false)}
            onDrop={handleDrop}
            onClick={() => fileInputRef.current?.click()}
          >
            <input
              ref={fileInputRef}
              type="file"
              multiple
              class="sr-only"
              onChange={(e) => {
                const input = e.target as HTMLInputElement;
                const files = Array.from(input.files || []);
                input.value = '';
                void handleUploadFiles(files);
              }}
            />
            <div class="dropzone-body">
              <div class="dropzone-emblem">
                <Icon name="upload" className="icon-lg" />
              </div>
              <p class="dropzone-title">{t(locale, 'airdropDropzoneTitle')}</p>
              <p class="dropzone-desc">{t(locale, 'airdropDropzoneDesc')}</p>
              {uploadPercent !== null && (
                <div class="upload-progress-wrap">
                  <progress class="upload-progress" max={100} value={uploadPercent} />
                  <span class="upload-progress-text">
                    {t(locale, 'airdropUploadingProgress', { percent: uploadPercent })}
                  </span>
                </div>
              )}
            </div>
          </div>

          <div class="glass-card airdrop-feed-card">
            <div class="airdrop-feed-header">
              <h2 class="panel-heading">{t(locale, 'airdropFeedTitle')}</h2>
            </div>

            {transfers.length === 0 ? (
              <p class="airdrop-feed-empty">{t(locale, 'airdropFeedEmpty')}</p>
            ) : (
              <div class="airdrop-feed-list">
                {transfers.map((tr: AirDropTransfer) => (
                  <div key={tr.id} class="airdrop-feed-item">
                    <div class="airdrop-feed-item-main">
                      <div class="airdrop-feed-item-top">
                        <span class="airdrop-feed-filename">{tr.file_name}</span>
                        <span class="status-pill status-pill-subtle">
                          {formatBytes(tr.size)}
                        </span>
                      </div>
                      <div class="airdrop-feed-item-meta">
                        <span>
                          {t(
                            locale,
                            tr.direction === 'receive'
                              ? 'airdropDirectionReceive'
                              : 'airdropDirectionSend'
                          )}{' '}
                          {tr.peer_name}
                        </span>
                        <span>·</span>
                        <span>{formatDateTime(tr.updated_at, locale)}</span>
                        <span>·</span>
                        <span class={`airdrop-tr-status airdrop-tr-${tr.status}`}>
                          {tr.status === 'pending_approval'
                            ? t(locale, 'statusPending')
                            : tr.status === 'completed'
                              ? t(locale, 'statusCompleted')
                              : tr.status === 'failed'
                                ? t(locale, 'statusFailed')
                                : tr.status === 'declined'
                                  ? t(locale, 'airdropStatusDeclined')
                                  : tr.status === 'transferring'
                                    ? t(locale, 'airdropStatusTransferring')
                                    : t(locale, 'airdropStatusQueued')}
                        </span>
                      </div>
                      {tr.error && (
                        <p class="airdrop-feed-error">{tr.error}</p>
                      )}
                    </div>

                    {tr.direction === 'receive' && tr.status === 'pending_approval' && (
                      <div class="pending-item-actions">
                        <button
                          type="button"
                          class="btn btn-primary btn-xs"
                          onClick={() => void handleReceiveDecision(tr.id, 'accept')}
                        >
                          {t(locale, 'airdropIncomingAccept')}
                        </button>
                        <button
                          type="button"
                          class="btn btn-danger-ghost btn-xs"
                          onClick={() => void handleReceiveDecision(tr.id, 'decline')}
                        >
                          {t(locale, 'airdropIncomingDecline')}
                        </button>
                      </div>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>
        </section>
      </div>
    </div>
  );
}
