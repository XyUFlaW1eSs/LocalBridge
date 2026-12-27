export const OPEN_PLUGIN_MODAL_KEY = 'lb.openPluginModal';

let memoryPendingModal: string | null = null;

export function requestOpenPluginModal(pluginId: string): void {
  const clean = pluginId.trim();
  if (!clean) return;
  memoryPendingModal = clean;
  try {
    if (typeof window !== 'undefined' && window.sessionStorage) {
      window.sessionStorage.setItem(OPEN_PLUGIN_MODAL_KEY, clean);
    }
  } catch {
    // Fallback to in-memory variable in restricted WebView contexts
  }
}

export function consumePendingPluginModal(): string | null {
  let val = memoryPendingModal;
  memoryPendingModal = null;
  try {
    if (typeof window !== 'undefined' && window.sessionStorage) {
      const stored = window.sessionStorage.getItem(OPEN_PLUGIN_MODAL_KEY);
      if (stored) {
        val = stored;
      }
      window.sessionStorage.removeItem(OPEN_PLUGIN_MODAL_KEY);
    }
  } catch {
    // Ignore storage errors
  }
  return val;
}
