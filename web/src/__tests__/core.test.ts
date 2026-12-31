import { describe, expect, it } from 'vitest';
import {
  loadLocale,
  loadTheme,
  saveLocale,
  saveTheme,
  t,
} from '../i18n/translations';
import {
  normalizeRouteHash,
  resolveToolForHash,
  TOOL_REGISTRY,
  type ToolBadgeContext,
  type ToolViewProps,
} from '../registry';
import {
  buildSettingsPayload,
  TRAY_MEMORY_MODE_OPTIONS,
} from '../views/SettingsView';
import {
  buildAirDropPluginConfigPayload,
  buildGenericConfigDraft,
  buildGenericConfigPayload,
  categoryLabel,
  collectMarketplaceCategories,
  filterMarketplaceEntries,
  isValidHttpsUrl,
  mergeMarketplaceEntries,
  normalizeMarketSettings,
  reorderPluginIds,
  resolveCatalogReleaseUrl,
} from '../views/PluginsView';
import {
  isRuntimeActionActive,
  isSafeHttpUrl,
  normalizeRuntimeStatus,
  runtimeSourceLabelKey,
  runtimeStateBadgeInfo,
  runtimeVariantBadgeInfo,
} from '../components/PluginRuntimeSection';
import { computePeerRadarPosition } from '../views/AirDropView';
import { normalizeAirDropDeviceType } from '../components/DeviceAvatar';
import {
  formatIdentityCapsuleLabel,
  isAppleIdentityReady,
} from '../components/AirDropIdentityPopover';
import {
  consumePendingPluginModal,
  requestOpenPluginModal,
} from '../utils/pluginModal';
import {
  formatWiFiError,
  isWiFiNetworkSecured,
  sortWiFiNetworks,
  wifiBandLabel,
  wifiSignalBars,
} from '../components/AirDropWiFiPopover';
import {
  formatBytes,
  groupReceiveSessions,
  sharePrimaryTitle,
  statusLabelKey,
} from '../utils/format';
import {
  createDragBarClickTracker,
  getInitialMaximized,
  isDesktopHost,
  shouldIgnoreDragTarget,
} from '../utils/desktop';
import {
  DEFAULT_TRAY_MEMORY_MODE,
  normalizeTrayMemoryMode,
  type ReceiveRecord,
  type SettingsView as SettingsViewData,
  type ShareItem,
  type UploadRecord,
} from '../types';

describe('i18n translations and persistence', () => {
  it('provides bilingual translations and parameter interpolation', () => {
    expect(t('zh-CN', 'subReceives')).toBe('接收记录');
    expect(t('en', 'subReceives')).toBe('Receives');
    expect(t('zh-CN', 'fileCount', { count: 3 })).toBe('3 个文件');
    expect(t('en', 'fileCount', { count: 3 })).toBe('3 files');
  });

  it('preserves required settings and receive terminology', () => {
    expect(t('zh-CN', 'settingSendSoundDesc')).toContain('其他设备完整下载文件后播放提示音');
    expect(t('zh-CN', 'receivesClearedNotice')).toBe('接收记录已清除（本地文件已保留）');
    const resetDesc = t('zh-CN', 'settingsResetModalDesc');
    expect(resetDesc).toContain('关闭开机自启');
    expect(resetDesc).toContain('Explorer 集成');
    expect(resetDesc).toContain('恢复其他默认项');
  });

  it('persists locale and theme safely via memory fallback in non-DOM runtimes', () => {
    saveLocale('en');
    expect(loadLocale()).toBe('en');
    saveLocale('zh-CN');
    expect(loadLocale()).toBe('zh-CN');

    saveTheme('dark');
    expect(loadTheme()).toBe('dark');
    saveTheme('light');
    expect(loadTheme()).toBe('light');
    saveTheme('system');
    expect(loadTheme()).toBe('system');
  });
});

