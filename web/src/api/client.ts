import type {
  ClipboardStatusResponse,
  QRPayload,
  ReceiveRecord,
  ReceiverInfo,
  SettingsPayload,
  SettingsView,
  ShareItem,
  UploadRecord,
} from '../types';
import { generateIdempotencyKey } from '../utils/format';

export class ApiError extends Error {
  status: number;
  requestId: string;

  constructor(message: string, status: number, requestId = '') {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.requestId = requestId;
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
    const msg = requestId ? `${baseMsg} · request_id ${requestId}` : baseMsg;
    throw new ApiError(msg, response.status, requestId);
  }
  return body as T;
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
