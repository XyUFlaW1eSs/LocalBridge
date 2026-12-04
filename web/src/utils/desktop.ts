export type ResizeEdge = 'n' | 's' | 'e' | 'w' | 'ne' | 'nw' | 'se' | 'sw';

export interface DesktopWindowState {
  maximized: boolean;
}

export interface DesktopBridgeWindow {
  __LOCALBRIDGE_DESKTOP__?: boolean;
  __LOCALBRIDGE_WINDOW_STATE__?: DesktopWindowState;
  __localbridgeWindowMinimize?: () => Promise<void> | void;
  __localbridgeWindowToggleMaximize?: () => Promise<boolean> | boolean;
  __localbridgeWindowClose?: () => Promise<void> | void;
  __localbridgeWindowIsMaximized?: () => Promise<boolean> | boolean;
  __localbridgeWindowStartDrag?: () => Promise<void> | void;
  __localbridgeWindowStartResize?: (edge: ResizeEdge) => Promise<void> | void;
}

function getBridgeWindow(win?: DesktopBridgeWindow | null): DesktopBridgeWindow | null {
  if (win !== undefined) {
    return win;
  }
  if (typeof window === 'undefined') {
    return null;
  }
  return window as unknown as DesktopBridgeWindow;
}

export function isDesktopHost(win?: DesktopBridgeWindow | null): boolean {
  const target = getBridgeWindow(win);
  return Boolean(
    target &&
      target.__LOCALBRIDGE_DESKTOP__ === true &&
      typeof target.__localbridgeWindowClose === 'function'
  );
}

export function getInitialMaximized(win?: DesktopBridgeWindow | null): boolean {
  const target = getBridgeWindow(win);
  return Boolean(target?.__LOCALBRIDGE_WINDOW_STATE__?.maximized);
}

export function minimizeWindow(win?: DesktopBridgeWindow | null): void {
  const target = getBridgeWindow(win);
  void target?.__localbridgeWindowMinimize?.();
}

export async function toggleMaximizeWindow(win?: DesktopBridgeWindow | null): Promise<boolean> {
  const target = getBridgeWindow(win);
  if (!target?.__localbridgeWindowToggleMaximize) {
    return false;
  }
  try {
    return Boolean(await target.__localbridgeWindowToggleMaximize());
  } catch {
    return getInitialMaximized(target);
  }
}

export function closeWindow(win?: DesktopBridgeWindow | null): void {
  const target = getBridgeWindow(win);
  void target?.__localbridgeWindowClose?.();
}

export function startWindowDrag(win?: DesktopBridgeWindow | null): void {
  const target = getBridgeWindow(win);
  void target?.__localbridgeWindowStartDrag?.();
}

export function startWindowResize(edge: ResizeEdge, win?: DesktopBridgeWindow | null): void {
  const target = getBridgeWindow(win);
  void target?.__localbridgeWindowStartResize?.(edge);
}

export async function queryWindowMaximized(win?: DesktopBridgeWindow | null): Promise<boolean> {
  const target = getBridgeWindow(win);
  if (!target?.__localbridgeWindowIsMaximized) {
    return getInitialMaximized(target);
  }
  try {
    return Boolean(await target.__localbridgeWindowIsMaximized());
  } catch {
    return getInitialMaximized(target);
  }
}

export function subscribeWindowMaximized(onChange: (maximized: boolean) => void): () => void {
  if (typeof window === 'undefined' || !isDesktopHost()) {
    return () => {};
  }
  let active = true;
  const onEvent = (event: Event) => {
    const custom = event as CustomEvent<DesktopWindowState>;
    if (active && typeof custom.detail?.maximized === 'boolean') {
      onChange(custom.detail.maximized);
    }
  };
  window.addEventListener('localbridge:window-state', onEvent);
  void queryWindowMaximized().then((maximized) => {
    if (active) {
      onChange(maximized);
    }
  });
  return () => {
    active = false;
    window.removeEventListener('localbridge:window-state', onEvent);
  };
}

const INTERACTIVE_SELECTOR =
  'button, a, input, select, textarea, label, [role="button"], [data-no-drag]';

export function shouldIgnoreDragTarget(target: EventTarget | null): boolean {
  if (!target || typeof target !== 'object') {
    return false;
  }
  const el = target as {
    closest?: (selector: string) => unknown;
    parentElement?: { closest?: (selector: string) => unknown } | null;
  };
  if (typeof el.closest === 'function') {
    return Boolean(el.closest(INTERACTIVE_SELECTOR));
  }
  if (el.parentElement && typeof el.parentElement.closest === 'function') {
    return Boolean(el.parentElement.closest(INTERACTIVE_SELECTOR));
  }
  return false;
}

export interface DragClickEvent {
  button: number;
  screenX: number;
  screenY: number;
  now?: number;
}

export interface DragClickTracker {
  handleMouseDown: (event: DragClickEvent) => 'ignore' | 'drag' | 'toggle-maximize';
  reset: () => void;
}

/**
 * Distinguishes single-click window drag from rapid double-click maximize/restore
 * even when Win32 ReleaseCapture absorbs Chromium's native dblclick event.
 */
export function createDragBarClickTracker(
  doubleClickMs = 500,
  maxDistancePx = 6
): DragClickTracker {
  let lastTime = 0;
  let lastX = 0;
  let lastY = 0;

  return {
    handleMouseDown(event: DragClickEvent): 'ignore' | 'drag' | 'toggle-maximize' {
      if (event.button !== 0) {
        return 'ignore';
      }
      const now = event.now ?? Date.now();
      const dt = now - lastTime;
      const dx = Math.abs(event.screenX - lastX);
      const dy = Math.abs(event.screenY - lastY);

      if (lastTime > 0 && dt >= 0 && dt <= doubleClickMs && dx <= maxDistancePx && dy <= maxDistancePx) {
        lastTime = 0;
        return 'toggle-maximize';
      }

      lastTime = now;
      lastX = event.screenX;
      lastY = event.screenY;
      return 'drag';
    },
    reset() {
      lastTime = 0;
    },
  };
}