describe('format utilities and session grouping', () => {
  it('formats byte sizes into human-readable units', () => {
    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(2048)).toBe('2.0 KB');
    expect(formatBytes(5 * 1024 * 1024)).toBe('5.0 MB');
    expect(formatBytes(2.5 * 1024 * 1024 * 1024)).toBe('2.50 GB');
  });

  it('renders filename-first share titles with extra count', () => {
    const share: ShareItem = {
      id: 's1',
      status: 'active',
      created_at: '2026-01-01T00:00:00Z',
      expires_at: '2026-01-01T01:00:00Z',
      files: [
        { id: 'f1', name: 'report.pdf', size: 1024, mime_type: 'application/pdf', sha256: 'abc' },
        { id: 'f2', name: 'photo.jpg', size: 2048, mime_type: 'image/jpeg', sha256: 'def' },
      ],
    };
    expect(sharePrimaryTitle(share)).toEqual({ primary: 'report.pdf', extraCount: 1 });
  });

  it('groups receives and uploads by session_id and deduplicates completed uploads', () => {
    const receives: ReceiveRecord[] = [
      {
        id: 'r1',
        upload_id: 'u1',
        session_id: 'sess-1',
        name: 'done.zip',
        size: 1000,
        sha256: 'aaa',
        created_at: '2026-01-01T01:00:00Z',
        completed_at: '2026-01-01T01:05:00Z',
      },
    ];
    const uploads: UploadRecord[] = [
      {
        id: 'u1',
        receiver_id: 'rx1',
        session_id: 'sess-1',
        name: 'done.zip',
        size: 1000,
        received_bytes: 1000,
        status: 'completed',
        created_at: '2026-01-01T01:00:00Z',
        updated_at: '2026-01-01T01:05:00Z',
      },
      {
        id: 'u2',
        receiver_id: 'rx1',
        session_id: 'sess-1',
        name: 'pending.mp4',
        size: 4000,
        received_bytes: 0,
        status: 'pending',
        created_at: '2026-01-01T01:06:00Z',
        updated_at: '2026-01-01T01:06:00Z',
      },
      {
        id: 'u3',
        receiver_id: 'rx1',
        session_id: 'sess-2',
        name: 'older.txt',
        size: 100,
        received_bytes: 50,
        status: 'active',
        created_at: '2026-01-01T00:10:00Z',
        updated_at: '2026-01-01T00:10:00Z',
      },
    ];

    const groups = groupReceiveSessions(receives, uploads);
    expect(groups).toHaveLength(2);
    expect(groups[0].id).toBe('sess-1');
    expect(groups[0].totalCount).toBe(2);
    expect(groups[0].uploads.map((u) => u.id)).toEqual(['u2']);
    expect(groups[0].receives.map((r) => r.id)).toEqual(['r1']);
    expect(groups[0].status).toBe('mixed');
    expect(groups[0].totalSize).toBe(5000);
    expect(groups[1].id).toBe('sess-2');
    expect(groups[1].status).toBe('active');
  });

  it('maps status labels cleanly', () => {
    expect(statusLabelKey('active', 'share')).toBe('statusActiveShare');
    expect(statusLabelKey('active', 'upload')).toBe('statusActiveUpload');
    expect(statusLabelKey('pending', 'upload')).toBe('statusPending');
  });
});

