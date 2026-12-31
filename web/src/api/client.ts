import type {
  AirDropRestoreResult,
  AirDropStatus,
  AirDropTransfer,
  BrandInfo,
  ClipboardStatusResponse,
  MarketSettings,
  PluginCatalogResponse,
  PluginItem,
  PluginRuntimeStatus,
  PluginSortMode,
  PrivilegeServiceStatus,
  ProcBridgeProcess,
  ProcBridgeRule,
  ProcBridgeStatus,
  ProcBridgeTrafficLogConfig,
  ProcBridgeTrafficSummary,
  ProcBridgeUpstream,
  QRPayload,
  ReceiveRecord,
  ReceiverInfo,
  ServiceStartupMode,
  SettingsPayload,
  SettingsView,
  ShareItem,
  UploadRecord,
} from '../types';
import { generateIdempotencyKey } from '../utils/format';

export class ApiError extends Error {
  status: number;
  requestId: string;
  code: string;

  constructor(message: string, status: number, requestId = '', code = '') {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.requestId = requestId;
    this.code = code;
  }
}

export async function apiFetch<T = unknown>(path: string, options: RequestInit = {}): Promise<T> {
  const response = await fetch(path, options);
  const requestId = response.headers.get('X-Request-ID') || '';
  let body: Record<string, unknown> = {};
  try {
    body = (await response.json()) as Record<string, unknown>;
  } catch {
    // Empty or non-JSON response
  }
  if (!response.ok) {
    const baseMsg = typeof body.error === 'string' && body.error ? body.error : response.statusText;
    const code = typeof body.code === 'string' ? body.code : '';
    const msg = requestId ? `${baseMsg} · request_id ${requestId}` : baseMsg;
    throw new ApiError(msg, response.status, requestId, code);
  }
  return body as T;
}

export function fetchBrand(): Promise<BrandInfo> {
  return apiFetch('/api/v1/system/brand');
}

export function fetchPrivilegeService(): Promise<PrivilegeServiceStatus> {
  return apiFetch('/api/v1/system/service');
}

export function installPrivilegeService(
  startupMode: ServiceStartupMode
): Promise<PrivilegeServiceStatus> {
  return apiFetch('/api/v1/system/service/install', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ startup_mode: startupMode }),
  });
}

export function uninstallPrivilegeService(): Promise<PrivilegeServiceStatus> {
  return apiFetch('/api/v1/system/service/uninstall', { method: 'POST' });
}

export function startPrivilegeService(): Promise<PrivilegeServiceStatus> {
  return apiFetch('/api/v1/system/service/start', { method: 'POST' });
}

export function stopPrivilegeService(): Promise<PrivilegeServiceStatus> {
  return apiFetch('/api/v1/system/service/stop', { method: 'POST' });
}

export function setPrivilegeServiceMode(
  startupMode: ServiceStartupMode
): Promise<PrivilegeServiceStatus> {
  return apiFetch('/api/v1/system/service/mode', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ startup_mode: startupMode }),
  });
}

export function pickReceiveDir(): Promise<{ selected: boolean; path: string }> {
  return apiFetch('/api/v1/settings/pick-receive-dir', { method: 'POST' });
}

export function saveReceiveAs(
  receiveId: string
): Promise<{ selected: boolean; receive: ReceiveRecord }> {
  return apiFetch(`/api/v1/files/receives/${encodeURIComponent(receiveId)}/save-as`, {
    method: 'POST',
  });
}

export function fetchShares(): Promise<{ shares: ShareItem[] }> {
  return apiFetch('/api/v1/files/shares');
}

export function fetchShareQR(shareId: string): Promise<QRPayload> {
  return apiFetch(`/api/v1/files/shares/${encodeURIComponent(shareId)}/qr`);
}

export function deleteShare(shareId: string): Promise<void> {
  return apiFetch(`/api/v1/files/shares/${encodeURIComponent(shareId)}`, { method: 'DELETE' });
}

export function clearAllShares(): Promise<void> {
  return apiFetch('/api/v1/files/shares', { method: 'DELETE' });
}

