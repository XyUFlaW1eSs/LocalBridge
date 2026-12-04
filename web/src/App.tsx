import type { ComponentType, JSX } from 'preact';
import { useCallback, useEffect, useMemo, useRef, useState } from 'preact/hooks';
import brandLogoUrl from './assets/logo.png';
import {
  ApiError,
  applyRuntimeSettings as apiApplyRuntimeSettings,
  discardRuntimeSettings as apiDiscardRuntimeSettings,
  fetchActiveReceiver,
  fetchActiveReceiverQR,
  fetchClipboardStatus,
  fetchReceives,
  fetchSettings,
  fetchShareQR,
  fetchShares,
  resetRuntimeSettings as apiResetRuntimeSettings,
  saveSettings as apiSaveSettings,
} from './api/client';
import { ConfirmModal } from './components/ConfirmModal';
import { Icon } from './components/Icons';
import { Toast } from './components/Toast';
import { TopResizeHandles, WindowControls } from './components/WindowControls';
import {
  closeWindow,
  createDragBarClickTracker,
  getInitialMaximized,
  isDesktopHost,
  minimizeWindow,
  shouldIgnoreDragTarget,
  startWindowDrag,
  subscribeWindowMaximized,
  toggleMaximizeWindow,
} from './utils/desktop';
import {
  loadLocale,
  loadTheme,
  saveLocale,
  saveTheme,
  t,
} from './i18n/translations';
import {
  normalizeRouteHash,
  resolveToolForHash,
  TOOL_REGISTRY,
  type ToolViewProps,
} from './registry';
import type {
  ClipboardStatusState,
  ConfirmDialogOptions,
  Locale,
  QRPayload,
  ReceiveRecord,
  ReceiverInfo,
  RouteHash,
  SettingsPayload,
  SettingsView as SettingsViewData,
  ShareItem,
  ThemeMode,
  ToastMessage,
  UploadRecord,
} from './types';