describe('tool module registry and hash routing', () => {
  it('registers only real working modules', () => {
    expect(TOOL_REGISTRY.map((mod) => mod.id)).toEqual([
      'file-transfer',
      'clipboard',
      'procbridge',
      'plugins',
      'settings',
    ]);
  });

  it('normalizes legacy and new hash routes cleanly', () => {
    expect(normalizeRouteHash('#shares')).toBe('shares');
    expect(normalizeRouteHash('#receives')).toBe('receives');
    expect(normalizeRouteHash('#airdrop')).toBe('airdrop');
    expect(normalizeRouteHash('#clipboard')).toBe('clipboard');
    expect(normalizeRouteHash('#plugins')).toBe('plugins');
    expect(normalizeRouteHash('#settings')).toBe('settings');
    expect(normalizeRouteHash('#/receives')).toBe('receives');
    expect(normalizeRouteHash('#unknown')).toBe('shares');
    expect(normalizeRouteHash('')).toBe('shares');
  });

  it('resolves routes to their owning tool module', () => {
    expect(resolveToolForHash('shares').id).toBe('file-transfer');
    expect(resolveToolForHash('receives').id).toBe('file-transfer');
    expect(resolveToolForHash('airdrop').id).toBe('file-transfer');
    expect(resolveToolForHash('clipboard').id).toBe('clipboard');
    expect(resolveToolForHash('plugins').id).toBe('plugins');
    expect(resolveToolForHash('settings').id).toBe('settings');
  });

  it('computes navigation and sub-view badges and AirDrop disabled state from ToolBadgeContext', () => {
    const fileTool = resolveToolForHash('shares');
    const clipboardTool = resolveToolForHash('clipboard');
    const settingsTool = resolveToolForHash('settings');
    const airdropSub = fileTool.subViews?.find((s) => s.id === 'airdrop');

    const emptyCtx: ToolBadgeContext = {
      pendingApprovals: 0,
      activeTransfers: 0,
      hasUnsavedSettings: false,
      airdropEnabled: false,
      airdropPendingReceives: 0,
    };
    const activeCtx: ToolBadgeContext = {
      pendingApprovals: 3,
      activeTransfers: 1,
      hasUnsavedSettings: true,
      airdropEnabled: true,
      airdropPendingReceives: 2,
    };

    expect(fileTool.badgeCount?.(emptyCtx)).toBe(0);
    expect(fileTool.badgeCount?.(activeCtx)).toBe(5);
    expect(fileTool.subViews?.find((s) => s.id === 'receives')?.badgeCount?.(activeCtx)).toBe(3);
    expect(airdropSub?.disabled?.(emptyCtx)).toBe(true);
    expect(airdropSub?.disabled?.(activeCtx)).toBe(false);
    expect(airdropSub?.badgeCount?.(activeCtx)).toBe(2);
    expect(clipboardTool.badgeCount).toBeUndefined();
    expect(settingsTool.badgeCount?.(emptyCtx)).toBe(0);
    expect(settingsTool.badgeCount?.(activeCtx)).toBe(1);
  });

  it('keeps ToolViewProps aligned with the thin shell contract', () => {
    const shellProps: ToolViewProps = {
      routeHash: 'shares',
      locale: 'zh-CN',
      lanBaseURL: 'http://192.168.1.10:8080',
      settingsRevision: 1,
      airdropEnabled: false,
      notify: () => {},
      openConfirm: () => {},
      onNavigate: () => {},
      onBadgeChange: () => {},
      onConnectionChange: () => {},
      onSettingsSynced: () => {},
      onPluginsSynced: () => {},
    };
    expect(Object.keys(shellProps).sort()).toEqual([
      'airdropEnabled',
      'lanBaseURL',
      'locale',
      'notify',
      'onBadgeChange',
      'onConnectionChange',
      'onNavigate',
      'onPluginsSynced',
      'onSettingsSynced',
      'openConfirm',
      'routeHash',
      'settingsRevision',
    ]);
  });
});

