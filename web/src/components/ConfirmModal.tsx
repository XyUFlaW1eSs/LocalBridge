import { useEffect, useState } from 'preact/hooks';
import type { ConfirmDialogOptions, Locale } from '../types';
import { t } from '../i18n/translations';
import { Icon } from './Icons';

interface ConfirmModalProps {
  dialog: ConfirmDialogOptions | null;
  locale: Locale;
  onClose: () => void;
}

export function ConfirmModal({ dialog, locale, onClose }: ConfirmModalProps) {
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!dialog) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !busy) {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [dialog, busy, onClose]);

  if (!dialog) return null;

  const handleConfirm = async () => {
    if (busy) return;
    setBusy(true);
    try {
      await dialog.onConfirm();
      onClose();
    } finally {
      setBusy(false);
    }
  };

  return (
    <div
      class="modal-backdrop"
      role="presentation"
      onClick={(event) => {
        if (event.target === event.currentTarget && !busy) {
          onClose();
        }
      }}
    >
      <div
        class="glass-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="confirm-modal-title"
        aria-describedby="confirm-modal-desc"
      >
        <div class="modal-header">
          <div class={dialog.tone === 'danger' ? 'modal-icon modal-icon-danger' : 'modal-icon'}>
            <Icon name="alert" />
          </div>
          <div class="modal-titles">
            <h2 id="confirm-modal-title" class="modal-title">
              {dialog.title}
            </h2>
            <p id="confirm-modal-desc" class="modal-desc">
              {dialog.description}
            </p>
          </div>
        </div>
        <div class="modal-actions">
          <button
            type="button"
            class="btn btn-secondary"
            disabled={busy}
            onClick={onClose}
          >
            {dialog.cancelLabel || t(locale, 'cancel')}
          </button>
          <button
            type="button"
            class={dialog.tone === 'danger' ? 'btn btn-danger-solid' : 'btn btn-primary'}
            disabled={busy}
            onClick={handleConfirm}
          >
            {dialog.confirmLabel}
          </button>
        </div>
      </div>
    </div>
  );
}
