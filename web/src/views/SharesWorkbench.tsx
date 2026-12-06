import { useEffect, useRef, useState } from 'preact/hooks';
import { clearAllShares, deleteShare, uploadBrowserShare } from '../api/client';
import { t } from '../i18n/translations';
import type { ConfirmDialogOptions, Locale, QRPayload, ShareItem } from '../types';
import {
  copyText,
  formatBytes,
  formatDateTime,
  sharePrimaryTitle,
  shareTotalSize,
  statusLabelKey,
  statusTone,
} from '../utils/format';
import { Icon } from '../components/Icons';

export interface SharesWorkbenchProps {
  locale: Locale;
  lanBaseURL: string;
  lanNotice: string;
  shares: ShareItem[];
  shareQRs: Record<string, QRPayload>;
  getQrStamp: (url: string) => number;
  notify: (text: string, tone?: 'info' | 'success' | 'error') => void;
  openConfirm: (options: ConfirmDialogOptions) => void;
  ensureShareQR: (shareId: string) => Promise<QRPayload | null>;
  onShareCreated: (share: ShareItem) => Promise<void>;
  onShareDeleted: (shareId: string) => void;
  onSharesCleared: () => void;
}

export function SharesWorkbench({
  locale,
  lanBaseURL,
  lanNotice,
  shares,
  shareQRs,
  getQrStamp,
  notify,
  openConfirm,
  ensureShareQR,
  onShareCreated,
  onShareDeleted,
  onSharesCleared,
}: SharesWorkbenchProps) {
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [dragActive, setDragActive] = useState(false);
  const [uploadingCount, setUploadingCount] = useState(0);
  const [uploadPercent, setUploadPercent] = useState(0);
  const [showSha, setShowSha] = useState(false);
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const lanBase = lanBaseURL || '';
  const lanUsable = Boolean(lanBase);

  // Auto-select first share when current selection disappears or on first load
  useEffect(() => {
    if (shares.length === 0) {
      if (selectedId !== null) setSelectedId(null);
      return;
    }
    if (!selectedId || !shares.some((item) => item.id === selectedId)) {
      setSelectedId(shares[0].id);
    }
  }, [shares, selectedId]);

  // Fetch QR metadata for selected share whenever needed
  useEffect(() => {
    if (!selectedId || !lanUsable) return;
    if (!shareQRs[selectedId]) {
      void ensureShareQR(selectedId);
    }
  }, [selectedId, lanUsable, shareQRs, ensureShareQR]);

  const selectedShare = shares.find((item) => item.id === selectedId) ?? null;
  const selectedQR = selectedShare ? shareQRs[selectedShare.id] ?? null : null;

  const handleFiles = async (fileList: File[]) => {
    if (!fileList.length || uploadingCount > 0) return;
    setUploadingCount(fileList.length);
    setUploadPercent(0);
    try {
      const created = await uploadBrowserShare(fileList, (percent) => {
        setUploadPercent(percent);
      });
      await onShareCreated(created);
      setSelectedId(created.id);
      notify(t(locale, 'shareCreated'), 'success');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setUploadingCount(0);
      setUploadPercent(0);
    }
  };

  const handleCopyShareUrl = async (shareId: string) => {
    const qr = shareQRs[shareId] || (await ensureShareQR(shareId));
    if (!qr?.url) {
      notify(t(locale, 'inspectorNoLanUrl'), 'error');
      return;
    }
    const ok = await copyText(qr.url);
    notify(t(locale, ok ? 'copiedUrl' : 'copyFailed'), ok ? 'success' : 'error');
  };

  const handleDeleteShare = async (shareId: string) => {
    try {
      await deleteShare(shareId);
      onShareDeleted(shareId);
      notify(t(locale, 'shareDeleted'), 'success');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    }
  };

  const handleClearAll = () => {
    if (shares.length === 0) return;
    openConfirm({
      title: t(locale, 'shareClearAllTitle'),
      description: t(locale, 'shareClearAllDesc'),
      confirmLabel: t(locale, 'shareClearAllConfirm'),
      tone: 'danger',
      onConfirm: async () => {
        try {
          await clearAllShares();
          onSharesCleared();
          setSelectedId(null);
          notify(t(locale, 'sharesCleared'), 'success');
        } catch (err) {
          notify(err instanceof Error ? err.message : String(err), 'error');
        }
      },
    });
  };

  const isUploading = uploadingCount > 0;

  return (
    <div class="workbench-grid" data-view="shares">
      <div class="workbench-master">
        <header class="view-header">
          <div class="view-header-text">
            <h1 class="view-title">{t(locale, 'sharesTitle')}</h1>
            <p class="view-subtitle">{t(locale, 'sharesSubtitle')}</p>
          </div>
          <div class="view-header-actions">
            <button
              id="clear-shares"
              type="button"
              class="btn btn-danger-ghost btn-sm"
              disabled={shares.length === 0}
              onClick={handleClearAll}
            >
              <Icon name="trash" className="icon-sm" />
              <span>{t(locale, 'clearAll')}</span>
            </button>
          </div>
        </header>

        <label
          id="dropzone"
          class={dragActive ? 'dropzone glass-card dropzone-dragover' : 'dropzone glass-card'}
          onDragEnter={(e) => {
            e.preventDefault();
            setDragActive(true);
          }}
          onDragOver={(e) => {
            e.preventDefault();
            setDragActive(true);
          }}
          onDragLeave={(e) => {
            const target = e.currentTarget;
            if (!target.contains(e.relatedTarget as Node | null)) {
              setDragActive(false);
            }
          }}
          onDrop={(e) => {
            e.preventDefault();
            setDragActive(false);
            const dropped = e.dataTransfer?.files ? Array.from(e.dataTransfer.files) : [];
            void handleFiles(dropped);
          }}
        >
          <input
            ref={fileInputRef}
            id="file-input"
            class="visually-hidden"
            type="file"
            multiple
            disabled={isUploading}
            onChange={(e) => {
              const input = e.currentTarget;
              const picked = input.files ? Array.from(input.files) : [];
              input.value = '';
              void handleFiles(picked);
            }}
          />
          <div class="dropzone-inner">
            <div class="dropzone-badge">
              <Icon name="upload" />
            </div>
            <div class="dropzone-copy">
              <strong class="dropzone-title">
                {isUploading
                  ? t(locale, 'dropzoneUploading', {
                      count: uploadingCount,
                      percent: uploadPercent,
                    })
                  : t(locale, 'dropzoneTitle')}
              </strong>
              <span class="dropzone-desc">{t(locale, 'dropzoneDesc')}</span>
            </div>
          </div>
          {isUploading && (
            <progress
              class="upload-progress dropzone-progress"
              max={100}
              value={uploadPercent}
            />
          )}
        </label>

        {lanNotice && (
          <div class="inline-banner glass-card" role="note">
            <Icon name="wifi" className="icon-sm banner-icon" />
            <span>{lanNotice}</span>
          </div>
        )}

        <div class="card-stack">
          {shares.length === 0 ? (
            <div class="empty-state glass-card">
              <div class="empty-icon">
                <Icon name="upload" />
              </div>
              <p class="empty-title">{t(locale, 'sharesEmptyTitle')}</p>
              <p class="empty-desc">{t(locale, 'sharesEmptyDesc')}</p>
            </div>
          ) : (
            shares.map((share) => {
              const isSelected = share.id === selectedId;
              const { primary, extraCount } = sharePrimaryTitle(share);
              const total = shareTotalSize(share);
              const sKey = statusLabelKey(share.status, 'share');
              const tone = statusTone(share.status);

              return (
                <article
                  key={share.id}
                  class={
                    isSelected
                      ? 'share-card glass-card card-selected'
                      : 'share-card glass-card'
                  }
                  onClick={() => setSelectedId(share.id)}
                >
                  <div class="card-main">
                    <div class="file-avatar">
                      <Icon name="file" />
                    </div>
                    <div class="card-copy">
                      <div class="card-title-row">
                        <span class="card-title" title={primary}>
                          {primary}
                        </span>
                        {extraCount > 0 && (
                          <span class="count-chip">
                            {t(locale, 'moreFilesBadge', { count: extraCount })}
                          </span>
                        )}
                      </div>
                      <div class="card-meta">
                        <span>{t(locale, 'fileCount', { count: share.files.length })}</span>
                        <span class="meta-dot" aria-hidden="true">·</span>
                        <span>{formatBytes(total)}</span>
                        <span class="meta-dot" aria-hidden="true">·</span>
                        <span>
                          {t(locale, 'createdAt', {
                            time: formatDateTime(share.created_at, locale),
                          })}
                        </span>
                      </div>
                    </div>
                  </div>
                  <div class="card-actions" onClick={(e) => e.stopPropagation()}>
                    <span class={`status-pill status-${tone}`}>
                      {sKey ? t(locale, sKey) : share.status}
                    </span>
                    {lanUsable ? (
                      <button
                        type="button"
                        class="btn btn-secondary btn-xs"
                        data-copy={share.id}
                        onClick={() => void handleCopyShareUrl(share.id)}
                      >
                        <Icon name="copy" className="icon-xs" />
                        <span>{t(locale, 'copyUrl')}</span>
                      </button>
                    ) : (
                      <span class="status-pill status-danger">
                        {t(locale, 'lanUnavailableBadge')}
                      </span>
                    )}
                    <button
                      type="button"
                      class="btn btn-icon-subtle btn-danger-icon"
                      data-delete={share.id}
                      aria-label={t(locale, 'clearAction')}
                      title={t(locale, 'clearAction')}
                      onClick={() => void handleDeleteShare(share.id)}
                    >
                      <Icon name="trash" className="icon-sm" />
                    </button>
                  </div>
                </article>
              );
            })
          )}
        </div>
      </div>

      <aside class="workbench-inspector" aria-label={t(locale, 'inspectorTitle')}>
        <div class="inspector-card glass-island">
          <div class="inspector-head">
            <div class="inspector-head-label">
              <Icon name="qr" className="icon-sm" />
              <span>{t(locale, 'inspectorTitle')}</span>
            </div>
            {lanBase && (
              <span class="mono-chip" title={lanBase}>
                {lanBase}
              </span>
            )}
          </div>

          {!selectedShare ? (
            <div class="inspector-empty">
              <div class="empty-icon empty-icon-lg">
                <Icon name="qr" />
              </div>
              <p class="empty-title">{t(locale, 'inspectorEmptyTitle')}</p>
              <p class="empty-desc">{t(locale, 'inspectorEmptyDesc')}</p>
              <div class="inspector-lan-summary">
                <span class="meta-label">{t(locale, 'lanCurrentAddress')}</span>
                <code class="mono-url">{lanBase || t(locale, 'lanLocalOnly')}</code>
              </div>
            </div>
          ) : (
            <div class="inspector-body">
              <div class="qr-stage">
                {selectedQR && lanUsable ? (
                  <div class="qr-frame">
                    <img
                      class="qr-image"
                      alt={t(locale, 'inspectorQrAlt')}
                      src={`/api/v1/files/shares/${encodeURIComponent(selectedShare.id)}/qr.png?ts=${getQrStamp(selectedQR.url)}`}
                    />
                  </div>
                ) : (
                  <div class="qr-placeholder">
                    <Icon name="qr" className="icon-lg" />
                    <span>
                      {lanUsable
                        ? t(locale, 'inspectorGeneratingUrl')
                        : t(locale, 'inspectorNoLanUrl')}
                    </span>
                  </div>
                )}
                <p class="qr-hint">{t(locale, 'offlineQrHint')}</p>
                {selectedQR?.expires_at && (
                  <p class="qr-expiry">
                    {t(locale, 'expiresAt', {
                      time: formatDateTime(selectedQR.expires_at, locale),
                    })}
                  </p>
                )}
              </div>

              <div class="url-box">
                <code class="mono-url">
                  {selectedQR?.url ||
                    (lanUsable
                      ? t(locale, 'inspectorGeneratingUrl')
                      : t(locale, 'inspectorNoLanUrl'))}
                </code>
              </div>

              <div class="inspector-actions">
                <button
                  type="button"
                  class="btn btn-primary btn-full"
                  disabled={!lanUsable}
                  onClick={() => void handleCopyShareUrl(selectedShare.id)}
                >
                  <Icon name="copy" className="icon-sm" />
                  <span>{t(locale, 'copyUrl')}</span>
                </button>
                <button
                  type="button"
                  class="btn btn-danger-ghost"
                  onClick={() => void handleDeleteShare(selectedShare.id)}
                >
                  <Icon name="trash" className="icon-sm" />
                  <span>{t(locale, 'clearAction')}</span>
                </button>
              </div>

              <div class="inspector-files">
                <div class="inspector-files-head">
                  <span class="section-label">
                    {t(locale, 'inspectorFilesTitle', {
                      count: selectedShare.files.length,
                    })}
                  </span>
                  <button
                    type="button"
                    class="link-btn"
                    onClick={() => setShowSha((prev) => !prev)}
                  >
                    {t(locale, showSha ? 'hideSha256' : 'showSha256')}
                  </button>
                </div>
                <ul class="file-list">
                  {selectedShare.files.map((file) => (
                    <li key={file.id} class="file-item">
                      <div class="file-item-top">
                        <span class="file-item-name" title={file.name}>
                          {file.name}
                        </span>
                        <span class="file-item-size">{formatBytes(file.size)}</span>
                      </div>
                      <div class="file-item-meta">{file.mime_type}</div>
                      {showSha && file.sha256 && (
                        <div class="file-item-sha">
                          <code>SHA-256: {file.sha256}</code>
                        </div>
                      )}
                    </li>
                  ))}
                </ul>
              </div>
            </div>
          )}
        </div>
      </aside>
    </div>
  );
}