export function uploadBrowserShare(
  files: File[],
  onProgress?: (percent: number) => void
): Promise<ShareItem> {
  return new Promise((resolve, reject) => {
    const form = new FormData();
    for (const file of files) {
      form.append('files', file, file.name);
    }

    const xhr = new XMLHttpRequest();
    xhr.open('POST', '/api/v1/files/browser-shares');
    xhr.setRequestHeader('Idempotency-Key', generateIdempotencyKey());

    xhr.upload.onprogress = (event) => {
      if (event.lengthComputable && event.total > 0 && onProgress) {
        const pct = Math.min(100, Math.round((event.loaded / event.total) * 100));
        onProgress(pct);
      }
    };

    xhr.onload = () => {
      const requestId = xhr.getResponseHeader('X-Request-ID') || '';
      let parsed: Record<string, unknown> = {};
      try {
        parsed = JSON.parse(xhr.responseText || '{}') as Record<string, unknown>;
      } catch {
        // Ignore invalid JSON
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        if (onProgress) onProgress(100);
        resolve(parsed as unknown as ShareItem);
      } else {
        const baseMsg =
          typeof parsed.error === 'string' && parsed.error
            ? parsed.error
            : xhr.statusText || 'Upload failed';
        const msg = requestId ? `${baseMsg} · request_id ${requestId}` : baseMsg;
        reject(new ApiError(msg, xhr.status, requestId));
      }
    };

    xhr.onerror = () => {
      reject(new ApiError('Network error while uploading files', 0));
    };

    xhr.send(form);
  });
}

export function fetchReceives(): Promise<{ receives: ReceiveRecord[]; uploads: UploadRecord[] }> {
  return apiFetch('/api/v1/files/receives');
}

export function clearAllReceives(): Promise<void> {
  return apiFetch('/api/v1/files/receives', { method: 'DELETE' });
}

export function deleteReceiveRecord(receiveId: string): Promise<void> {
  return apiFetch(`/api/v1/files/receives/${encodeURIComponent(receiveId)}`, { method: 'DELETE' });
}

export function approveUpload(uploadId: string): Promise<void> {
  return apiFetch(`/api/v1/files/uploads/${encodeURIComponent(uploadId)}/approve`, { method: 'POST' });
}

export function rejectUpload(uploadId: string): Promise<void> {
  return apiFetch(`/api/v1/files/uploads/${encodeURIComponent(uploadId)}/reject`, { method: 'POST' });
}

export async function fetchActiveReceiver(): Promise<ReceiverInfo> {
  try {
    return await apiFetch<ReceiverInfo>('/api/v1/files/receivers/active');
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) {
      return apiFetch<ReceiverInfo>('/api/v1/files/receivers/ensure', { method: 'POST' });
    }
    throw err;
  }
}

export function fetchActiveReceiverQR(): Promise<QRPayload> {
  return apiFetch('/api/v1/files/receivers/active/qr');
}

export function fetchClipboardStatus(): Promise<ClipboardStatusResponse> {
  return apiFetch('/api/v1/clipboard/status');
}

export function fetchSettings(): Promise<SettingsView> {
  return apiFetch('/api/v1/settings');
}

export function applyRuntimeSettings(payload: SettingsPayload): Promise<SettingsView> {
  return apiFetch('/api/v1/settings/runtime', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
}

export function saveSettings(payload: SettingsPayload): Promise<SettingsView> {
  return apiFetch('/api/v1/settings', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
}

export function discardRuntimeSettings(): Promise<SettingsView> {
  return apiFetch('/api/v1/settings/runtime/discard', { method: 'POST' });
}

export function resetRuntimeSettings(): Promise<SettingsView> {
  return apiFetch('/api/v1/settings/runtime/reset', { method: 'POST' });
}

export function fetchPlugins(sort: PluginSortMode = 'custom'): Promise<{ plugins: PluginItem[] }> {
  return apiFetch(`/api/v1/plugins?sort=${encodeURIComponent(sort)}`);
}

export function reorderPlugins(order: string[]): Promise<{ plugins: PluginItem[] }> {
  return apiFetch('/api/v1/plugins/order', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ order }),
  });
}

export function togglePlugin(id: string, enabled: boolean): Promise<{ plugin: PluginItem }> {
  return apiFetch(`/api/v1/plugins/${encodeURIComponent(id)}/toggle`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ enabled }),
  });
}

export function updatePluginConfig(
  id: string,
  config: Record<string, unknown>
): Promise<{ plugin: PluginItem }> {
  return apiFetch(`/api/v1/plugins/${encodeURIComponent(id)}/config`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ config }),
  });
}

export function resetPluginConfig(id: string): Promise<{ plugin: PluginItem }> {
  return apiFetch(`/api/v1/plugins/${encodeURIComponent(id)}/config/reset`, {
    method: 'POST',
  });
}

export function recordPluginUsage(id: string): Promise<{ plugin: PluginItem }> {
  return apiFetch(`/api/v1/plugins/${encodeURIComponent(id)}/usage`, {
    method: 'POST',
  });
}

