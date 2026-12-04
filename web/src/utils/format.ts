import type { Locale, ReceiveGroup, ReceiveRecord, ShareItem, UploadRecord } from '../types';
import type { TranslationKey } from '../i18n/translations';

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '0 B';
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  if (bytes < 1048576) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1073741824) return `${(bytes / 1048576).toFixed(1)} MB`;
  return `${(bytes / 1073741824).toFixed(2)} GB`;
}

export function formatDateTime(value: string | undefined, locale: Locale): string {
  if (!value) return '—';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return '—';
  try {
    return date.toLocaleString(locale === 'en' ? 'en-US' : 'zh-CN', {
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
    });
  } catch {
    return date.toLocaleString();
  }
}

export function generateIdempotencyKey(): string {
  return `gui-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

export function sessionKey(item: { session_id?: string; upload_id?: string; id: string }): string {
  return item.session_id || `legacy-${item.upload_id || item.id}`;
}

function itemTimestamp(value?: string): number {
  if (!value) return 0;
  const ms = new Date(value).getTime();
  return Number.isNaN(ms) ? 0 : ms;
}

export function deriveSessionStatus(uploads: UploadRecord[], receives: ReceiveRecord[]): string {
  const statuses = [...uploads.map((u) => u.status), ...receives.map(() => 'completed')];
  const unique = new Set(statuses);
  if (unique.size === 0) return 'completed';
  if (unique.size === 1) return [...unique][0];
  return 'mixed';
}

export function groupReceiveSessions(
  receives: ReceiveRecord[],
  uploads: UploadRecord[]
): ReceiveGroup[] {
  const map = new Map<string, { id: string; uploads: UploadRecord[]; receives: ReceiveRecord[] }>();
  const ensure = (id: string) => {
    let entry = map.get(id);
    if (!entry) {
      entry = { id, uploads: [], receives: [] };
      map.set(id, entry);
    }
    return entry;
  };

  const completedUploadIds = new Set(receives.map((r) => r.upload_id).filter(Boolean));
  for (const r of receives) {
    ensure(sessionKey(r)).receives.push(r);
  }
  for (const u of uploads) {
    if (u.status === 'completed' && completedUploadIds.has(u.id)) {
      continue;
    }
    ensure(sessionKey(u)).uploads.push(u);
  }

  return [...map.values()]
    .map((group) => {
      const sortedUploads = [...group.uploads].sort(
        (a, b) => itemTimestamp(b.updated_at || b.created_at) - itemTimestamp(a.updated_at || a.created_at)
      );
      const sortedReceives = [...group.receives].sort(
        (a, b) => itemTimestamp(b.completed_at || b.created_at) - itemTimestamp(a.completed_at || a.created_at)
      );
      const latestTime = Math.max(
        0,
        ...sortedUploads.map((u) => itemTimestamp(u.updated_at || u.created_at)),
        ...sortedReceives.map((r) => itemTimestamp(r.completed_at || r.created_at))
      );
      const totalSize =
        sortedUploads.reduce((sum, u) => sum + u.size, 0) +
        sortedReceives.reduce((sum, r) => sum + r.size, 0);
      return {
        id: group.id,
        uploads: sortedUploads,
        receives: sortedReceives,
        latestTime,
        totalSize,
        totalCount: sortedUploads.length + sortedReceives.length,
        status: deriveSessionStatus(sortedUploads, sortedReceives),
      };
    })
    .sort((a, b) => b.latestTime - a.latestTime);
}

export function sharePrimaryTitle(share: ShareItem): { primary: string; extraCount: number } {
  if (!share.files || share.files.length === 0) {
    return { primary: share.id, extraCount: 0 };
  }
  return {
    primary: share.files[0].name,
    extraCount: Math.max(0, share.files.length - 1),
  };
}

export function shareTotalSize(share: ShareItem): number {
  return (share.files || []).reduce((sum, f) => sum + f.size, 0);
}

export function statusLabelKey(status: string, kind: 'share' | 'upload' | 'receive'): TranslationKey | null {
  switch (status) {
    case 'active':
      return kind === 'share' ? 'statusActiveShare' : 'statusActiveUpload';
    case 'pending':
      return 'statusPending';
    case 'completed':
      return 'statusCompleted';
    case 'failed':
      return 'statusFailed';
    case 'rejected':
      return 'statusRejected';
    case 'mixed':
      return 'statusMixed';
    case 'expired':
      return 'statusExpired';
    default:
      return null;
  }
}

export function statusTone(status: string): 'ok' | 'active' | 'danger' | 'neutral' {
  switch (status) {
    case 'completed':
    case 'active':
      return status === 'active' ? 'active' : 'ok';
    case 'pending':
      return 'active';
    case 'failed':
    case 'rejected':
    case 'expired':
      return 'danger';
    default:
      return 'neutral';
  }
}

export async function copyText(text: string): Promise<boolean> {
  if (!text) return false;
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fallback below
  }
  try {
    const area = document.createElement('textarea');
    area.value = text;
    area.setAttribute('readonly', '');
    area.className = 'visually-hidden';
    document.body.appendChild(area);
    area.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(area);
    return ok;
  } catch {
    return false;
  }
}