describe('plugins and AirDrop view helpers', () => {
  it('reorders plugin IDs cleanly for custom drag sorting', () => {
    const list = [{ id: 'airdrop' }, { id: 'second' }, { id: 'third' }];
    expect(reorderPluginIds(list, 'third', 'airdrop')).toEqual(['third', 'airdrop', 'second']);
    expect(reorderPluginIds(list, 'airdrop', 'airdrop')).toEqual(['airdrop', 'second', 'third']);
  });

  it('builds sanitized AirDrop plugin config payloads', () => {
    const payload = buildAirDropPluginConfigPayload({
      mode: 'concurrent',
      runtime_dir: '  C:\\Program Files\\nekodrop  ',
      device_name: '  Workstation  ',
      discoverable_default: true,
      auto_restore_on_disable: true,
      auto_restore_on_exit: true,
    });
    expect(payload).toEqual({
      mode: 'concurrent',
      runtime_dir: 'C:\\Program Files\\nekodrop',
      device_name: 'Workstation',
      discoverable_default: true,
      auto_restore_on_disable: true,
      auto_restore_on_exit: true,
    });
  });

  it('computes AirDrop radar coordinates, device icon normalization, and Wi-Fi helpers', () => {
    const pos = computePeerRadarPosition(0, 3);
    expect(pos.leftPercent).toBeGreaterThan(0);
    expect(pos.leftPercent).toBeLessThan(100);
    expect(pos.topPercent).toBeGreaterThan(0);
    expect(pos.topPercent).toBeLessThan(100);

    expect(normalizeAirDropDeviceType('iPhone')).toBe('iphone');
    expect(normalizeAirDropDeviceType('iPad')).toBe('ipad');
    expect(normalizeAirDropDeviceType('Mac')).toBe('mac');
    expect(normalizeAirDropDeviceType('Android')).toBe('android');
    expect(normalizeAirDropDeviceType('pc')).toBe('pc');
    expect(normalizeAirDropDeviceType('unknown-hw')).toBe('other');

    expect(wifiBandLabel(149)).toBe('5G');
    expect(wifiBandLabel(6)).toBe('2.4G');
    expect(wifiBandLabel(0)).toBe('');

    expect(wifiSignalBars(-50)).toBe(3);
    expect(wifiSignalBars(-68)).toBe(2);
    expect(wifiSignalBars(-85)).toBe(1);

    expect(isWiFiNetworkSecured('WPA2')).toBe(true);
    expect(isWiFiNetworkSecured('Open')).toBe(false);
    expect(isWiFiNetworkSecured('')).toBe(false);

    const sorted = sortWiFiNetworks([
      { ssid: 'Weak-Open', dbm: -80 },
      { ssid: 'Saved-Mid', dbm: -68, saved: true },
      { ssid: 'Current-Net', dbm: -72, connected: true, saved: true },
      { ssid: '   ', dbm: -40 },
    ]);
    expect(sorted.map((n) => n.ssid)).toEqual(['Current-Net', 'Saved-Mid', 'Weak-Open']);

    expect(t('zh-CN', 'airdropListeningPause')).toBe('监听中 · 暂停');
    expect(t('zh-CN', 'airdropListeningStart')).toBe('开启监听');
    expect(t('en', 'airdropListeningPause')).toBe('Listening · Pause');
    expect(t('en', 'airdropListeningStart')).toBe('Start Listening');
    expect(t('zh-CN', 'airdropWifiSelect')).toBe('选择 Wi-Fi');
    expect(t('en', 'airdropWifiSelect')).toBe('Select Wi-Fi');

    expect(formatWiFiError('zh-CN', '')).toBe('');
    expect(formatWiFiError('en', '   ')).toBe('');
    expect(formatWiFiError('zh-CN', 'unsupported-network:tkip-group')).toContain('TKIP');
    expect(formatWiFiError('zh-CN', 'unsupported-network:tkip-group')).toContain('(unsupported-network:tkip-group)');
    expect(formatWiFiError('en', 'unsupported-network:tkip-group')).toContain('WPA2-PSK (AES)');
    expect(formatWiFiError('zh-CN', 'no compatible access point ready to retry yet')).toContain('未找到兼容的接入点');
    expect(formatWiFiError('en', 'no compatible access point ready to retry yet')).toContain('No compatible access point ready:');
    expect(formatWiFiError('zh-CN', 'wrong-password')).toContain('密码错误');
    expect(formatWiFiError('en', 'auth-failed')).toContain('authentication failed');
    expect(formatWiFiError('zh-CN', 'some-other-error')).toBe('some-other-error');
  });

  it('formats Apple Identity capsule labels, readiness, and pending plugin modal handoff', () => {
    const anonStatus = {
      enabled: true,
      device_name: 'PC',
      service_connected: true,
      runtime_found: true,
      engine_ready: true,
      driver_state: 'oem_windows',
      mode: 'ondemand',
      cards: [],
      bluetooth_ready: false,
      discoverable: 'everyone',
      discoverable_remaining_seconds: 0,
      apple_id_enabled: false,
      receive_mode: 'everyone',
      apple_identity: {
        present: false,
        contact_count: 0,
        can_sign_in: true,
        has_local_state: false,
        signin_state: 'idle',
      },
      peers: [],
      transfers: [],
      queued_files: [],
    };
    expect(isAppleIdentityReady(anonStatus)).toBe(false);
    expect(formatIdentityCapsuleLabel('zh-CN', anonStatus)).toBe('匿名 · 所有人');
    expect(formatIdentityCapsuleLabel('en', anonStatus)).toBe('Anonymous · Everyone');

    const everyoneWithCert = {
      ...anonStatus,
      apple_id_enabled: true,
      receive_mode: 'everyone',
      apple_identity: {
        present: true,
        source: 'appleid',
        account: 'user@icloud.com',
        contact_count: 10,
        can_sign_in: true,
        has_local_state: true,
        signin_state: 'idle',
      },
    };
    expect(isAppleIdentityReady(everyoneWithCert)).toBe(true);
    expect(formatIdentityCapsuleLabel('zh-CN', everyoneWithCert)).toBe('Apple ID · 所有人');

    const contactsOnly = { ...everyoneWithCert, receive_mode: 'contacts' };
    expect(formatIdentityCapsuleLabel('zh-CN', contactsOnly)).toBe('Apple ID · 仅限联系人');
    expect(formatIdentityCapsuleLabel('en', contactsOnly)).toBe('Apple ID · Contacts Only');

    requestOpenPluginModal('airdrop');
    expect(consumePendingPluginModal()).toBe('airdrop');
    expect(consumePendingPluginModal()).toBeNull();

    expect(
      buildAirDropPluginConfigPayload({
        mode: 'concurrent',
        runtime_dir: '',
        device_name: 'PC',
        discoverable_default: true,
        auto_restore_on_disable: true,
        auto_restore_on_exit: true,
        apple_id_enabled: true,
        receive_mode: 'contacts',
      })
    ).toEqual({
      mode: 'concurrent',
      runtime_dir: '',
      device_name: 'PC',
      discoverable_default: true,
      auto_restore_on_disable: true,
      auto_restore_on_exit: true,
      apple_id_enabled: true,
      receive_mode: 'contacts',
    });
  });
});