export function fetchMarketSettings(): Promise<{ settings: MarketSettings }> {
  return apiFetch('/api/v1/plugins/market/settings');
}

export function updateMarketSettings(settings: MarketSettings): Promise<{ settings: MarketSettings }> {
  return apiFetch('/api/v1/plugins/market/settings', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(settings),
  });
}

export function fetchPluginCatalog(): Promise<PluginCatalogResponse> {
  return apiFetch('/api/v1/plugins/catalog');
}

export function refreshPluginCatalog(): Promise<PluginCatalogResponse> {
  return apiFetch('/api/v1/plugins/catalog/refresh', { method: 'POST' });
}

export function fetchPluginRuntime(id: string): Promise<{ runtime: PluginRuntimeStatus }> {
  return apiFetch(`/api/v1/plugins/${encodeURIComponent(id)}/runtime`);
}

export function downloadPluginRuntime(
  id: string,
  payload: {
    manifest_url?: string;
    mirror_base?: string;
    download_url?: string;
    expected_sha256?: string;
  } = {}
): Promise<{ runtime: PluginRuntimeStatus }> {
  return apiFetch(`/api/v1/plugins/${encodeURIComponent(id)}/runtime/download`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
}

export function importPluginRuntime(
  id: string,
  file: File,
  expectedSha256?: string,
  onProgress?: (percent: number) => void
): Promise<{ runtime: PluginRuntimeStatus }> {
  return new Promise((resolve, reject) => {
    const form = new FormData();
    form.append('file', file, file.name);
    if (expectedSha256 && expectedSha256.trim()) {
      form.append('expected_sha256', expectedSha256.trim());
    }

    const xhr = new XMLHttpRequest();
    xhr.open('POST', `/api/v1/plugins/${encodeURIComponent(id)}/runtime/import`);

    xhr.upload.onprogress = (event) => {
      if (event.lengthComputable && event.total > 0 && onProgress) {
        onProgress(Math.min(100, Math.round((event.loaded / event.total) * 100)));
      }
    };

    xhr.onload = () => {
      const requestId = xhr.getResponseHeader('X-Request-ID') || '';
      let parsed: Record<string, unknown> = {};
      try {
        parsed = JSON.parse(xhr.responseText || '{}') as Record<string, unknown>;
      } catch {
        // Ignore invalid JSON
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        if (onProgress) onProgress(100);
        resolve(parsed as unknown as { runtime: PluginRuntimeStatus });
      } else {
        const baseMsg =
          typeof parsed.error === 'string' && parsed.error
            ? parsed.error
            : xhr.statusText || 'Runtime import failed';
        const code = typeof parsed.code === 'string' ? parsed.code : '';
        const msg = requestId ? `${baseMsg} · request_id ${requestId}` : baseMsg;
        reject(new ApiError(msg, xhr.status, requestId, code));
      }
    };

    xhr.onerror = () => {
      reject(new ApiError('Network error while importing runtime package', 0));
    };

    xhr.send(form);
  });
}

export function provisionPluginRuntime(
  id: string,
  payload: { force_takeover?: boolean } = {}
): Promise<{ runtime: PluginRuntimeStatus }> {
  return apiFetch(`/api/v1/plugins/${encodeURIComponent(id)}/runtime/provision`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
}

export function repairPluginRuntime(id: string): Promise<{ runtime: PluginRuntimeStatus }> {
  return apiFetch(`/api/v1/plugins/${encodeURIComponent(id)}/runtime/repair`, {
    method: 'POST',
  });
}

export function startPluginRuntimeService(id: string): Promise<{ runtime: PluginRuntimeStatus }> {
  return apiFetch(`/api/v1/plugins/${encodeURIComponent(id)}/runtime/start-service`, {
    method: 'POST',
  });
}

export function uninstallPluginRuntime(
  id: string,
  payload: { delete_files?: boolean; force?: boolean } = {}
): Promise<{ runtime: PluginRuntimeStatus }> {
  return apiFetch(`/api/v1/plugins/${encodeURIComponent(id)}/runtime/uninstall`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
}

export function fetchAirDropStatus(): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/status');
}

export function refreshAirDropStatus(): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/refresh', { method: 'POST' });
}

export function setAirDropDiscoverable(
  mode: 'everyone' | 'off',
  durationSeconds = 0
): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/discoverable', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ mode, duration_seconds: durationSeconds }),
  });
}

export function scanAirDropWiFi(ssid = ''): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/wifi/scan', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(ssid ? { ssid } : {}),
  });
}

export function connectAirDropWiFi(payload: {
  ssid: string;
  password?: string;
  auto?: boolean;
  hidden?: boolean;
}): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/wifi/connect', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
}

