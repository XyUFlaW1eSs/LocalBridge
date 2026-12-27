import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { h, render } from 'preact';
import FileTransferView from '../views/FileTransferView';
import PluginsView from '../views/PluginsView';
import { PluginRuntimeSection } from '../components/PluginRuntimeSection';
import { ViewErrorBoundary } from '../components/ViewErrorBoundary';
import { consumePendingPluginModal } from '../utils/pluginModal';
import type { ToolViewProps } from '../registry';
import type { PluginItem, PluginRuntimeStatus, RouteHash } from '../types';

class FakeNode {
  nodeName: string;
  nodeType: number;
  parentNode: FakeNode | null = null;
  childNodes: FakeNode[] = [];
  attributes: Record<string, string> = {};
  style: Record<string, string> = {};
  data = '';
  disabled = false;
  checked = false;
  value = '';
  onclick: unknown = null;
  onchange: unknown = null;
  oninput: unknown = null;
  onsubmit: unknown = null;
  listeners: Record<string, Array<(e: unknown) => void>> = {};

  constructor(tag: string, nodeType = 1) {
    this.nodeName = tag;
    this.nodeType = nodeType;
  }

  get firstChild(): FakeNode | null {
    return this.childNodes[0] ?? null;
  }

  get nextSibling(): FakeNode | null {
    if (!this.parentNode) return null;
    const idx = this.parentNode.childNodes.indexOf(this);
    return idx >= 0 ? this.parentNode.childNodes[idx + 1] ?? null : null;
  }

  get className(): string {
    return this.attributes.class || '';
  }

  set className(val: string) {
    this.attributes.class = val;
  }

  appendChild(child: FakeNode): FakeNode {
    if (child.parentNode) {
      child.parentNode.removeChild(child);
    }
    child.parentNode = this;
    this.childNodes.push(child);
    return child;
  }

  insertBefore(child: FakeNode, ref: FakeNode | null): FakeNode {
    if (!ref) return this.appendChild(child);
    if (child.parentNode) {
      child.parentNode.removeChild(child);
    }
    child.parentNode = this;
    const idx = this.childNodes.indexOf(ref);
    if (idx < 0) {
      this.childNodes.push(child);
    } else {
      this.childNodes.splice(idx, 0, child);
    }
    return child;
  }

  removeChild(child: FakeNode): FakeNode {
    const idx = this.childNodes.indexOf(child);
    if (idx >= 0) {
      this.childNodes.splice(idx, 1);
      child.parentNode = null;
    }
    return child;
  }

  setAttribute(k: string, v: string): void {
    this.attributes[k] = String(v);
  }

  removeAttribute(k: string): void {
    delete this.attributes[k];
  }

  addEventListener(type: string, fn: (e: unknown) => void): void {
    const key = type.toLowerCase();
    if (!this.listeners[key]) this.listeners[key] = [];
    this.listeners[key].push(fn);
  }
  removeEventListener(type: string, fn: (e: unknown) => void): void {
    const key = type.toLowerCase();
    if (!this.listeners[key]) return;
    this.listeners[key] = this.listeners[key].filter((f) => f !== fn);
  }
  scrollIntoView(): void {}
  contains(target: FakeNode | null): boolean {
    let cur = target;
    while (cur) {
      if (cur === this) return true;
      cur = cur.parentNode;
    }
    return false;
  }
}

function collectNodes(root: FakeNode, pred: (n: FakeNode) => boolean, out: FakeNode[] = []): FakeNode[] {
  if (pred(root)) out.push(root);
  for (const child of root.childNodes) {
    collectNodes(child, pred, out);
  }
  return out;
}

function hasClass(node: FakeNode, cls: string): boolean {
  const tokens = (node.attributes.class || '').split(/\s+/).filter(Boolean);
  return tokens.includes(cls);
}

function textContent(node: FakeNode): string {
  return collectNodes(node, (n) => n.nodeName === '#text')
    .map((n) => n.data)
    .join(' ');
}