describe('tray_memory_mode settings handling and translations', () => {
  it('normalizes tray_memory_mode with delayed_release as default', () => {
    expect(DEFAULT_TRAY_MEMORY_MODE).toBe('delayed_release');
    expect(normalizeTrayMemoryMode('hide')).toBe('hide');
    expect(normalizeTrayMemoryMode('delayed_release')).toBe('delayed_release');
    expect(normalizeTrayMemoryMode('immediate_release')).toBe('immediate_release');
    expect(normalizeTrayMemoryMode(undefined)).toBe('delayed_release');
    expect(normalizeTrayMemoryMode('')).toBe('delayed_release');
    expect(normalizeTrayMemoryMode('unknown_mode')).toBe('delayed_release');
  });

  it('builds settings payloads with tray_memory_mode fallback and overrides', () => {
    const legacySettings = {
      version: 1,
      auto_start: true,
      minimize_to_tray: true,
      explorer_context_menu: false,
      auto_accept: false,
      notification_sound: true,
      send_sound: true,
      receive_sound: true,
      lan_address: '192.168.1.20',
      has_unsaved_changes: false,
      configured_lan_address: '192.168.1.20',
      lan_address_candidates: [],
      lan_address_available: true,
      lan_address_valid: true,
      lan_selection_state: 'selected',
    } as unknown as SettingsViewData;

    expect(buildSettingsPayload(legacySettings).tray_memory_mode).toBe('delayed_release');
    expect(
      buildSettingsPayload(legacySettings, { tray_memory_mode: 'immediate_release' })
        .tray_memory_mode
    ).toBe('immediate_release');
    expect(
      buildSettingsPayload({ ...legacySettings, tray_memory_mode: 'hide' }).tray_memory_mode
    ).toBe('hide');
  });

  it('exposes all three tray memory options with bilingual labels and descriptions', () => {
    expect(TRAY_MEMORY_MODE_OPTIONS.map((opt) => opt.value)).toEqual([
      'hide',
      'delayed_release',
      'immediate_release',
    ]);
    expect(t('zh-CN', 'settingTrayMemoryMode')).toBeTruthy();
    expect(t('zh-CN', 'settingTrayMemoryModeDesc')).toContain('60');
    expect(t('en', 'settingTrayMemoryMode')).toBeTruthy();
    expect(t('en', 'settingTrayMemoryModeDesc')).toContain('60s');
    for (const opt of TRAY_MEMORY_MODE_OPTIONS) {
      expect(t('zh-CN', opt.labelKey)).toBeTruthy();
      expect(t('en', opt.labelKey)).toBeTruthy();
    }
  });
});