export function App() {
  const [routeHash, setRouteHash] = useState<RouteHash>(() =>
    normalizeRouteHash(window.location.hash)
  );
  const [locale, setLocale] = useState<Locale>(() => loadLocale());
  const [theme, setTheme] = useState<ThemeMode>(() => loadTheme());
  const [connectionState, setConnectionState] = useState<'connecting' | 'connected' | 'error'>(
    'connecting'
  );

  const [shares, setShares] = useState<ShareItem[]>([]);
  const [receives, setReceives] = useState<ReceiveRecord[]>([]);
  const [uploads, setUploads] = useState<UploadRecord[]>([]);
  const [settings, setSettings] = useState<SettingsViewData | null>(null);
  const [receiver, setReceiver] = useState<ReceiverInfo | null>(null);
  const [receiveQR, setReceiveQR] = useState<QRPayload | null>(null);
  const [shareQRs, setShareQRs] = useState<Record<string, QRPayload>>({});
  const [clipboardStatus, setClipboardStatus] = useState<ClipboardStatusState>({
    state: 'loading',
  });
  const [settingsBusy, setSettingsBusy] = useState(false);

  const [toast, setToast] = useState<ToastMessage | null>(null);
  const [confirmDialog, setConfirmDialog] = useState<ConfirmDialogOptions | null>(null);
  const [loadedViews, setLoadedViews] = useState<Record<string, ComponentType<ToolViewProps>>>({});
  const isDesktop = useMemo(() => isDesktopHost(), []);
  const [isMaximized, setIsMaximized] = useState<boolean>(() => getInitialMaximized());
  const dragClickTrackerRef = useRef(createDragBarClickTracker());

  const qrStampsRef = useRef<Record<string, number>>({});
  const previousBaseRef = useRef<string | undefined>(undefined);
  const receiveStateRef = useRef<{ receiver: ReceiverInfo | null; receiveQR: QRPayload | null }>({
    receiver: null,
    receiveQR: null,
  });
  const toastTimerRef = useRef<number | null>(null);
  const toastIdRef = useRef(0);
  const refreshInFlightRef = useRef<Promise<void> | null>(null);
  const refreshQueuedRef = useRef(false);
  const pollTimerRef = useRef<number | null>(null);
  const sseRefreshTimerRef = useRef<number | null>(null);
  const lastFocusRefreshRef = useRef(0);
  const routeHashRef = useRef<RouteHash>(routeHash);
  const uploadsRef = useRef<UploadRecord[]>(uploads);
  const settingsBusyRef = useRef(settingsBusy);

  routeHashRef.current = routeHash;
  uploadsRef.current = uploads;
  settingsBusyRef.current = settingsBusy;
  receiveStateRef.current = { receiver, receiveQR };

  // Apply theme & document lang
  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
    saveTheme(theme);
  }, [theme]);

  useEffect(() => {
    document.documentElement.lang = locale;
    saveLocale(locale);
  }, [locale]);

  useEffect(() => {
    if (!isDesktop) return;
    return subscribeWindowMaximized(setIsMaximized);
  }, [isDesktop]);

  const handleMinimizeWindow = useCallback(() => {
    minimizeWindow();
  }, []);

  const handleToggleMaximize = useCallback(() => {
    void toggleMaximizeWindow().then((maximized) => {
      setIsMaximized(maximized);
    });
  }, []);

  const handleCloseWindow = useCallback(() => {
    closeWindow();
  }, []);

  const handleDragMouseDown = useCallback(
    (e: JSX.TargetedMouseEvent<HTMLElement>) => {
      if (!isDesktop || shouldIgnoreDragTarget(e.target)) {
        return;
      }
      const action = dragClickTrackerRef.current.handleMouseDown({
        button: e.button,
        screenX: e.screenX,
        screenY: e.screenY,
      });
      if (action === 'ignore') {
        return;
      }
      e.preventDefault();
      if (action === 'toggle-maximize') {
        handleToggleMaximize();
      } else {
        startWindowDrag();
      }
    },
    [isDesktop, handleToggleMaximize]
  );

  const notify = useCallback(
    (text: string, tone: 'info' | 'success' | 'error' = 'info') => {
      if (toastTimerRef.current !== null) {
        window.clearTimeout(toastTimerRef.current);
      }
      toastIdRef.current += 1;
      setToast({ id: toastIdRef.current, text, tone });
      toastTimerRef.current = window.setTimeout(() => {
        setToast(null);
        toastTimerRef.current = null;
      }, 4800);
    },
    []
  );

  const dismissToast = useCallback(() => {
    if (toastTimerRef.current !== null) {
      window.clearTimeout(toastTimerRef.current);
      toastTimerRef.current = null;
    }
    setToast(null);
  }, []);

  const getQrStamp = useCallback((url: string): number => {
    if (!url) return 0;
    if (!qrStampsRef.current[url]) {
      qrStampsRef.current[url] = Date.now();
    }
    return qrStampsRef.current[url];
  }, []);

  const loadReceiveEntry = useCallback(async () => {
    const nextReceiver = await fetchActiveReceiver();
    if (!nextReceiver.url) {
      setReceiver(nextReceiver);
      setReceiveQR(null);
      return;
    }

    const prev = receiveStateRef.current;
    let nextQR = prev.receiveQR;
    if (
      !prev.receiver ||
      prev.receiver.id !== nextReceiver.id ||
      prev.receiver.url !== nextReceiver.url
    ) {
      nextQR = null;
    }
    setReceiver(nextReceiver);
    if (!nextQR || nextQR.url !== nextReceiver.url) {
      try {
        nextQR = await fetchActiveReceiverQR();
      } catch (err) {
        if (err instanceof ApiError && (err.status === 404 || err.status === 503)) {
          nextQR = null;
        } else {
          throw err;
        }
      }
    }
    setReceiveQR(nextQR);
  }, []);

  const schedulePollRef = useRef<() => void>(() => {});

  const refreshAll = useCallback(async () => {
    if (refreshInFlightRef.current) {
      refreshQueuedRef.current = true;
      return refreshInFlightRef.current;
    }

    const task = (async () => {
      try {
        const [sharesRes, receivesRes, settingsRes] = await Promise.all([
          fetchShares(),
          fetchReceives(),
          fetchSettings(),
          loadReceiveEntry(),
        ]);

        const prevBase = previousBaseRef.current;
        const nextBase = settingsRes.lan_base_url;
        previousBaseRef.current = nextBase;

        setShares(sharesRes.shares || []);
        setReceives(receivesRes.receives || []);
        setUploads(receivesRes.uploads || []);
        if (!settingsBusyRef.current) {
          setSettings(settingsRes);
        }

        if (prevBase !== undefined && prevBase !== nextBase) {
          setShareQRs({});
          qrStampsRef.current = {};
        }

        setConnectionState('connected');
      } catch (err) {
        setConnectionState('error');
        notify(err instanceof Error ? err.message : String(err), 'error');
      } finally {
        refreshInFlightRef.current = null;
        schedulePollRef.current();
      }
    })();

    refreshInFlightRef.current = task;
    await task;
    if (refreshQueuedRef.current) {
      refreshQueuedRef.current = false;
      return refreshAll();
    }
  }, [loadReceiveEntry, notify]);

  const schedulePoll = useCallback(() => {
    if (pollTimerRef.current !== null) {
      window.clearTimeout(pollTimerRef.current);
    }
    const fast =
      routeHashRef.current === 'receives' ||
      uploadsRef.current.some((u) => u.status === 'active' || u.status === 'pending');
    const delay = fast ? 2000 : 15000;
    pollTimerRef.current = window.setTimeout(() => {
      pollTimerRef.current = null;
      if (!refreshInFlightRef.current) {
        void refreshAll();
      } else {
        schedulePoll();
      }
    }, delay);
  }, [refreshAll]);

  schedulePollRef.current = schedulePoll;

  const refreshClipboardStatus = useCallback(async () => {
    try {
      const data = await fetchClipboardStatus();
      setClipboardStatus({ state: 'ready', data });
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        setClipboardStatus({ state: 'unauthorized', error: err.message });
      } else {
        setClipboardStatus({
          state: 'unavailable',
          error: err instanceof Error ? err.message : String(err),
        });
      }
    }
  }, []);

  // SSE + focus + visibilitychange + initial refresh
  useEffect(() => {
    let eventSource: EventSource | null = null;
    let sseHasOpened = false;

    const scheduleSSERefresh = () => {
      if (sseRefreshTimerRef.current !== null) return;
      sseRefreshTimerRef.current = window.setTimeout(() => {
        sseRefreshTimerRef.current = null;
        void refreshAll();
      }, 250);
    };

    if (typeof EventSource !== 'undefined') {
      eventSource = new EventSource('/api/v1/files/events');
      eventSource.addEventListener('receives', scheduleSSERefresh);
      eventSource.onmessage = scheduleSSERefresh;
      eventSource.onopen = () => {
        if (sseHasOpened) {
          scheduleSSERefresh();
        } else {
          sseHasOpened = true;
        }
      };
    }

    const triggerFocusRefresh = () => {
      const now = Date.now();
      if (now - lastFocusRefreshRef.current < 1000) return;
      lastFocusRefreshRef.current = now;
      void refreshAll();
    };

    const onVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        lastFocusRefreshRef.current = Date.now();
        void refreshAll();
      }
    };

    window.addEventListener('focus', triggerFocusRefresh);
    document.addEventListener('visibilitychange', onVisibilityChange);

    void refreshAll();

    return () => {
      if (eventSource) {
        eventSource.close();
      }
      if (pollTimerRef.current !== null) {
        window.clearTimeout(pollTimerRef.current);
      }
      if (sseRefreshTimerRef.current !== null) {
        window.clearTimeout(sseRefreshTimerRef.current);
      }
      window.removeEventListener('focus', triggerFocusRefresh);
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, [refreshAll]);

  // Hash routing synchronization
  useEffect(() => {
    const onHashChange = () => {
      const next = normalizeRouteHash(window.location.hash);
      setRouteHash(next);
    };
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
  }, []);

  const navigate = useCallback(
    (target: RouteHash) => {
      setRouteHash(target);
      const nextHash = `#${target}`;
      if (window.location.hash !== nextHash && window.history?.replaceState) {
        window.history.replaceState(null, '', nextHash);
      }
      if (target === 'receives') {
        void refreshAll();
      } else if (target === 'clipboard') {
        void refreshClipboardStatus();
      }
      schedulePoll();
    },
    [refreshAll, refreshClipboardStatus, schedulePoll]
  );

  // Active tool & lazy module loading
  const activeTool = useMemo(() => resolveToolForHash(routeHash), [routeHash]);
  const ActiveComponent = loadedViews[activeTool.id] ?? null;

  useEffect(() => {
    if (loadedViews[activeTool.id]) return;
    let cancelled = false;
    void activeTool.load().then((mod) => {
      if (cancelled) return;
      setLoadedViews((prev) => ({ ...prev, [activeTool.id]: mod.default }));
    });
    return () => {
      cancelled = true;
    };
  }, [activeTool, loadedViews]);

  const ensureShareQR = useCallback(
    async (shareId: string): Promise<QRPayload | null> => {
      try {
        const qr = await fetchShareQR(shareId);
        setShareQRs((prev) => ({ ...prev, [shareId]: qr }));
        return qr;
      } catch (err) {
        notify(err instanceof Error ? err.message : String(err), 'error');
        return null;
      }
    },
    [notify]
  );

  const onShareCreated = useCallback(async (created: ShareItem) => {
    setShares((prev) => [created, ...prev.filter((item) => item.id !== created.id)]);
    try {
      const qr = await fetchShareQR(created.id);
      setShareQRs((prev) => ({ ...prev, [created.id]: qr }));
    } catch {
      // LAN address may not be configured yet
    }
  }, []);

  const onShareDeleted = useCallback((shareId: string) => {
    setShares((prev) => prev.filter((item) => item.id !== shareId));
    setShareQRs((prev) => {
      const next = { ...prev };
      delete next[shareId];
      return next;
    });
  }, []);

  const onSharesCleared = useCallback(() => {
    setShares([]);
    setShareQRs({});
  }, []);

  const onReceivesCleared = useCallback(() => {
    setReceives([]);
    setUploads([]);
  }, []);

  const applyUpdatedSettings = useCallback(
    async (updated: SettingsViewData, message: string) => {
      const prevBase = previousBaseRef.current;
      previousBaseRef.current = updated.lan_base_url;
      setSettings(updated);
      if (prevBase !== updated.lan_base_url) {
        setShareQRs({});
        qrStampsRef.current = {};
        try {
          await loadReceiveEntry();
        } catch {
          // Non-fatal
        }
      }
      notify(message, 'success');
    },
    [loadReceiveEntry, notify]
  );

  const onApplyRuntimeSettings = useCallback(
    async (payload: SettingsPayload) => {
      if (settingsBusy) return;
      setSettingsBusy(true);
      try {
        const updated = await apiApplyRuntimeSettings(payload);
        await applyUpdatedSettings(
          updated,
          t(locale, updated.has_unsaved_changes ? 'settingsAppliedUnsaved' : 'settingsAppliedSynced')
        );
      } catch (err) {
        notify(err instanceof Error ? err.message : String(err), 'error');
      } finally {
        setSettingsBusy(false);
      }
    },
    [settingsBusy, applyUpdatedSettings, locale, notify]
  );

  const onSaveSettings = useCallback(
    async (payload: SettingsPayload) => {
      if (settingsBusy) return;
      setSettingsBusy(true);
      try {
        const updated = await apiSaveSettings(payload);
        await applyUpdatedSettings(updated, t(locale, 'settingsSaved'));
      } catch (err) {
        notify(err instanceof Error ? err.message : String(err), 'error');
      } finally {
        setSettingsBusy(false);
      }
    },
    [settingsBusy, applyUpdatedSettings, locale, notify]
  );

  const onDiscardSettings = useCallback(async () => {
    if (settingsBusy) return;
    setSettingsBusy(true);
    try {
      const updated = await apiDiscardRuntimeSettings();
      await applyUpdatedSettings(updated, t(locale, 'settingsDiscarded'));
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setSettingsBusy(false);
    }
  }, [settingsBusy, applyUpdatedSettings, locale, notify]);

  const onResetSettings = useCallback(async () => {
    if (settingsBusy) return;
    setSettingsBusy(true);
    try {
      const updated = await apiResetRuntimeSettings();
      await applyUpdatedSettings(updated, t(locale, 'settingsResetApplied'));
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setSettingsBusy(false);
    }
  }, [settingsBusy, applyUpdatedSettings, locale, notify]);

  const badgeContext = useMemo(
    () => ({
      pendingApprovals: uploads.filter((u) => u.status === 'pending').length,
      activeTransfers: uploads.filter((u) => u.status === 'active').length,
      hasUnsavedSettings: Boolean(settings?.has_unsaved_changes),
    }),
    [uploads, settings]
  );

  const toggleLocale = () => {
    setLocale((prev) => (prev === 'zh-CN' ? 'en' : 'zh-CN'));
  };

  const lanAddressShort = settings?.effective_lan_address || settings?.lan_base_url || '';
  const hasSubViews = Boolean(activeTool.subViews && activeTool.subViews.length > 0);
  const canvasClass = isDesktop
    ? isMaximized
      ? 'app-canvas app-canvas-desktop app-canvas-maximized'
      : 'app-canvas app-canvas-desktop'
    : 'app-canvas';

  return (
    <div class={canvasClass}>
      {isDesktop && <TopResizeHandles isMaximized={isMaximized} />}
      {isDesktop && (
        <div
          class="desktop-top-drag-band"
          aria-hidden="true"
          onMouseDown={handleDragMouseDown}
        />
      )}

      <div class="ambient-backdrop" aria-hidden="true">
        <div class="ambient-orb ambient-orb-a" />
        <div class="ambient-orb ambient-orb-b" />
      </div>

      <div class="app-shell">
        <aside class="sidebar-island glass-island" aria-label={t(locale, 'navLabel')}>
          <div class="sidebar-top">
            <div
              class={isDesktop ? 'brand-lockup brand-lockup-drag' : 'brand-lockup'}
              onMouseDown={isDesktop ? handleDragMouseDown : undefined}
            >
              <div class="brand-emblem">
                <img
                  class="brand-logo-img"
                  src={brandLogoUrl}
                  alt=""
                  aria-hidden="true"
                  width={38}
                  height={38}
                  draggable={false}
                />
              </div>
              <div class="brand-text">
                <span class="brand-name">{t(locale, 'appTitle')}</span>
                <span class="brand-sub">{t(locale, 'appSubtitle')}</span>
              </div>
            </div>

            <nav class="tool-nav" aria-label={t(locale, 'navLabel')}>
              {TOOL_REGISTRY.map((tool) => {
                const isActive = tool.id === activeTool.id;
                const badge = tool.badgeCount ? tool.badgeCount(badgeContext) : 0;
                return (
                  <button
                    key={tool.id}
                    type="button"
                    class={isActive ? 'tool-nav-item active' : 'tool-nav-item'}
                    aria-current={isActive ? 'page' : undefined}
                    onClick={() => navigate(tool.defaultHash)}
                  >
                    <span class="tool-nav-icon">
                      <Icon name={tool.icon} />
                    </span>
                    <span class="tool-nav-label">{t(locale, tool.labelKey)}</span>
                    {badge > 0 && (
                      <span class="nav-badge" aria-label={`${badge}`}>
                        {badge}
                      </span>
                    )}
                  </button>
                );
              })}
            </nav>
          </div>

          <div class="sidebar-dock">
            <div
              id="connection"
              class={
                connectionState === 'error'
                  ? 'dock-status dock-status-error'
                  : 'dock-status'
              }
            >
              <span
                class={
                  connectionState === 'error'
                    ? 'status-dot status-dot-error'
                    : connectionState === 'connected'
                      ? 'status-dot status-dot-ok'
                      : 'status-dot'
                }
              />
              <div class="dock-status-copy">
                <span class="dock-status-title">
                  {connectionState === 'error'
                    ? t(locale, 'connectionOffline')
                    : connectionState === 'connected'
                      ? t(locale, 'connectionConnected')
                      : t(locale, 'connectionConnecting')}
                </span>
                <span class="dock-status-sub" title={lanAddressShort || t(locale, 'lanLocalOnly')}>
                  {lanAddressShort || t(locale, 'lanLocalOnly')}
                </span>
              </div>
            </div>

            <div class="dock-controls">
              <div
                class="theme-switcher"
                role="group"
                aria-label={t(locale, 'themeLabel')}
              >
                {(
                  [
                    ['light', 'sun', 'themeLight'],
                    ['system', 'monitor', 'themeSystem'],
                    ['dark', 'moon', 'themeDark'],
                  ] as const
                ).map(([mode, icon, labelKey]) => (
                  <button
                    key={mode}
                    type="button"
                    class={theme === mode ? 'theme-btn active' : 'theme-btn'}
                    aria-pressed={theme === mode}
                    aria-label={t(locale, labelKey)}
                    title={t(locale, labelKey)}
                    onClick={() => setTheme(mode)}
                  >
                    <Icon name={icon} className="icon-xs" />
                  </button>
                ))}
              </div>

              <button
                type="button"
                class="lang-btn"
                aria-label={t(locale, 'langSwitchAria')}
                title={t(locale, 'langLabel')}
                onClick={toggleLocale}
              >
                <Icon name="globe" className="icon-xs" />
                <span>{t(locale, 'langSwitchTo')}</span>
              </button>
            </div>

            <p class="sidebar-footnote">{t(locale, 'sidebarFootnote')}</p>
          </div>
        </aside>

        <main class="main-stage">
          {(isDesktop || hasSubViews) && (
            <div
              class={
                isDesktop
                  ? hasSubViews
                    ? 'stage-topbar stage-topbar-desktop'
                    : 'stage-topbar stage-topbar-desktop stage-topbar-no-subnav'
                  : 'stage-topbar'
              }
              onMouseDown={isDesktop ? handleDragMouseDown : undefined}
            >
              {isDesktop && <div class="stage-topbar-spacer" aria-hidden="true" />}

              <div class="stage-topbar-center">
                {hasSubViews && activeTool.subViews && (
                  <nav
                    class="subnav-pill glass-pill"
                    aria-label={t(locale, 'subNavLabel')}
                    data-no-drag="true"
                  >
                    {activeTool.subViews.map((sub) => {
                      const active = routeHash === sub.routeHash;
                      const count = sub.badgeCount ? sub.badgeCount(badgeContext) : 0;
                      return (
                        <button
                          key={sub.id}
                          type="button"
                          class={active ? 'subnav-item active' : 'subnav-item'}
                          data-view={sub.routeHash}
                          aria-current={active ? 'page' : undefined}
                          onClick={() => navigate(sub.routeHash)}
                        >
                          <span>{t(locale, sub.labelKey)}</span>
                          {count > 0 && <span class="subnav-badge">{count}</span>}
                        </button>
                      );
                    })}
                  </nav>
                )}
              </div>

              {isDesktop && (
                <div class="stage-topbar-right">
                  <WindowControls
                    isMaximized={isMaximized}
                    locale={locale}
                    onMinimize={handleMinimizeWindow}
                    onToggleMaximize={handleToggleMaximize}
                    onClose={handleCloseWindow}
                  />
                </div>
              )}
            </div>
          )}

          <div class="stage-content">
            {ActiveComponent ? (
              <ActiveComponent
                routeHash={routeHash}
                locale={locale}
                shares={shares}
                receives={receives}
                uploads={uploads}
                settings={settings}
                receiver={receiver}
                receiveQR={receiveQR}
                shareQRs={shareQRs}
                clipboardStatus={clipboardStatus}
                getQrStamp={getQrStamp}
                notify={notify}
                openConfirm={setConfirmDialog}
                refreshAll={refreshAll}
                refreshClipboardStatus={refreshClipboardStatus}
                ensureShareQR={ensureShareQR}
                onShareCreated={onShareCreated}
                onShareDeleted={onShareDeleted}
                onSharesCleared={onSharesCleared}
                onReceivesCleared={onReceivesCleared}
                onApplyRuntimeSettings={onApplyRuntimeSettings}
                onSaveSettings={onSaveSettings}
                onDiscardSettings={onDiscardSettings}
                onResetSettings={onResetSettings}
                settingsBusy={settingsBusy}
                onNavigate={navigate}
              />
            ) : (
              <div class="loading-stage glass-card">{t(locale, 'loadingModule')}</div>
            )}
          </div>
        </main>
      </div>

      <Toast toast={toast} locale={locale} onDismiss={dismissToast} />
      <ConfirmModal
        dialog={confirmDialog}
        locale={locale}
        onClose={() => setConfirmDialog(null)}
      />
    </div>
  );
}