export function disconnectAirDropWiFi(): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/wifi/disconnect', { method: 'POST' });
}

export function forgetAirDropWiFi(ssid: string): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/wifi/forget', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ssid }),
  });
}

export function setAirDropWiFiAuto(ssid: string, on: boolean): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/wifi/auto', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ssid, on }),
  });
}

export function sendAirDropQueuedFiles(
  peerId: string,
  fileIds: string[]
): Promise<{ transfers: AirDropTransfer[]; status: AirDropStatus }> {
  return apiFetch('/api/v1/airdrop/send', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ peer_id: peerId, file_ids: fileIds }),
  });
}

export function sendAirDropUpload(
  peerId: string,
  files: File[],
  onProgress?: (percent: number) => void
): Promise<{ transfers: AirDropTransfer[]; status: AirDropStatus }> {
  return new Promise((resolve, reject) => {
    const form = new FormData();
    if (peerId) {
      form.append('peer_id', peerId);
    }
    for (const file of files) {
      form.append('files', file, file.name);
    }

    const xhr = new XMLHttpRequest();
    xhr.open('POST', '/api/v1/airdrop/send');

    xhr.upload.onprogress = (event) => {
      if (event.lengthComputable && event.total > 0 && onProgress) {
        onProgress(Math.min(100, Math.round((event.loaded / event.total) * 100)));
      }
    };

    xhr.onload = () => {
      const requestId = xhr.getResponseHeader('X-Request-ID') || '';
      let parsed: Record<string, unknown> = {};
      try {
        parsed = JSON.parse(xhr.responseText || '{}') as Record<string, unknown>;
      } catch {
        // Ignore non-JSON body
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        if (onProgress) onProgress(100);
        resolve(parsed as { transfers: AirDropTransfer[]; status: AirDropStatus });
      } else {
        const baseMsg =
          typeof parsed.error === 'string' && parsed.error
            ? parsed.error
            : xhr.statusText || 'AirDrop send failed';
        const msg = requestId ? `${baseMsg} · request_id ${requestId}` : baseMsg;
        reject(new ApiError(msg, xhr.status, requestId));
      }
    };

    xhr.onerror = () => {
      reject(new ApiError('Network error while staging AirDrop upload', 0));
    };

    xhr.send(form);
  });
}

export function clearAirDropQueue(): Promise<{ queued_files: unknown[] }> {
  return apiFetch('/api/v1/airdrop/queue', { method: 'DELETE' });
}

export function decideAirDropReceive(
  id: string,
  action: 'accept' | 'decline'
): Promise<{ transfer: AirDropTransfer; status: AirDropStatus }> {
  return apiFetch(`/api/v1/airdrop/receive/${encodeURIComponent(id)}/decision`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ action }),
  });
}

export function resetAirDropDriver(): Promise<{ restore: AirDropRestoreResult; status: AirDropStatus }> {
  return apiFetch('/api/v1/airdrop/reset', { method: 'POST' });
}

export function setAirDropPeerDeviceType(
  peerId: string,
  name: string,
  deviceType: string
): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/peer/profile', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ peer_id: peerId, name, device_type: deviceType }),
  });
}

export function setAirDropMode(mode: 'ondemand' | 'concurrent'): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/mode', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ mode }),
  });
}

export function setAirDropIdentityMode(payload: {
  apple_id_enabled?: boolean;
  receive_mode?: 'everyone' | 'contacts';
}): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/identity/mode', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
}

export function startAppleIDSignIn(
  email: string,
  password: string,
  options?: {
    region?: 'cn' | 'global';
    country_code?: string;
    client_profile?: 'auto' | 'macos-akd' | 'macos-akd-27' | 'icloud-15' | 'itunes';
  }
): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/identity/signin', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      email,
      password,
      region: options?.region,
      country_code: options?.country_code,
      client_profile: options?.client_profile && options.client_profile !== 'auto' ? options.client_profile : undefined,
    }),
  });
}

export function submitAppleIDCode(code: string): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/identity/code', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ code }),
  });
}

export function cancelAppleIDSignIn(): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/identity/cancel', { method: 'POST' });
}

export function refreshAppleIdentity(): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/identity/refresh', { method: 'POST' });
}

export function signOutAppleIdentity(): Promise<AirDropStatus> {
  return apiFetch('/api/v1/airdrop/identity/signout', { method: 'POST' });
}