describe('desktop window chrome helpers', () => {
  it('detects desktop WebView2 host only when bridge globals exist', () => {
    expect(isDesktopHost(null)).toBe(false);
    expect(isDesktopHost({})).toBe(false);
    expect(isDesktopHost({ __LOCALBRIDGE_DESKTOP__: true })).toBe(false);
    expect(
      isDesktopHost({
        __LOCALBRIDGE_DESKTOP__: true,
        __localbridgeWindowClose: () => {},
      })
    ).toBe(true);
    expect(getInitialMaximized({ __LOCALBRIDGE_WINDOW_STATE__: { maximized: true } })).toBe(true);
    expect(getInitialMaximized({})).toBe(false);
  });

  it('ignores interactive targets when starting window drag', () => {
    const buttonTarget = { closest: (sel: string) => sel.includes('button') };
    const textInButtonTarget = {
      parentElement: { closest: (sel: string) => sel.includes('button') },
    };
    const plainTarget = { closest: () => null };
    expect(shouldIgnoreDragTarget(null)).toBe(false);
    expect(shouldIgnoreDragTarget(buttonTarget as unknown as EventTarget)).toBe(true);
    expect(shouldIgnoreDragTarget(textInButtonTarget as unknown as EventTarget)).toBe(true);
    expect(shouldIgnoreDragTarget(plainTarget as unknown as EventTarget)).toBe(false);
  });

  it('distinguishes single drag click from double-click maximize/restore', () => {
    const tracker = createDragBarClickTracker();
    expect(tracker.handleMouseDown({ button: 2, screenX: 100, screenY: 20, now: 1000 })).toBe(
      'ignore'
    );
    expect(tracker.handleMouseDown({ button: 0, screenX: 100, screenY: 20, now: 1000 })).toBe(
      'drag'
    );
    // Standard Windows default double-click window extends up to 500ms
    expect(tracker.handleMouseDown({ button: 0, screenX: 102, screenY: 21, now: 1450 })).toBe(
      'toggle-maximize'
    );
    // Subsequent click after toggle resets sequence cleanly
    expect(tracker.handleMouseDown({ button: 0, screenX: 102, screenY: 21, now: 1550 })).toBe(
      'drag'
    );
    // Pointer moved far away (real drag) does not trigger double-click
    expect(tracker.handleMouseDown({ button: 0, screenX: 250, screenY: 80, now: 1700 })).toBe(
      'drag'
    );
  });

  it('provides bilingual labels for desktop window controls', () => {
    expect(t('zh-CN', 'windowMinimize')).toBe('最小化');
    expect(t('zh-CN', 'windowMaximize')).toBe('最大化');
    expect(t('zh-CN', 'windowRestore')).toBe('还原');
    expect(t('zh-CN', 'windowClose')).toBe('关闭');
    expect(t('en', 'windowMinimize')).toBe('Minimize');
    expect(t('en', 'windowMaximize')).toBe('Maximize');
    expect(t('en', 'windowRestore')).toBe('Restore');
    expect(t('en', 'windowClose')).toBe('Close');
  });
});

