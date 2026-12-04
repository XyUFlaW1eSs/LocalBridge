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
} from '../registry';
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
import type { ReceiveRecord, ShareItem, UploadRecord } from '../types';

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
      'settings',
    ]);
  });

  it('normalizes legacy and new hash routes cleanly', () => {
    expect(normalizeRouteHash('#shares')).toBe('shares');
    expect(normalizeRouteHash('#receives')).toBe('receives');
    expect(normalizeRouteHash('#clipboard')).toBe('clipboard');
    expect(normalizeRouteHash('#settings')).toBe('settings');
    expect(normalizeRouteHash('#/receives')).toBe('receives');
    expect(normalizeRouteHash('#unknown')).toBe('shares');
    expect(normalizeRouteHash('')).toBe('shares');
  });

  it('resolves routes to their owning tool module', () => {
    expect(resolveToolForHash('shares').id).toBe('file-transfer');
    expect(resolveToolForHash('receives').id).toBe('file-transfer');
    expect(resolveToolForHash('clipboard').id).toBe('clipboard');
    expect(resolveToolForHash('settings').id).toBe('settings');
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
