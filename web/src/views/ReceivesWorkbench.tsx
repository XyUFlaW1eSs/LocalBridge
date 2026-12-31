import { useMemo, useState } from 'preact/hooks';
import {
  approveUpload,
  clearAllReceives,
  deleteReceiveRecord,
  rejectUpload,
  saveReceiveAs,
} from '../api/client';
import { t } from '../i18n/translations';
import type {
  ConfirmDialogOptions,
  Locale,
  QRPayload,
  ReceiveRecord,
  ReceiverInfo,
  UploadRecord,
} from '../types';
import {
  copyText,
  formatBytes,
  formatDateTime,
  groupReceiveSessions,
  statusLabelKey,
  statusTone,
} from '../utils/format';
import { Icon } from '../components/Icons';

export interface ReceivesWorkbenchProps {
  locale: Locale;
  receives: ReceiveRecord[];
  uploads: UploadRecord[];
  receiver: ReceiverInfo | null;
  receiveQR: QRPayload | null;
  getQrStamp: (url: string) => number;
  notify: (text: string, tone?: 'info' | 'success' | 'error') => void;
  openConfirm: (options: ConfirmDialogOptions) => void;
  refreshAll: () => Promise<void>;
  onReceivesCleared: () => void;
}

export function ReceivesWorkbench({
  locale,
  receives,
  uploads,
  receiver,
  receiveQR,
  getQrStamp,
  notify,
  openConfirm,
  refreshAll,
  onReceivesCleared,
}: ReceivesWorkbenchProps) {
  const [openSessionId, setOpenSessionId] = useState<string | null>(null);
  const [clearing, setClearing] = useState(false);
  const [busyUploadId, setBusyUploadId] = useState<string | null>(null);

  const pendingUploads = useMemo(
    () => uploads.filter((u) => u.status === 'pending'),
    [uploads]
  );

  const groups = useMemo(
    () => groupReceiveSessions(receives, uploads),
    [receives, uploads]
  );

  const receiverUrl = receiver?.url || '';
  const receiverUsable = Boolean(receiverUrl);
  const activeQr = receiverUsable ? receiveQR : null;

  const handleCopyReceiveUrl = async () => {
    if (!receiverUrl) return;
    const ok = await copyText(receiverUrl);
    notify(
      t(locale, ok ? 'receiveUrlCopied' : 'receiveUrlCopyFailed'),
      ok ? 'success' : 'error'
    );
  };

  const handleSaveReceiveAs = async (receiveId: string) => {
    try {
      const res = await saveReceiveAs(receiveId);
      if (res.selected) {
        notify(t(locale, 'receiveSaveAsSuccess', { name: res.receive?.name || '' }), 'success');
        await refreshAll();
      }
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    }
  };

  const handleClearReceives = () => {
    if (clearing) return;
    openConfirm({
      title: t(locale, 'receiveClearAllTitle'),
      description: t(locale, 'receiveClearAllDesc'),
      confirmLabel: t(locale, 'receiveClearAllConfirm'),
      tone: 'danger',
      onConfirm: async () => {
        setClearing(true);
        try {
          await clearAllReceives();
          onReceivesCleared();
          setOpenSessionId(null);
          notify(t(locale, 'receivesClearedNotice'), 'success');
        } catch (err) {
          notify(err instanceof Error ? err.message : String(err), 'error');
        } finally {
          setClearing(false);
        }
      },
    });
  };

  const handleApprove = async (uploadId: string) => {
    setBusyUploadId(uploadId);
    try {
      await approveUpload(uploadId);
      await refreshAll();
      notify(t(locale, 'approveSuccess'), 'success');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusyUploadId(null);
    }
  };

  const handleReject = async (uploadId: string) => {
    setBusyUploadId(uploadId);
    try {
      await rejectUpload(uploadId);
      await refreshAll();
      notify(t(locale, 'rejectSuccess'), 'info');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusyUploadId(null);
    }
  };

  const handleDeleteReceive = async (receiveId: string) => {
    try {
      await deleteReceiveRecord(receiveId);
      await refreshAll();
      notify(t(locale, 'receiveDeleted'), 'success');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    }
  };

  return (
    <div class="workbench-grid" data-view="receives">
      <div class="workbench-master">
        <header class="view-header">
          <div class="view-header-text">
            <h1 class="view-title">{t(locale, 'receivesTitle')}</h1>
            <p class="view-subtitle">{t(locale, 'receivesSubtitle')}</p>
          </div>
          <div class="view-header-actions">
            <button
              id="refresh-receives"
              type="button"
              class="btn btn-secondary btn-sm"
              onClick={() => void refreshAll()}
            >
              <Icon name="refresh" className="icon-sm" />
              <span>{t(locale, 'refresh')}</span>
            </button>
            <button
              id="clear-receives"
              type="button"
              class="btn btn-danger-ghost btn-sm"
              disabled={clearing || (receives.length === 0 && uploads.length === 0)}
              onClick={handleClearReceives}
            >
              <Icon name="trash" className="icon-sm" />
              <span>{t(locale, 'clearAll')}</span>
            </button>
          </div>
        </header>

        {pendingUploads.length > 0 && (
          <section class="pending-card glass-island" aria-live="polite">
            <div class="pending-head">
              <div class="pending-badge">
                <Icon name="shield" className="icon-sm" />
              </div>
              <div>
                <h2 class="pending-title">
                  {t(locale, 'pendingApprovalsTitle', { count: pendingUploads.length })}
                </h2>
                <p class="pending-subtitle">{t(locale, 'pendingApprovalsSubtitle')}</p>
              </div>
            </div>
            <div class="pending-list">
              {pendingUploads.map((upload) => {
                const isBusy = busyUploadId === upload.id;
                return (
                  <div key={upload.id} class="pending-item">
                    <div class="pending-item-info">
                      <span class="pending-file-name" title={upload.name}>
                        {upload.name}
                      </span>
                      <span class="card-meta">
                        {formatBytes(upload.size)}
                        <span class="meta-dot" aria-hidden="true">·</span>
                        {t(locale, 'updatedAt', {
                          time: formatDateTime(upload.updated_at || upload.created_at, locale),
                        })}
                      </span>
                    </div>
                    <div class="pending-item-actions">
                      <button
                        type="button"
                        class="btn btn-primary btn-sm"
                        data-approve-upload={upload.id}
                        disabled={isBusy}
                        onClick={() => void handleApprove(upload.id)}
                      >
                        <Icon name="check" className="icon-xs" />
                        <span>{t(locale, 'approveAction')}</span>
                      </button>
                      <button
                        type="button"
                        class="btn btn-danger-ghost btn-sm"
                        data-reject-upload={upload.id}
                        disabled={isBusy}
                        onClick={() => void handleReject(upload.id)}
                      >
                        <Icon name="close" className="icon-xs" />
                        <span>{t(locale, 'rejectAction')}</span>
                      </button>
                    </div>
                  </div>
                );
              })}
            </div>
          </section>
        )}

        <div class="card-stack">
          {groups.length === 0 ? (
            <div class="empty-state glass-card">
              <div class="empty-icon">
                <Icon name="inbox" />
              </div>
              <p class="empty-title">{t(locale, 'receivesEmptyTitle')}</p>
              <p class="empty-desc">{t(locale, 'receivesEmptyDesc')}</p>
            </div>
          ) : (
            groups.map((group) => {
              const isOpen = openSessionId === group.id;
              const sKey = statusLabelKey(group.status, 'receive');
              const tone = statusTone(group.status);
              const firstFile =
                group.uploads[0]?.name || group.receives[0]?.name || group.id;
              const extraCount = Math.max(0, group.totalCount - 1);

              return (
                <article key={group.id} class="session-card glass-card">
                  <button
                    type="button"
                    class="session-toggle"
                    data-open-session={group.id}
                    aria-expanded={isOpen}
                    aria-label={t(locale, isOpen ? 'sessionCollapse' : 'sessionExpand')}
                    onClick={() =>
                      setOpenSessionId((prev) => (prev === group.id ? null : group.id))
                    }
                  >
                    <div class="card-main">
                      <div class="file-avatar file-avatar-receive">
                        <Icon name="download" />
                      </div>
                      <div class="card-copy">
                        <div class="card-title-row">
                          <span class="card-title" title={firstFile}>
                            {firstFile}
                          </span>
                          {extraCount > 0 && (
                            <span class="count-chip">
                              {t(locale, 'moreFilesBadge', { count: extraCount })}
                            </span>
                          )}
                        </div>
                        <div class="card-meta">
                          <span>{t(locale, 'fileCount', { count: group.totalCount })}</span>
                          <span class="meta-dot" aria-hidden="true">·</span>
                          <span>{formatBytes(group.totalSize)}</span>
                          <span class="meta-dot" aria-hidden="true">·</span>
                          <span>
                            {t(locale, 'updatedAt', {
                              time: formatDateTime(
                                new Date(group.latestTime).toISOString(),
                                locale
                              ),
                            })}
                          </span>
                        </div>
                      </div>
                    </div>
                    <div class="card-actions">
                      <span class={`status-pill status-${tone}`}>
                        {sKey ? t(locale, sKey) : group.status}
                      </span>
                      <span class="chevron-icon">
                        <Icon name={isOpen ? 'chevronUp' : 'chevronDown'} className="icon-sm" />
                      </span>
                    </div>
                  </button>

                  {isOpen && (
                    <div class="session-details">
                      {group.uploads.map((upload) => {
                        const pct = upload.size
                          ? Math.min(100, Math.round((upload.received_bytes / upload.size) * 100))
                          : 0;
                        const uKey = statusLabelKey(upload.status, 'upload');
                        const uTone = statusTone(upload.status);
                        const isBusy = busyUploadId === upload.id;

                        return (
                          <div key={upload.id} class="session-item">
                            <div class="session-item-row">
                              <div class="session-item-copy">
                                <div class="session-item-title">{upload.name}</div>
                                <div class="card-meta">
                                  <span>
                                    {formatBytes(upload.received_bytes)} / {formatBytes(upload.size)}
                                  </span>
                                  <span class="meta-dot" aria-hidden="true">·</span>
                                  <span>
                                    {t(locale, 'updatedAt', {
                                      time: formatDateTime(upload.updated_at, locale),
                                    })}
                                  </span>
                                </div>
                                <progress class="upload-progress" max={100} value={pct} />
                              </div>
                              <div class="card-actions">
                                <span class={`status-pill status-${uTone}`}>
                                  {uKey ? t(locale, uKey) : upload.status}
                                </span>
                                {upload.status === 'pending' && (
                                  <>
                                    <button
                                      type="button"
                                      class="btn btn-primary btn-xs"
                                      disabled={isBusy}
                                      onClick={() => void handleApprove(upload.id)}
                                    >
                                      {t(locale, 'approveAction')}
                                    </button>
                                    <button
                                      type="button"
                                      class="btn btn-danger-ghost btn-xs"
                                      disabled={isBusy}
                                      onClick={() => void handleReject(upload.id)}
                                    >
                                      {t(locale, 'rejectAction')}
                                    </button>
                                  </>
                                )}
                              </div>
                            </div>
                            {upload.error && (
                              <div class="item-error">
                                {t(locale, 'failureReason', { reason: upload.error })}
                              </div>
                            )}
                          </div>
                        );
                      })}

                      {group.receives.map((rec) => (
                        <div key={rec.id} class="session-item">
                          <div class="session-item-row">
                            <div class="session-item-copy">
                              <div class="session-item-title">{rec.name}</div>
                              <div class="card-meta">
                                <span>{formatBytes(rec.size)}</span>
                                <span class="meta-dot" aria-hidden="true">·</span>
                                <span>
                                  {t(locale, 'completedAt', {
                                    time: formatDateTime(rec.completed_at, locale),
                                  })}
                                </span>
                              </div>
                              {rec.sha256 && (
                                <div class="file-item-sha">
                                  <code>SHA-256: {rec.sha256}</code>
                                </div>
                              )}
                            </div>
                            <div class="card-actions">
                              <span class="status-pill status-ok">
                                {t(locale, 'statusCompleted')}
                              </span>
                              <button
                                type="button"
                                class="btn btn-secondary btn-xs"
                                data-save-as-receive={rec.id}
                                onClick={() => void handleSaveReceiveAs(rec.id)}
                              >
                                {t(locale, 'receiveSaveAsAction')}
                              </button>
                              <button
                                type="button"
                                class="btn btn-icon-subtle btn-danger-icon"
                                data-delete-receive={rec.id}
                                aria-label={t(locale, 'deleteAction')}
                                title={t(locale, 'deleteAction')}
                                onClick={() => void handleDeleteReceive(rec.id)}
                              >
                                <Icon name="trash" className="icon-sm" />
                              </button>
                            </div>
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </article>
              );
            })
          )}
        </div>
      </div>

      <aside class="workbench-inspector" aria-label={t(locale, 'mobileStageTitle')}>
        <div class="inspector-card glass-island">
          <div class="inspector-head">
            <div class="inspector-head-label">
              <Icon name="qr" className="icon-sm" />
              <span>{t(locale, 'mobileStageTitle')}</span>
            </div>
          </div>
          <p class="inspector-lead">{t(locale, 'mobileStageDesc')}</p>

          <div class="qr-stage">
            {activeQr ? (
              <div class="qr-frame">
                <img
                  class="qr-image"
                  alt={t(locale, 'mobileStageQrAlt')}
                  src={`/api/v1/files/receivers/active/qr.png?ts=${getQrStamp(activeQr.url)}`}
                />
              </div>
            ) : (
              <div class="qr-placeholder">
                <Icon name="qr" className="icon-lg" />
                <span>
                  {receiverUsable
                    ? t(locale, 'mobileStageQrUnavailable')
                    : t(locale, 'mobileStageNoLan')}
                </span>
              </div>
            )}
            <p class="qr-hint">{t(locale, 'offlineQrHint')}</p>
            {activeQr?.expires_at && (
              <p class="qr-expiry">
                {t(locale, 'expiresAt', {
                  time: formatDateTime(activeQr.expires_at, locale),
                })}
              </p>
            )}
          </div>

          <div class="url-box">
            {receiverUsable ? (
              <a
                class="receive-link mono-url"
                href={receiverUrl}
                target="_blank"
                rel="noopener noreferrer"
              >
                {receiverUrl}
              </a>
            ) : (
              <span class="receive-link unavailable">{t(locale, 'mobileStageNoLan')}</span>
            )}
          </div>

          <div class="inspector-actions">
            <button
              type="button"
              class="btn btn-primary btn-full"
              data-copy-receive
              disabled={!receiverUsable}
              onClick={() => void handleCopyReceiveUrl()}
            >
              <Icon name="copy" className="icon-sm" />
              <span>{t(locale, 'copyUrl')}</span>
            </button>
          </div>
        </div>
      </aside>
    </div>
  );
}