describe('plugin marketplace and runtime lifecycle helpers', () => {
  it('merges local plugins with remote catalog entries safely and handles null arrays', () => {
    const mergedNull = mergeMarketplaceEntries(null, undefined);
    expect(mergedNull).toEqual([]);

    const merged = mergeMarketplaceEntries(
      [
        {
          id: 'airdrop',
          name: 'AirDrop',
          display_name: 'AirDrop 隔空投送',
          version: '1.0.0',
          author: 'LocalBridge',
          category: 'transfer',
          description: 'AWDL transfer',
          icon: 'airdrop',
          enabled: false,
          order: 0,
          added_at: '2026-01-01T00:00:00Z',
          updated_at: '2026-01-01T00:00:00Z',
          usage_count: 3,
          runtime_kind: 'sidecar_service',
          has_runtime: true,
          tags: ['apple', 'awdl'],
          license: 'GPL-2.0 / MIT (Sidecar)',
          config: {},
        },
      ],
      [
        {
          id: 'airdrop',
          name: 'AirDrop',
          category: 'transfer',
          description: 'AWDL transfer',
          version: '1.1.0',
          runtime_kind: 'sidecar_service',
          has_runtime: true,
          tags: ['apple', 'awdl', 'wifi'],
        },
        {
          id: 'lan-clip-sync',
          name: 'lan-clip-sync',
          display_name: 'Clipboard Sync',
          category: 'utility',
          description: 'Cross-device clipboard relay',
          version: '0.2.0',
          runtime_kind: 'sidecar_binary',
          has_runtime: true,
          tags: ['clipboard', 'sync'],
          license: 'MIT',
          compiled_in: false,
          release_page_url: 'https://github.com/XyUFlaW1eSs/LocalBridge/releases',
        },
      ]
    );

    expect(merged).toHaveLength(2);
    expect(merged[0].compiledIn).toBe(true);
    expect(merged[0].hasRuntime).toBe(true);
    expect(merged[1].compiledIn).toBe(false);
    expect(merged[1].displayName).toBe('Clipboard Sync');

    expect(collectMarketplaceCategories(merged)).toEqual(['all', 'transfer', 'utility']);
    expect(filterMarketplaceEntries(merged, { category: 'utility' }).map((e) => e.id)).toEqual([
      'lan-clip-sync',
    ]);
    expect(filterMarketplaceEntries(merged, { query: 'awdl' }).map((e) => e.id)).toEqual([
      'airdrop',
    ]);
    expect(filterMarketplaceEntries(merged, { query: 'RELAY' }).map((e) => e.id)).toEqual([
      'lan-clip-sync',
    ]);
    expect(filterMarketplaceEntries(merged, { category: 'network', query: '' })).toEqual([]);
  });

  it('normalizes market settings and validates HTTPS mirror URLs', () => {
    expect(normalizeMarketSettings(null)).toEqual({
      manifest_url: '',
      mirror_base: '',
      custom_sources: [],
    });
    expect(
      normalizeMarketSettings({
        manifest_url: '  https://example.com/manifest.json  ',
        mirror_base: ' https://gh-proxy.com/ ',
        custom_sources: [' https://mirror.example.com/a.json ', '', null as unknown as string],
      })
    ).toEqual({
      manifest_url: 'https://example.com/manifest.json',
      mirror_base: 'https://gh-proxy.com/',
      custom_sources: ['https://mirror.example.com/a.json'],
    });

    expect(isValidHttpsUrl('', true)).toBe(true);
    expect(isValidHttpsUrl('', false)).toBe(false);
    expect(isValidHttpsUrl('https://gh-proxy.com/', true)).toBe(true);
    expect(isValidHttpsUrl('http://insecure.example.com/', true)).toBe(false);
    expect(isValidHttpsUrl('javascript:alert(1)', true)).toBe(false);
    expect(isSafeHttpUrl('https://github.com/XyUFlaW1eSs/LocalBridge/releases')).toBe(true);
    expect(isSafeHttpUrl('javascript:alert(1)')).toBe(false);
  });

  it('builds generic config_schema drafts and sanitized payloads', () => {
    const schema = [
      { key: 'port', label: 'Port', type: 'number', default_value: 8090 },
      { key: 'auto_start', label: 'Auto Start', type: 'boolean', default_value: true },
      { key: 'endpoint', label: 'Endpoint', type: 'string', default_value: '' },
      { key: 'mode', label: 'Mode', type: 'select', default_value: 'fast' },
    ];
    const draft = buildGenericConfigDraft(schema, { endpoint: '  https://a.local  ' });
    expect(draft).toEqual({
      port: 8090,
      auto_start: true,
      endpoint: '  https://a.local  ',
      mode: 'fast',
    });
    expect(buildGenericConfigPayload(schema, draft)).toEqual({
      port: 8090,
      auto_start: true,
      endpoint: 'https://a.local',
      mode: 'fast',
    });
  });

  it('normalizes runtime status safely and maps state/source/variant badges', () => {
    const normalized = normalizeRuntimeStatus({
      plugin_id: 'airdrop',
      runtime_kind: 'sidecar_service',
      state: 'ready',
      source: 'bundled',
      installed_version: '1.0.0',
      variant: 'localbridge-patched',
      managed_by_localbridge: true,
      service_installed: true,
      service_running: true,
      service_path_mismatch: false,
      conflict_detected: false,
      conflict_detail: '',
      can_provision: false,
      can_repair: true,
      can_uninstall: true,
      can_switch_to_bundled: false,
      pending_upgrade: false,
      warnings: null as unknown as string[],
      notice: '',
      progress: null as unknown as never,
    });
    expect(normalized.warnings).toEqual([]);
    expect(normalized.progress.action).toBe('idle');
    expect(isRuntimeActionActive(normalized)).toBe(false);
    expect(
      isRuntimeActionActive({
        ...normalized,
        progress: { ...normalized.progress, action: 'downloading' },
      })
    ).toBe(true);

    expect(runtimeStateBadgeInfo('ready').toneClass).toBe('status-pill-ok');
    expect(runtimeStateBadgeInfo('bundled_uninitialized').toneClass).toBe('status-pill-accent');
    expect(runtimeStateBadgeInfo('path_mismatch').toneClass).toBe('status-pill-warn');
    expect(runtimeStateBadgeInfo('conflict').toneClass).toBe('status-pill-warn');
    expect(runtimeStateBadgeInfo('incompatible').toneClass).toBe('status-pill-danger');
    expect(runtimeStateBadgeInfo('error').toneClass).toBe('status-pill-danger');
    expect(runtimeStateBadgeInfo('not_installed').toneClass).toBe('status-pill-muted');

    expect(runtimeSourceLabelKey('bundled')).toBe('pluginRuntimeSourceBundled');
    expect(runtimeSourceLabelKey('downloaded')).toBe('pluginRuntimeSourceDownloaded');
    expect(runtimeSourceLabelKey('external_nekodrop')).toBe('pluginRuntimeSourceExternal');
    expect(runtimeSourceLabelKey('configured')).toBe('pluginRuntimeSourceConfigured');
    expect(runtimeSourceLabelKey('')).toBeNull();

    const patched = runtimeVariantBadgeInfo('localbridge-patched');
    expect(patched && t('zh-CN', patched.labelKey)).toBe('LocalBridge 修复版');
    const upstream = runtimeVariantBadgeInfo('upstream');
    expect(upstream && t('zh-CN', upstream.labelKey)).toBe('上游原版');
  });

  it('localizes file-transfer category and resolves catalog release page URL fallback cleanly', () => {
    expect(categoryLabel('zh-CN', 'file-transfer')).toBe('传输与共享');
    expect(categoryLabel('en', 'file-transfer')).toBe('Transfer & Sharing');
    expect(categoryLabel('zh-CN', 'transfer')).toBe('传输与共享');
    expect(categoryLabel('en', 'custom-cat')).toBe('custom-cat');

    expect(
      resolveCatalogReleaseUrl({
        id: 'x',
        name: 'x',
        category: 'file-transfer',
        description: '',
        version: '1.0.0',
        runtime_spec: {
          id: 'x',
          runtime_kind: 'sidecar_binary',
          target_subdir: 'plugins/x',
          default_manifest_url: 'https://example.com/manifest.json',
          default_release_page_url: 'https://example.com/spec-releases',
          upstream_repo_url: '',
          requires_elevation: false,
          supports_mirror: true,
        },
        release_page_url: 'https://example.com/legacy-releases',
      })
    ).toBe('https://example.com/spec-releases');

    expect(
      resolveCatalogReleaseUrl({
        id: 'y',
        name: 'y',
        category: 'utility',
        description: '',
        version: '1.0.0',
        release_page_url: 'https://example.com/legacy-releases',
      })
    ).toBe('https://example.com/legacy-releases');

    expect(
      resolveCatalogReleaseUrl({
        id: 'z',
        name: 'z',
        category: 'utility',
        description: '',
        version: '1.0.0',
        release_page_url: 'javascript:alert(1)',
      })
    ).toBe('https://github.com/XyUFlaW1eSs/LocalBridge/releases');
  });
});
