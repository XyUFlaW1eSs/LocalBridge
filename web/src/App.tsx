import type { ComponentType, JSX } from 'preact';
import { useCallback, useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { fetchBrand, fetchPlugins, fetchReceives, fetchSettings } from './api/client';
import brandLogoUrl from './assets/logo.png';
import { ConfirmModal } from './components/ConfirmModal';
import { Icon } from './components/Icons';
import { Toast } from './components/Toast';
import { ViewErrorBoundary } from './components/ViewErrorBoundary';
import { TopResizeHandles, WindowControls } from './components/WindowControls';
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
  type ToolBadgeContext,
  type ToolViewProps,
} from './registry';
import type {
  ConfirmDialogOptions,
  ConnectionState,
  Locale,
  PluginItem,
  RouteHash,
  SettingsView as SettingsViewData,
  ThemeMode,
  ToastMessage,
} from './types';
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

export function App() {
  const [routeHash, setRouteHash] = useState<RouteHash>(() =>
    normalizeRouteHash(window.location.hash)
  );
  const [locale, setLocale] = useState<Locale>(() => loadLocale());
  const [theme, setTheme] = useState<ThemeMode>(() => loadTheme());
  const [connectionState, setConnectionState] = useState<ConnectionState>('connecting');
  const [brandName, setBrandName] = useState<string>('PrismDock');
  const [lanBaseURL, setLanBaseURL] = useState('');
  const [lanDisplayAddress, setLanDisplayAddress] = useState('');
  const [settingsRevision, setSettingsRevision] = useState(0);
  const [badgeContext, setBadgeContext] = useState<ToolBadgeContext>({
    pendingApprovals: 0,
    activeTransfers: 0,
    hasUnsavedSettings: false,
    airdropEnabled: false,
    airdropPendingReceives: 0,
    procbridgeEnabled: false,
    procbridgeActiveConns: 0,
  });

  const [toast, setToast] = useState<ToastMessage | null>(null);
  const [confirmDialog, setConfirmDialog] = useState<ConfirmDialogOptions | null>(null);
  const [loadedViews, setLoadedViews] = useState<Record<string, ComponentType<ToolViewProps>>>({});
  const isDesktop = useMemo(() => isDesktopHost(), []);
  const [isMaximized, setIsMaximized] = useState<boolean>(() => getInitialMaximized());

  const dragClickTrackerRef = useRef(createDragBarClickTracker());
  const toastTimerRef = useRef<number | null>(null);
  const toastIdRef = useRef(0);
  const viewSyncedUploadsRef = useRef(false);
  const viewSyncedSettingsRef = useRef(false);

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
    document.title = brandName;
  }, [brandName]);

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

  const handleBadgeChange = useCallback((patch: Partial<ToolBadgeContext>) => {
    if (patch.pendingApprovals !== undefined || patch.activeTransfers !== undefined) {
      viewSyncedUploadsRef.current = true;
    }
    if (patch.hasUnsavedSettings !== undefined) {
      viewSyncedSettingsRef.current = true;
    }
    setBadgeContext((prev) => {
      const next: ToolBadgeContext = { ...prev, ...patch };
      if (
        next.pendingApprovals === prev.pendingApprovals &&
        next.activeTransfers === prev.activeTransfers &&
        next.hasUnsavedSettings === prev.hasUnsavedSettings &&
        next.airdropEnabled === prev.airdropEnabled &&
        next.airdropPendingReceives === prev.airdropPendingReceives &&
        next.procbridgeEnabled === prev.procbridgeEnabled &&
        next.procbridgeActiveConns === prev.procbridgeActiveConns
      ) {
        return prev;
      }
      return next;
    });
  }, []);

  const handlePluginsSynced = useCallback((syncedPlugins: PluginItem[]) => {
    const airdropPlugin = syncedPlugins.find((p) => p.id === 'airdrop');
    const pbPlugin = syncedPlugins.find((p) => p.id === 'procbridge');
    const nextAirDrop = Boolean(airdropPlugin?.enabled);
    const nextPB = Boolean(pbPlugin?.enabled);
    setBadgeContext((prev) => {
      if (prev.airdropEnabled === nextAirDrop && prev.procbridgeEnabled === nextPB) {
        return prev;
      }
      return { ...prev, airdropEnabled: nextAirDrop, procbridgeEnabled: nextPB };
    });
  }, []);

  const handleSettingsSynced = useCallback((synced: SettingsViewData) => {
    viewSyncedSettingsRef.current = true;
    setLanBaseURL(synced.lan_base_url || '');
    setLanDisplayAddress(synced.effective_lan_address || synced.lan_base_url || '');
    setBadgeContext((prev) => {
      const hasUnsaved = Boolean(synced.has_unsaved_changes);
      if (prev.hasUnsavedSettings === hasUnsaved) {
        return prev;
      }
      return { ...prev, hasUnsavedSettings: hasUnsaved };
    });
    setSettingsRevision((prev) => prev + 1);
  }, []);

  // Lightweight first-paint shell bootstrap so badges, LAN address, and connection status
  // are available immediately regardless of which view is active.
  useEffect(() => {
    let cancelled = false;
    const bootstrap = async () => {
      try {
        void fetchBrand()
          .then((b) => {
            if (!cancelled && b?.app_name) {
              setBrandName(b.app_name);
            }
          })
          .catch(() => {
            // Keep default brand name when endpoint is unavailable in tests.
          });
        const [settingsRes, receivesRes, pluginsRes] = await Promise.all([
          fetchSettings(),
          fetchReceives(),
          fetchPlugins(),
        ]);
        if (cancelled) return;

        if (!viewSyncedSettingsRef.current) {
          setLanBaseURL(settingsRes.lan_base_url || '');
          setLanDisplayAddress(
            settingsRes.effective_lan_address || settingsRes.lan_base_url || ''
          );
        }

        const airdropPlugin = (pluginsRes.plugins || []).find((p) => p.id === 'airdrop');
        const pbPlugin = (pluginsRes.plugins || []).find((p) => p.id === 'procbridge');
        const uploads = receivesRes.uploads || [];
        setBadgeContext((prev) => ({
          pendingApprovals: viewSyncedUploadsRef.current
            ? prev.pendingApprovals
            : uploads.filter((u) => u.status === 'pending').length,
          activeTransfers: viewSyncedUploadsRef.current
            ? prev.activeTransfers
            : uploads.filter((u) => u.status === 'active').length,
          hasUnsavedSettings: viewSyncedSettingsRef.current
            ? prev.hasUnsavedSettings
            : Boolean(settingsRes.has_unsaved_changes),
          airdropEnabled: Boolean(airdropPlugin?.enabled),
          airdropPendingReceives: prev.airdropPendingReceives,
          procbridgeEnabled: Boolean(pbPlugin?.enabled),
          procbridgeActiveConns: prev.procbridgeActiveConns,
        }));
        setConnectionState('connected');
      } catch (err) {
        if (cancelled) return;
        setConnectionState('error');
        notify(err instanceof Error ? err.message : String(err), 'error');
      }
    };

    void bootstrap();
    return () => {
      cancelled = true;
    };
  }, [notify]);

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
      if (target === 'airdrop' && !badgeContext.airdropEnabled) {
        notify(t(locale, 'subAirDropDisabledHint'), 'info');
        return;
      }
      setRouteHash(target);
      const nextHash = `#${target}`;
      if (window.location.hash !== nextHash && window.history?.replaceState) {
        window.history.replaceState(null, '', nextHash);
      }
    },
    [badgeContext.airdropEnabled, locale, notify]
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

  const toggleLocale = () => {
    setLocale((prev) => (prev === 'zh-CN' ? 'en' : 'zh-CN'));
  };

  const lanAddressShort = lanDisplayAddress || lanBaseURL;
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
                <span class="brand-name">{brandName || t(locale, 'appTitle')}</span>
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
                      const isDisabled = Boolean(sub.disabled && sub.disabled(badgeContext));
                      const count = sub.badgeCount ? sub.badgeCount(badgeContext) : 0;
                      return (
                        <button
                          key={sub.id}
                          type="button"
                          disabled={isDisabled}
                          aria-disabled={isDisabled}
                          title={isDisabled ? t(locale, 'subAirDropDisabledHint') : undefined}
                          class={
                            isDisabled
                              ? 'subnav-item subnav-item-disabled'
                              : active
                                ? 'subnav-item active'
                                : 'subnav-item'
                          }
                          data-view={sub.routeHash}
                          aria-current={active ? 'page' : undefined}
                          onClick={() => {
                            if (!isDisabled) {
                              navigate(sub.routeHash);
                            }
                          }}
                        >
                          <span>{t(locale, sub.labelKey)}</span>
                          {count > 0 && !isDisabled && <span class="subnav-badge">{count}</span>}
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
            <ViewErrorBoundary resetKey={`${activeTool.id}:${routeHash}`} locale={locale}>
              {ActiveComponent ? (
                <ActiveComponent
                  key={activeTool.id}
                  routeHash={routeHash}
                  locale={locale}
                  lanBaseURL={lanBaseURL}
                  settingsRevision={settingsRevision}
                  airdropEnabled={badgeContext.airdropEnabled}
                  notify={notify}
                  openConfirm={setConfirmDialog}
                  onNavigate={navigate}
                  onBadgeChange={handleBadgeChange}
                  onConnectionChange={setConnectionState}
                  onSettingsSynced={handleSettingsSynced}
                  onPluginsSynced={handlePluginsSynced}
                />
              ) : (
                <div class="loading-stage glass-card">{t(locale, 'loadingModule')}</div>
              )}
            </ViewErrorBoundary>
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
