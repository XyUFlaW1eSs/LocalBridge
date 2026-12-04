import type { Locale, ToastMessage } from '../types';
import { t } from '../i18n/translations';
import { Icon } from './Icons';

interface ToastProps {
  toast: ToastMessage | null;
  locale: Locale;
  onDismiss: () => void;
}

export function Toast({ toast, locale, onDismiss }: ToastProps) {
  if (!toast) return null;
  const cls =
    toast.tone === 'error'
      ? 'glass-toast toast-error'
      : toast.tone === 'success'
        ? 'glass-toast toast-success'
        : 'glass-toast';

  return (
    <div id="notice" class={cls} role="status" aria-live="polite">
      <span class="toast-icon">
        <Icon name={toast.tone === 'error' ? 'alert' : 'check'} />
      </span>
      <span class="toast-text">{toast.text}</span>
      <button
        type="button"
        class="toast-close"
        aria-label={t(locale, 'close')}
        onClick={onDismiss}
      >
        <Icon name="close" />
      </button>
    </div>
  );
}
