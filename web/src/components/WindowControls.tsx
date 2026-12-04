import type { JSX } from 'preact';
import { t } from '../i18n/translations';
import type { Locale } from '../types';
import { startWindowResize, type ResizeEdge } from '../utils/desktop';
import { Icon } from './Icons';

interface WindowControlsProps {
  isMaximized: boolean;
  locale: Locale;
  onMinimize: () => void;
  onToggleMaximize: () => void;
  onClose: () => void;
}

export function WindowControls({
  isMaximized,
  locale,
  onMinimize,
  onToggleMaximize,
  onClose,
}: WindowControlsProps) {
  const maxLabel = t(locale, isMaximized ? 'windowRestore' : 'windowMaximize');

  return (
    <div
      class="window-controls-pill glass-pill"
      role="group"
      aria-label={t(locale, 'windowControlsLabel')}
      data-no-drag="true"
    >
      <button
        type="button"
        class="window-ctrl-btn"
        aria-label={t(locale, 'windowMinimize')}
        title={t(locale, 'windowMinimize')}
        data-no-drag="true"
        onClick={onMinimize}
      >
        <Icon name="windowMinimize" className="window-ctrl-icon" />
      </button>

      <button
        type="button"
        class="window-ctrl-btn"
        aria-label={maxLabel}
        title={maxLabel}
        data-no-drag="true"
        onClick={onToggleMaximize}
      >
        <Icon
          name={isMaximized ? 'windowRestore' : 'windowMaximize'}
          className="window-ctrl-icon"
        />
      </button>

      <button
        type="button"
        class="window-ctrl-btn window-ctrl-close"
        aria-label={t(locale, 'windowClose')}
        title={t(locale, 'windowClose')}
        data-no-drag="true"
        onClick={onClose}
      >
        <Icon name="windowClose" className="window-ctrl-icon" />
      </button>
    </div>
  );
}

interface TopResizeHandlesProps {
  isMaximized: boolean;
}

export function TopResizeHandles({ isMaximized }: TopResizeHandlesProps) {
  if (isMaximized) {
    return null;
  }

  const handleResize =
    (edge: ResizeEdge) => (e: JSX.TargetedMouseEvent<HTMLDivElement>) => {
      if (e.button !== 0) return;
      e.preventDefault();
      e.stopPropagation();
      startWindowResize(edge);
    };

  return (
    <>
      <div
        class="window-resize-handle window-resize-n"
        aria-hidden="true"
        data-no-drag="true"
        onMouseDown={handleResize('n')}
      />
      <div
        class="window-resize-handle window-resize-nw"
        aria-hidden="true"
        data-no-drag="true"
        onMouseDown={handleResize('nw')}
      />
      <div
        class="window-resize-handle window-resize-ne"
        aria-hidden="true"
        data-no-drag="true"
        onMouseDown={handleResize('ne')}
      />
    </>
  );
}