function triggerClick(node: FakeNode): void {
  const fns = node.listeners.click || [];
  const evt = {
    type: 'click',
    target: node,
    currentTarget: node,
    preventDefault: () => {},
    stopPropagation: () => {},
  };
  for (const fn of fns) {
    fn.call(node, evt);
  }
}

function triggerChange(node: FakeNode, checked: boolean): void {
  node.checked = checked;
  const fns = node.listeners.change || [];
  const evt = {
    type: 'change',
    target: node,
    currentTarget: node,
    preventDefault: () => {},
    stopPropagation: () => {},
  };
  for (const fn of fns) {
    fn.call(node, evt);
  }
}

async function flushMicrotasks(): Promise<void> {
  for (let i = 0; i < 4; i++) {
    await Promise.resolve();
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
}

describe('DOM route switching and AirDrop crash regression', () => {
  const origDocument = globalThis.document;
  const origWindow = globalThis.window;
  const origFetch = globalThis.fetch;
  const origRAF = globalThis.requestAnimationFrame;
  const origCAF = globalThis.cancelAnimationFrame;

  beforeEach(() => {
    const raf = (cb: FrameRequestCallback) => globalThis.setTimeout(() => cb(Date.now()), 0);
    const caf = (id: number) => globalThis.clearTimeout(id);
    const fakeDoc = {
      visibilityState: 'visible',
      createElement: (tag: string) => new FakeNode(tag, 1),
      createElementNS: (_ns: string, tag: string) => new FakeNode(tag, 1),
      createTextNode: (data: string) => {
        const node = new FakeNode('#text', 3);
        node.data = data;
        return node;
      },
      addEventListener: () => {},
      removeEventListener: () => {},
    };
    const fakeWin = {
      setTimeout: globalThis.setTimeout.bind(globalThis),
      clearTimeout: globalThis.clearTimeout.bind(globalThis),
      setInterval: globalThis.setInterval.bind(globalThis),
      clearInterval: globalThis.clearInterval.bind(globalThis),
      requestAnimationFrame: raf,
      cancelAnimationFrame: caf,
      addEventListener: () => {},
      removeEventListener: () => {},
    };
    (globalThis as Record<string, unknown>).document = fakeDoc;
    (globalThis as Record<string, unknown>).window = fakeWin;
    (globalThis as Record<string, unknown>).requestAnimationFrame = raf;
    (globalThis as Record<string, unknown>).cancelAnimationFrame = caf;
    (globalThis as Record<string, unknown>).fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes('/api/v1/airdrop/status')) {
        // Exact production payload shape where Go nil slices previously serialized as null
        return new Response(
          JSON.stringify({
            enabled: true,
            device_name: 'Windows PC',
            service_connected: false,
            service_state: 'not_installed',
            runtime_found: false,
            engine_ready: false,
            driver_state: 'oem_windows',
            mode: 'ondemand',
            cards: null,
            bluetooth_ready: false,
            discoverable: 'off',
            discoverable_remaining_seconds: 0,
            notice: '未检测到 NekoDropService Sidecar 运行时',
            peers: null,
            transfers: null,
            queued_files: null,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } }
        );
      }
      if (url.includes('/api/v1/files/shares')) {
        return new Response(JSON.stringify({ shares: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/api/v1/files/receives')) {
        return new Response(JSON.stringify({ receives: [], uploads: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/api/v1/files/receivers/active')) {
        return new Response(JSON.stringify({ id: '', url: '' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/api/v1/settings')) {
        return new Response(JSON.stringify({ lan_base_url: '' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
  });

  afterEach(() => {
    (globalThis as Record<string, unknown>).document = origDocument;
    (globalThis as Record<string, unknown>).window = origWindow;
    (globalThis as Record<string, unknown>).fetch = origFetch;
    (globalThis as Record<string, unknown>).requestAnimationFrame = origRAF;
    (globalThis as Record<string, unknown>).cancelAnimationFrame = origCAF;
  });

  function makeProps(routeHash: RouteHash): ToolViewProps {
    return {
      routeHash,
      locale: 'zh-CN',
      lanBaseURL: '',
      settingsRevision: 0,
      airdropEnabled: true,
      notify: () => {},
      openConfirm: () => {},
      onNavigate: () => {},
      onBadgeChange: () => {},
      onConnectionChange: () => {},
      onSettingsSynced: () => {},
      onPluginsSynced: () => {},
    };
  }

  it('unmounts AirDrop cleanly across null-array status responses and route switches', async () => {
    const root = new FakeNode('div');
    const mount = (hash: RouteHash) => {
      render(
        h(
          ViewErrorBoundary,
          { resetKey: hash, locale: 'zh-CN' },
          h(FileTransferView, makeProps(hash))
        ),
        root as unknown as Element
      );
    };

    mount('airdrop');
    await flushMicrotasks();

    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-stage')).length).toBe(1);
    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-notice')).length).toBe(0);
    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-sidecar-card')).length).toBe(1);
    expect(collectNodes(root, (n) => hasClass(n, 'view-error-card')).length).toBe(0);

    // Switch to Receives -> zero AirDrop stages may remain
    mount('receives');
    await flushMicrotasks();
    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-stage')).length).toBe(0);
    expect(collectNodes(root, (n) => n.attributes['data-view'] === 'receives').length).toBe(1);

    // Switch to Shares -> zero AirDrop/Receives nodes may remain
    mount('shares');
    await flushMicrotasks();
    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-stage')).length).toBe(0);
    expect(collectNodes(root, (n) => n.attributes['data-view'] === 'receives').length).toBe(0);
    expect(collectNodes(root, (n) => n.attributes['data-view'] === 'shares').length).toBe(1);

    // Switch back to AirDrop -> still exactly 1 stage
    mount('airdrop');
    await flushMicrotasks();
    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-stage')).length).toBe(1);
    expect(collectNodes(root, (n) => n.attributes['data-view'] === 'shares').length).toBe(0);
  });

  it('hides diagnostic card when Sidecar is connected with no error notice', async () => {
    (globalThis as Record<string, unknown>).fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes('/api/v1/airdrop/status')) {
        return new Response(
          JSON.stringify({
            enabled: true,
            device_name: 'Windows PC',
            service_connected: true,
            service_state: 'running',
            runtime_found: true,
            engine_ready: true,
            driver_state: 'oem_windows',
            mode: 'ondemand',
            cards: [],
            bluetooth_ready: true,
            discoverable: 'off',
            discoverable_remaining_seconds: 0,
            notice: '',
            peers: [],
            transfers: [],
            queued_files: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } }
        );
      }
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    });

    const root = new FakeNode('div');
    render(
      h(
        ViewErrorBoundary,
        { resetKey: 'airdrop', locale: 'zh-CN' },
        h(FileTransferView, makeProps('airdrop'))
      ),
      root as unknown as Element
    );
    await flushMicrotasks();

    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-stage')).length).toBe(1);
    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-notice')).length).toBe(0);
    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-sidecar-card')).length).toBe(0);
  });

  it('shows diagnostic notice only inside the single card when online notice exists', async () => {
    (globalThis as Record<string, unknown>).fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes('/api/v1/airdrop/status')) {
        return new Response(
          JSON.stringify({
            enabled: true,
            device_name: 'Windows PC',
            service_connected: true,
            service_state: 'running',
            runtime_found: true,
            engine_ready: true,
            driver_state: 'oem_windows',
            mode: 'ondemand',
            cards: [],
            bluetooth_ready: true,
            discoverable: 'off',
            discoverable_remaining_seconds: 0,
            notice: '示例状态提示',
            peers: [],
            transfers: [],
            queued_files: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } }
        );
      }
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    });

    const root = new FakeNode('div');
    render(
      h(
        ViewErrorBoundary,
        { resetKey: 'airdrop', locale: 'zh-CN' },
        h(FileTransferView, makeProps('airdrop'))
      ),
      root as unknown as Element
    );
    await flushMicrotasks();

    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-stage')).length).toBe(1);
    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-notice')).length).toBe(0);
    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-sidecar-card')).length).toBe(1);
    expect(collectNodes(root, (n) => hasClass(n, 'airdrop-wifi-pill')).length).toBe(0);
  });

  it('renders concurrent Wi-Fi pill, always-listening button, and 5-category DeviceAvatar nodes', async () => {
    (globalThis as Record<string, unknown>).fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes('/api/v1/airdrop/status')) {
        return new Response(
          JSON.stringify({
            enabled: true,
            device_name: 'Workstation-PC',
            service_connected: true,
            service_state: 'running',
            runtime_found: true,
            engine_ready: true,
            driver_state: 'awdl_active',
            mode: 'concurrent',
            effective_mode: 'concurrent',
            wifi_state: 'connected',
            wifi_ssid: 'Office-5G',
            wifi_scanning: false,
            wifi_networks: [
              { ssid: 'Office-5G', channel: 149, dbm: -50, security: 'WPA2', saved: true, connected: true },
            ],
            wifi_known_networks: [],
            cards: [],
            bluetooth_ready: true,
            discoverable: 'everyone',
            discoverable_remaining_seconds: 0,
            notice: '',
            peers: [
              { id: 'p1', name: 'Phone', model: 'iPhone16,2', device_type: 'iphone', rssi: -45, verified: true, last_seen: '' },
              { id: 'p2', name: 'Pad', model: 'iPad14,5', device_type: 'ipad', rssi: -55, verified: true, last_seen: '' },
              { id: 'p3', name: 'Book', model: 'MacBookPro18,1', device_type: 'mac', rssi: -60, verified: true, last_seen: '' },
              { id: 'p4', name: 'Pixel', model: 'Pixel 9', device_type: 'android', rssi: -65, verified: true, last_seen: '' },
              { id: 'p5', name: 'Hub', model: 'Generic', device_type: 'other', rssi: -70, verified: true, last_seen: '' },
            ],
            transfers: [],
            queued_files: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } }
        );
      }
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    });

    const root = new FakeNode('div');
    render(
      h(
        ViewErrorBoundary,
        { resetKey: 'airdrop', locale: 'zh-CN' },
        h(FileTransferView, makeProps('airdrop'))
      ),
      root as unknown as Element
    );
    await flushMicrotasks();

    const wifiPills = collectNodes(root, (n) => hasClass(n, 'airdrop-wifi-pill'));
    expect(wifiPills.length).toBe(1);
    const wifiText = collectNodes(wifiPills[0], (n) => n.nodeName === '#text')
      .map((n) => n.data)
      .join('');
    expect(wifiText).toContain('Wi-Fi · Office-5G');

    const avatars = collectNodes(root, (n) => hasClass(n, 'device-avatar')).map(
      (n) => n.attributes['data-device-type']
    );
    expect(avatars).toEqual(['pc', 'iphone', 'ipad', 'mac', 'android', 'other']);

    const stageTexts = collectNodes(root, (n) => n.nodeName === '#text')
      .map((n) => n.data)
      .join(' ');
    expect(stageTexts).toContain('监听中 · 暂停');
    expect(stageTexts).not.toContain('10 分钟');
    expect(stageTexts).not.toContain('蓝牙唤醒就绪');
    expect(stageTexts).not.toContain('蓝牙待机');

    // Mode pill is clickable and Apple Identity pill is rendered
    const modePills = collectNodes(
      root,
      (n) => n.nodeName === 'button' && hasClass(n, 'airdrop-mode-pill') && hasClass(n, 'status-pill-clickable')
    );
    expect(modePills.length).toBe(1);
    const idPills = collectNodes(
      root,
      (n) => n.nodeName === 'button' && hasClass(n, 'airdrop-identity-pill') && hasClass(n, 'status-pill-clickable')
    );
    expect(idPills.length).toBe(1);
  });

  it('wires AirDrop diagnostic card CTAs to open AirDrop plugin modal across conflict, path mismatch, and missing runtime', async () => {
    const scenarios = [
      {
        name: 'standalone_conflict',
        status: {
          enabled: true,
          device_name: 'PC',
          service_connected: true,
          service_state: 'running',
          runtime_found: true,
          standalone_conflict: true,
          engine_ready: true,
          driver_state: 'oem_windows',
          mode: 'ondemand',
          cards: [],
          bluetooth_ready: false,
          discoverable: 'off',
          discoverable_remaining_seconds: 0,
          notice: '',
          peers: [],
          transfers: [],
          queued_files: [],
        },
      },
      {
        name: 'service_path_mismatch',
        status: {
          enabled: true,
          device_name: 'PC',
          service_connected: false,
          service_state: 'stopped',
          runtime_found: true,
          service_path_mismatch: true,
          engine_ready: false,
          driver_state: 'oem_windows',
          mode: 'ondemand',
          cards: [],
          bluetooth_ready: false,
          discoverable: 'off',
          discoverable_remaining_seconds: 0,
          notice: '',
          peers: [],
          transfers: [],
          queued_files: [],
        },
      },
      {
        name: 'not_installed',
        status: {
          enabled: true,
          device_name: 'PC',
          service_connected: false,
          service_state: 'not_installed',
          runtime_found: false,
          engine_ready: false,
          driver_state: 'oem_windows',
          mode: 'ondemand',
          cards: [],
          bluetooth_ready: false,
          discoverable: 'off',
          discoverable_remaining_seconds: 0,
          notice: '',
          peers: [],
          transfers: [],
          queued_files: [],
        },
      },
    ];

    for (const sc of scenarios) {
      consumePendingPluginModal();
      (globalThis as Record<string, unknown>).fetch = vi.fn(async (input: RequestInfo | URL) => {
        if (String(input).includes('/api/v1/airdrop/status')) {
          return new Response(JSON.stringify(sc.status), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
      });

      const onNavigate = vi.fn();
      const root = new FakeNode('div');
      render(
        h(
          ViewErrorBoundary,
          { resetKey: `airdrop-${sc.name}`, locale: 'zh-CN' },
          h(FileTransferView, { ...makeProps('airdrop'), onNavigate })
        ),
        root as unknown as Element
      );
      await flushMicrotasks();

      expect(collectNodes(root, (n) => hasClass(n, 'airdrop-sidecar-card')).length).toBe(1);
      expect(collectNodes(root, (n) => hasClass(n, 'airdrop-notice')).length).toBe(0);
      const ctaBtns = collectNodes(
        root,
        (n) => n.nodeName === 'button' && n.attributes['data-sidecar-cta'] === 'true'
      );
      expect(ctaBtns.length).toBe(1);
      triggerClick(ctaBtns[0]);
      expect(onNavigate).toHaveBeenCalledWith('plugins');
      expect(consumePendingPluginModal()).toBe('airdrop');
    }
  });
});

describe('PluginRuntimeSection and Marketplace DOM behavior', () => {
  const origDocument = globalThis.document;
  const origWindow = globalThis.window;
  const origFetch = globalThis.fetch;
  const origRAF = globalThis.requestAnimationFrame;
  const origCAF = globalThis.cancelAnimationFrame;

  beforeEach(() => {
    const raf = (cb: FrameRequestCallback) => globalThis.setTimeout(() => cb(Date.now()), 0);
    const caf = (id: number) => globalThis.clearTimeout(id);
    const fakeDoc = {
      visibilityState: 'visible',
      createElement: (tag: string) => new FakeNode(tag, 1),
      createElementNS: (_ns: string, tag: string) => new FakeNode(tag, 1),
      createTextNode: (data: string) => {
        const node = new FakeNode('#text', 3);
        node.data = data;
        return node;
      },
      addEventListener: () => {},
      removeEventListener: () => {},
    };
    const fakeWin = {
      setTimeout: globalThis.setTimeout.bind(globalThis),
      clearTimeout: globalThis.clearTimeout.bind(globalThis),
      setInterval: globalThis.setInterval.bind(globalThis),
      clearInterval: globalThis.clearInterval.bind(globalThis),
      requestAnimationFrame: raf,
      cancelAnimationFrame: caf,
      addEventListener: () => {},
      removeEventListener: () => {},
    };
    (globalThis as Record<string, unknown>).document = fakeDoc;
    (globalThis as Record<string, unknown>).window = fakeWin;
    (globalThis as Record<string, unknown>).requestAnimationFrame = raf;
    (globalThis as Record<string, unknown>).cancelAnimationFrame = caf;
  });

  afterEach(() => {
    (globalThis as Record<string, unknown>).document = origDocument;
    (globalThis as Record<string, unknown>).window = origWindow;
    (globalThis as Record<string, unknown>).fetch = origFetch;
    (globalThis as Record<string, unknown>).requestAnimationFrame = origRAF;
    (globalThis as Record<string, unknown>).cancelAnimationFrame = origCAF;
  });

  const genericPlugin: PluginItem = {
    id: 'demo-sidecar',
    name: 'demo-sidecar',
    display_name: 'Demo Sidecar',
    version: '1.0.0',
    author: 'LocalBridge',
    category: 'utility',
    description: 'Generic sidecar binary plugin',
    icon: 'plugins',
    enabled: false,
    order: 1,
    added_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    usage_count: 0,
    runtime_kind: 'sidecar_binary',
    has_runtime: true,
    runtime_spec: {
      id: 'demo-sidecar',
      runtime_kind: 'sidecar_binary',
      target_subdir: 'plugins/demo-sidecar',
      default_manifest_url: 'https://example.com/manifest.json',
      default_release_page_url: 'https://github.com/XyUFlaW1eSs/LocalBridge/releases',
      upstream_repo_url: 'https://github.com/example/demo-sidecar',
      requires_elevation: true,
      supports_mirror: true,
    },
    config: {},
  };

  it('renders PluginRuntimeSection states cleanly with null-safe warnings/progress and external links', async () => {
    const states: Array<{ name: string; runtime: PluginRuntimeStatus; expectedText: string }> = [
      {
        name: 'not_installed_null_arrays',
        runtime: {
          plugin_id: 'demo-sidecar',
          runtime_kind: 'sidecar_binary',
          state: 'not_installed',
          source: '',
          installed_version: '',
          variant: '',
          managed_by_localbridge: false,
          service_installed: false,
          service_running: false,
          service_path_mismatch: false,
          conflict_detected: false,
          conflict_detail: '',
          can_provision: false,
          can_repair: false,
          can_uninstall: false,
          can_switch_to_bundled: false,
          pending_upgrade: false,
          warnings: null as unknown as string[],
          notice: '',
          progress: null as unknown as PluginRuntimeStatus['progress'],
        },
        expectedText: '一键下载运行时',
      },
      {
        name: 'bundled_uninitialized',
        runtime: {
          plugin_id: 'demo-sidecar',
          runtime_kind: 'sidecar_binary',
          state: 'bundled_uninitialized',
          source: 'bundled',
          installed_version: '1.2.0',
          variant: 'localbridge-patched',
          managed_by_localbridge: false,
          service_installed: false,
          service_running: false,
          service_path_mismatch: false,
          conflict_detected: false,
          conflict_detail: '',
          can_provision: true,
          can_repair: false,
          can_uninstall: false,
          can_switch_to_bundled: false,
          pending_upgrade: false,
          warnings: [],
          notice: '',
          progress: { action: 'idle', percent: 0, bytes_done: 0, bytes_total: 0, message: '', error: '', updated_at: '' },
        },
        expectedText: '一键初始化安装（UAC）',
      },
      {
        name: 'path_mismatch',
        runtime: {
          plugin_id: 'demo-sidecar',
          runtime_kind: 'sidecar_service',
          state: 'path_mismatch',
          source: 'configured',
          installed_version: '1.0.0',
          variant: 'upstream',
          managed_by_localbridge: false,
          service_installed: true,
          service_running: false,
          service_path_mismatch: true,
          conflict_detected: false,
          conflict_detail: '',
          can_provision: false,
          can_repair: true,
          can_uninstall: false,
          can_switch_to_bundled: false,
          pending_upgrade: false,
          warnings: ['Service path points elsewhere'],
          notice: '',
          progress: { action: 'idle', percent: 0, bytes_done: 0, bytes_total: 0, message: '', error: '', updated_at: '' },
        },
        expectedText: '修复服务路径与权限（UAC）',
      },
      {
        name: 'conflict',
        runtime: {
          plugin_id: 'demo-sidecar',
          runtime_kind: 'sidecar_service',
          state: 'conflict',
          source: 'external_nekodrop',
          installed_version: '1.0.0',
          variant: 'upstream',
          managed_by_localbridge: false,
          service_installed: true,
          service_running: true,
          service_path_mismatch: false,
          conflict_detected: true,
          conflict_detail: 'nekodrop.exe is running',
          can_provision: false,
          can_repair: false,
          can_uninstall: false,
          can_switch_to_bundled: false,
          pending_upgrade: false,
          warnings: [],
          notice: '',
          progress: { action: 'idle', percent: 0, bytes_done: 0, bytes_total: 0, message: '', error: '', updated_at: '' },
        },
        expectedText: 'nekodrop.exe is running',
      },
      {
        name: 'ready_managed',
        runtime: {
          plugin_id: 'demo-sidecar',
          runtime_kind: 'sidecar_service',
          state: 'ready',
          source: 'downloaded',
          installed_version: '1.3.0',
          variant: 'localbridge-patched',
          managed_by_localbridge: true,
          service_installed: true,
          service_running: true,
          service_path_mismatch: false,
          conflict_detected: false,
          conflict_detail: '',
          can_provision: true,
          can_repair: true,
          can_uninstall: true,
          can_switch_to_bundled: true,
          pending_upgrade: true,
          warnings: [],
          notice: 'Ready for use',
          progress: { action: 'idle', percent: 0, bytes_done: 0, bytes_total: 0, message: '', error: '', updated_at: '' },
        },
        expectedText: '卸载受管运行时',
      },
    ];

    for (const item of states) {
      (globalThis as Record<string, unknown>).fetch = vi.fn(async () =>
        new Response(JSON.stringify({ runtime: item.runtime }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        })
      );

      const root = new FakeNode('div');
      render(
        h(PluginRuntimeSection, {
          plugin: genericPlugin,
          locale: 'zh-CN',
          notify: () => {},
          openConfirm: () => {},
        }),
        root as unknown as Element
      );
      await flushMicrotasks();

      const fullText = textContent(root);
      expect(fullText).toContain(item.expectedText);
      const links = collectNodes(root, (n) => n.nodeName === 'a');
      expect(links.length).toBe(2);
      for (const a of links) {
        expect(a.attributes.target).toBe('_blank');
        expect(a.attributes.rel).toBe('noopener noreferrer');
      }
      if (item.name === 'ready_managed') {
        expect(fullText).toContain('切换为 LocalBridge 托管版本');
        expect(fullText).toContain('只读 ACL 保护');
        expect(fullText).toContain('解除 ACL 锁定');
        expect(fullText).toContain('升级随包新版运行时（UAC）');
      }
    }
  });

  it('renders Marketplace catalog entries, mirror drawer, and future upgrade badge in PluginsView', async () => {
    (globalThis as Record<string, unknown>).fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes('/api/v1/plugins/airdrop/runtime')) {
        return new Response(
          JSON.stringify({
            runtime: {
              plugin_id: 'airdrop',
              runtime_kind: 'sidecar_service',
              state: 'not_installed',
              source: '',
              installed_version: '',
              variant: '',
              managed_by_localbridge: false,
              service_installed: false,
              service_running: false,
              service_path_mismatch: false,
              conflict_detected: false,
              conflict_detail: '',
              can_provision: false,
              can_repair: false,
              can_uninstall: false,
              can_switch_to_bundled: false,
              pending_upgrade: false,
              warnings: [],
              notice: '',
              progress: { action: 'idle', percent: 0, bytes_done: 0, bytes_total: 0, message: '', error: '', updated_at: '' },
            },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } }
        );
      }
      if (url.includes('/api/v1/plugins/catalog')) {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'future-plugin',
                name: 'future-plugin',
                display_name: 'Future Companion',
                category: 'network',
                description: 'Upcoming capability',
                version: '2.0.0',
                tags: ['future'],
                license: 'MIT',
                compiled_in: false,
                release_page_url: 'https://github.com/XyUFlaW1eSs/LocalBridge/releases',
              },
            ],
            manifest_url: 'https://github.com/XyUFlaW1eSs/LocalBridge/releases/latest/download/plugins-manifest.json',
            mirror_base: 'https://gh-proxy.com/',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } }
        );
      }
      if (url.includes('/api/v1/plugins/market/settings')) {
        return new Response(
          JSON.stringify({
            settings: {
              manifest_url: 'https://github.com/XyUFlaW1eSs/LocalBridge/releases/latest/download/plugins-manifest.json',
              mirror_base: 'https://gh-proxy.com/',
              custom_sources: [],
            },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } }
        );
      }
      if (url.includes('/api/v1/plugins')) {
        return new Response(
          JSON.stringify({
            plugins: [
              {
                ...genericPlugin,
                id: 'airdrop',
                name: 'AirDrop',
                display_name: 'AirDrop 隔空投送',
                category: 'transfer',
                workspace_route: 'airdrop',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } }
        );
      }
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    });

    const notify = vi.fn();
    const root = new FakeNode('div');
    render(
      h(PluginsView, {
        routeHash: 'plugins',
        locale: 'zh-CN',
        lanBaseURL: '',
        settingsRevision: 0,
        airdropEnabled: false,
        notify,
        openConfirm: () => {},
        onNavigate: () => {},
        onBadgeChange: () => {},
        onConnectionChange: () => {},
        onSettingsSynced: () => {},
        onPluginsSynced: () => {},
      }),
      root as unknown as Element
    );
    await flushMicrotasks();

    const fullText = textContent(root);
    expect(fullText).toContain('AirDrop 隔空投送');
    expect(fullText).toContain('Future Companion');
    expect(fullText).toContain('需升级 LocalBridge / 敬请期待');

    // Toggle Mirror & Sources drawer open
    const marketBtns = collectNodes(
      root,
      (n) => n.nodeName === 'button' && textContent(n).includes('镜像与源设置')
    );
    expect(marketBtns.length).toBe(1);
    triggerClick(marketBtns[0]);
    await flushMicrotasks();
    expect(collectNodes(root, (n) => hasClass(n, 'plugins-market-drawer')).length).toBe(1);

    // Smart toggle UX: enabling runtime plugin when runtime is not ready opens detail modal focused on PluginRuntimeSection
    const switches = collectNodes(
      root,
      (n) => n.nodeName === 'input' && n.attributes.type === 'checkbox'
    );
    expect(switches.length).toBe(1);
    triggerChange(switches[0], true);
    await flushMicrotasks();
    expect(collectNodes(root, (n) => hasClass(n, 'plugin-detail-modal')).length).toBe(1);
    expect(collectNodes(root, (n) => hasClass(n, 'plugin-runtime-section') && hasClass(n, 'is-highlighted')).length).toBe(1);
    expect(notify).toHaveBeenCalledWith(expect.stringContaining('下载并初始化运行时'), 'info');
  });
});