export function importMacAppleIdentity(payload: {
  folder?: string;
  passphrase?: string;
  contacts_file?: string;
  files?: {
    certificate: File;
    key: File;
    record: File;
    contacts?: File | null;
  };
}): Promise<AirDropStatus> {
  if (payload.files) {
    const form = new FormData();
    form.append('certificate', payload.files.certificate, payload.files.certificate.name);
    form.append('key', payload.files.key, payload.files.key.name);
    form.append('record', payload.files.record, payload.files.record.name);
    if (payload.files.contacts) {
      form.append('contacts', payload.files.contacts, payload.files.contacts.name);
    }
    if (payload.passphrase) {
      form.append('passphrase', payload.passphrase);
    }
    return apiFetch('/api/v1/airdrop/identity/import-mac', {
      method: 'POST',
      body: form,
    });
  }
  return apiFetch('/api/v1/airdrop/identity/import-mac', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      folder: payload.folder || '',
      passphrase: payload.passphrase || '',
      contacts_file: payload.contacts_file || '',
    }),
  });
}

export function importAppleContacts(fileOrPath: File | string): Promise<AirDropStatus> {
  if (typeof fileOrPath === 'string') {
    return apiFetch('/api/v1/airdrop/identity/import-contacts', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: fileOrPath }),
    });
  }
  const form = new FormData();
  form.append('file', fileOrPath, fileOrPath.name);
  return apiFetch('/api/v1/airdrop/identity/import-contacts', {
    method: 'POST',
    body: form,
  });
}

// ── ProcBridge Per-Process Proxy API ─────────────────────────────────────────

export function fetchProcBridgeStatus(): Promise<ProcBridgeStatus> {
  return apiFetch('/api/v1/procbridge/status');
}

export function startProcBridgeSidecar(elevate = false): Promise<{ ok: boolean }> {
  return apiFetch('/api/v1/procbridge/sidecar/start', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ elevate }),
  });
}

export function stopProcBridgeSidecar(): Promise<{ ok: boolean }> {
  return apiFetch('/api/v1/procbridge/sidecar/stop', { method: 'POST' });
}

export function startProcBridgeEngine(): Promise<{ ok: boolean }> {
  return apiFetch('/api/v1/procbridge/engine/start', { method: 'POST' });
}

export function stopProcBridgeEngine(): Promise<{ ok: boolean }> {
  return apiFetch('/api/v1/procbridge/engine/stop', { method: 'POST' });
}

export function reloadProcBridgeEngine(): Promise<{ ok: boolean }> {
  return apiFetch('/api/v1/procbridge/engine/reload', { method: 'POST' });
}

export function elevateProcBridge(): Promise<{ ok: boolean }> {
  return apiFetch('/api/v1/procbridge/engine/elevate', { method: 'POST' });
}

export function createProcBridgeRule(rule: Partial<ProcBridgeRule>): Promise<{ rules: ProcBridgeRule[] }> {
  return apiFetch('/api/v1/procbridge/rules', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(rule),
  });
}

export function updateProcBridgeRule(id: string, rule: ProcBridgeRule): Promise<{ rules: ProcBridgeRule[] }> {
  return apiFetch(`/api/v1/procbridge/rules/${encodeURIComponent(id)}`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(rule),
  });
}

export function deleteProcBridgeRule(id: string): Promise<{ rules: ProcBridgeRule[] }> {
  return apiFetch(`/api/v1/procbridge/rules/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}

export function createProcBridgeUpstream(up: Partial<ProcBridgeUpstream>): Promise<{ upstreams: ProcBridgeUpstream[] }> {
  return apiFetch('/api/v1/procbridge/upstreams', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(up),
  });
}

export function deleteProcBridgeUpstream(id: string): Promise<{ upstreams: ProcBridgeUpstream[] }> {
  return apiFetch(`/api/v1/procbridge/upstreams/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}

export function testProcBridgeUpstream(id: string): Promise<{ ok: boolean; latency_ms: number; error?: string }> {
  return apiFetch(`/api/v1/procbridge/upstreams/${encodeURIComponent(id)}/test`, {
    method: 'POST',
  });
}

export function fetchProcBridgeProcesses(): Promise<{ processes: ProcBridgeProcess[] }> {
  return apiFetch('/api/v1/procbridge/processes');
}

export function fetchProcBridgeTraffic(): Promise<ProcBridgeTrafficSummary> {
  return apiFetch('/api/v1/procbridge/traffic');
}

export function updateProcBridgeTrafficConfig(
  cfg: ProcBridgeTrafficLogConfig
): Promise<ProcBridgeTrafficSummary> {
  return apiFetch('/api/v1/procbridge/traffic/config', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(cfg),
  });
}
