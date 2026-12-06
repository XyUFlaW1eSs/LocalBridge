import { useCallback, useEffect, useState } from 'preact/hooks';
import { ApiError, fetchClipboardStatus } from '../api/client';
import type { ToolViewProps } from '../registry';
import type { ClipboardStatusState } from '../types';
import { t } from '../i18n/translations';
import { copyText } from '../utils/format';
import { Icon } from '../components/Icons';

export default function ClipboardView({
  locale,
  lanBaseURL,
  notify,
  onConnectionChange,
}: ToolViewProps) {
  const [clipboardStatus, setClipboardStatus] = useState<ClipboardStatusState>({
    state: 'loading',
  });

  const refreshClipboardStatus = useCallback(async () => {
    try {
      const data = await fetchClipboardStatus();
      setClipboardStatus({ state: 'ready', data });
      onConnectionChange('connected');
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        setClipboardStatus({ state: 'unauthorized', error: err.message });
        onConnectionChange('connected');
      } else {
        setClipboardStatus({
          state: 'unavailable',
          error: err instanceof Error ? err.message : String(err),
        });
        if (!(err instanceof ApiError)) {
          onConnectionChange('error');
        }
      }
    }
  }, [onConnectionChange]);

  useEffect(() => {
    void refreshClipboardStatus();
  }, [refreshClipboardStatus]);

  const lanBase = lanBaseURL || '';
  const displayBase = lanBase || 'http://<lan-ip>:<port>';
  const pushEndpoint = `${displayBase}/api/v1/clipboard`;
  const pullEndpoint = `${displayBase}/api/v1/clipboard/latest`;

  const handleCopy = async (value: string, successKey: 'copiedUrl' | 'clipboardEndpointCopied') => {
    const ok = await copyText(value);
    notify(t(locale, ok ? successKey : 'copyFailed'), ok ? 'success' : 'error');
  };

  const renderStatusPill = () => {
    switch (clipboardStatus.state) {
      case 'loading':
        return (
          <span class="status-pill status-neutral">
            {t(locale, 'clipboardStatusLoading')}
          </span>
        );
      case 'ready':
        return (
          <div class="status-pill-group">
            <span class="status-pill status-ok">
              {t(locale, 'clipboardStatusActive')}
            </span>
            <span
              class={
                clipboardStatus.data?.has_latest
                  ? 'status-pill status-active'
                  : 'status-pill status-neutral'
              }
            >
              {t(
                locale,
                clipboardStatus.data?.has_latest
                  ? 'clipboardStatusHasLatest'
                  : 'clipboardStatusEmpty'
              )}
            </span>
          </div>
        );
      case 'unauthorized':
        return (
          <span class="status-pill status-active">
            {t(locale, 'clipboardStatusAuthRequired')}
          </span>
        );
      case 'unavailable':
        return (
          <span class="status-pill status-danger">
            {t(locale, 'clipboardStatusUnavailable')}
          </span>
        );
    }
  };

  return (
    <div class="single-column-stage" data-view="clipboard">
      <header class="view-header">
        <div class="view-header-text">
          <h1 class="view-title">{t(locale, 'clipboardTitle')}</h1>
          <p class="view-subtitle">{t(locale, 'clipboardSubtitle')}</p>
        </div>
        <div class="view-header-actions">
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            onClick={() => void refreshClipboardStatus()}
          >
            <Icon name="refresh" className="icon-sm" />
            <span>{t(locale, 'refresh')}</span>
          </button>
        </div>
      </header>

      <section class="glass-card panel-card">
        <div class="panel-card-head">
          <div class="panel-title-wrap">
            <div class="file-avatar">
              <Icon name="clipboard" />
            </div>
            <div>
              <h2 class="panel-title">{t(locale, 'clipboardStatusTitle')}</h2>
              <p class="panel-desc">
                {clipboardStatus.state === 'unauthorized'
                  ? t(locale, 'clipboardStatusAuthDesc')
                  : clipboardStatus.state === 'unavailable'
                    ? t(locale, 'clipboardStatusUnavailableDesc')
                    : t(locale, 'clipboardPrivacyNote')}
              </p>
            </div>
          </div>
          {renderStatusPill()}
        </div>

        <div class="privacy-callout">
          <Icon name="shield" className="icon-sm" />
          <span>{t(locale, 'clipboardPrivacyNote')}</span>
        </div>
      </section>

      <section class="glass-card panel-card">
        <div class="panel-card-head">
          <div class="panel-title-wrap">
            <div class="file-avatar">
              <Icon name="wifi" />
            </div>
            <div>
              <h2 class="panel-title">{t(locale, 'clipboardLanCardTitle')}</h2>
              <p class="panel-desc">{t(locale, 'clipboardLanCardDesc')}</p>
            </div>
          </div>
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            disabled={!lanBase}
            onClick={() => void handleCopy(lanBase, 'copiedUrl')}
          >
            <Icon name="copy" className="icon-xs" />
            <span>{t(locale, 'copyUrl')}</span>
          </button>
        </div>
        <div class="url-box">
          <code class="mono-url">{lanBase || t(locale, 'lanLocalOnly')}</code>
        </div>
      </section>

      <section class="endpoints-section">
        <h2 class="group-heading">{t(locale, 'clipboardShortcutsTitle')}</h2>
        <div class="endpoints-grid">
          <article class="glass-card endpoint-card">
            <div class="endpoint-head">
              <span class="method-badge method-post">POST</span>
              <h3 class="endpoint-title">{t(locale, 'clipboardPushTitle')}</h3>
            </div>
            <p class="panel-desc">{t(locale, 'clipboardPushDesc')}</p>
            <div class="url-box">
              <code class="mono-url">{pushEndpoint}</code>
            </div>
            <div class="endpoint-hints">
              <code class="hint-code">{t(locale, 'clipboardPayloadHint')}</code>
              <code class="hint-code">{t(locale, 'clipboardAuthHint')}</code>
            </div>
            <div class="endpoint-footer">
              <button
                type="button"
                class="btn btn-primary btn-sm"
                onClick={() => void handleCopy(pushEndpoint, 'clipboardEndpointCopied')}
              >
                <Icon name="copy" className="icon-xs" />
                <span>{t(locale, 'clipboardCopyEndpoint')}</span>
              </button>
            </div>
          </article>

          <article class="glass-card endpoint-card">
            <div class="endpoint-head">
              <span class="method-badge method-get">GET</span>
              <h3 class="endpoint-title">{t(locale, 'clipboardPullTitle')}</h3>
            </div>
            <p class="panel-desc">{t(locale, 'clipboardPullDesc')}</p>
            <div class="url-box">
              <code class="mono-url">{pullEndpoint}</code>
            </div>
            <div class="endpoint-hints">
              <code class="hint-code">{t(locale, 'clipboardAuthHint')}</code>
            </div>
            <div class="endpoint-footer">
              <button
                type="button"
                class="btn btn-primary btn-sm"
                onClick={() => void handleCopy(pullEndpoint, 'clipboardEndpointCopied')}
              >
                <Icon name="copy" className="icon-xs" />
                <span>{t(locale, 'clipboardCopyEndpoint')}</span>
              </button>
            </div>
          </article>
        </div>
      </section>
    </div>
  );
}
