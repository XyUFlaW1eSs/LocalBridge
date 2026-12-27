import { useState } from 'preact/hooks';
import androidImg from '../assets/devices/android.jpg';
import ipadImg from '../assets/devices/ipad.jpg';
import iphoneImg from '../assets/devices/iphone.jpg';
import macImg from '../assets/devices/mac.jpg';
import otherImg from '../assets/devices/other.jpg';
import pcImg from '../assets/devices/pc.jpg';
import type { AirDropDeviceType } from '../types';

const DEVICE_ASSETS: Record<AirDropDeviceType, string> = {
  iphone: iphoneImg,
  ipad: ipadImg,
  mac: macImg,
  android: androidImg,
  other: otherImg,
  pc: pcImg,
};

export function normalizeAirDropDeviceType(raw?: string): AirDropDeviceType {
  const norm = (raw || '').trim().toLowerCase();
  if (
    norm === 'iphone' ||
    norm === 'ipad' ||
    norm === 'mac' ||
    norm === 'android' ||
    norm === 'other' ||
    norm === 'pc'
  ) {
    return norm;
  }
  return 'other';
}

interface DeviceAvatarProps {
  type?: string;
  size?: 'center' | 'peer';
  label?: string;
}

function FallbackDeviceGlyph({ kind }: { kind: AirDropDeviceType }) {
  switch (kind) {
    case 'mac':
      return (
        <svg class="device-avatar-fallback" viewBox="0 0 32 32" fill="none" aria-hidden="true">
          <defs>
            <linearGradient id="lb-mac-g" x1="6" y1="6" x2="26" y2="24" gradientUnits="userSpaceOnUse">
              <stop offset="0%" stop-color="#38bdf8" />
              <stop offset="100%" stop-color="#6366f1" />
            </linearGradient>
          </defs>
          <rect x="6" y="7" width="20" height="13" rx="2.5" fill="url(#lb-mac-g)" stroke="currentColor" stroke-width="1.5" />
          <path d="M3 22.5h26" stroke="currentColor" stroke-width="2" stroke-linecap="round" />
        </svg>
      );
    case 'ipad':
      return (
        <svg class="device-avatar-fallback" viewBox="0 0 32 32" fill="none" aria-hidden="true">
          <defs>
            <linearGradient id="lb-ipad-g" x1="5" y1="6" x2="27" y2="26" gradientUnits="userSpaceOnUse">
              <stop offset="0%" stop-color="#38bdf8" />
              <stop offset="100%" stop-color="#8b5cf6" />
            </linearGradient>
          </defs>
          <rect x="5" y="7" width="22" height="18" rx="3" fill="url(#lb-ipad-g)" stroke="currentColor" stroke-width="1.6" />
          <circle cx="8" cy="16" r="0.9" fill="#fff" opacity="0.8" />
        </svg>
      );
    case 'android':
      return (
        <svg class="device-avatar-fallback" viewBox="0 0 32 32" fill="none" aria-hidden="true">
          <defs>
            <linearGradient id="lb-and-g" x1="9" y1="4" x2="23" y2="28" gradientUnits="userSpaceOnUse">
              <stop offset="0%" stop-color="#34d399" />
              <stop offset="100%" stop-color="#0ea5e9" />
            </linearGradient>
          </defs>
          <rect x="9" y="4" width="14" height="24" rx="3" fill="url(#lb-and-g)" stroke="currentColor" stroke-width="1.6" />
          <circle cx="16" cy="7.2" r="0.9" fill="#0f172a" />
        </svg>
      );
    case 'pc':
      return (
        <svg class="device-avatar-fallback" viewBox="0 0 32 32" fill="none" aria-hidden="true">
          <defs>
            <linearGradient id="lb-pc-g" x1="5" y1="6" x2="27" y2="22" gradientUnits="userSpaceOnUse">
              <stop offset="0%" stop-color="#60a5fa" />
              <stop offset="100%" stop-color="#4f46e5" />
            </linearGradient>
          </defs>
          <rect x="5" y="6" width="22" height="15" rx="2.5" fill="url(#lb-pc-g)" stroke="currentColor" stroke-width="1.6" />
          <path d="M12 25h8M16 21v4" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" />
        </svg>
      );
    case 'other':
      return (
        <svg class="device-avatar-fallback" viewBox="0 0 32 32" fill="none" aria-hidden="true">
          <defs>
            <linearGradient id="lb-other-g" x1="6" y1="6" x2="26" y2="26" gradientUnits="userSpaceOnUse">
              <stop offset="0%" stop-color="#f59e0b" />
              <stop offset="100%" stop-color="#6366f1" />
            </linearGradient>
          </defs>
          <polygon points="16,4 26,10 26,22 16,28 6,22 6,10" fill="url(#lb-other-g)" stroke="currentColor" stroke-width="1.5" />
          <path d="M11.5 18a6.5 6.5 0 0 1 9 0" stroke="#fff" stroke-width="1.6" stroke-linecap="round" />
        </svg>
      );
    default:
      return (
        <svg class="device-avatar-fallback" viewBox="0 0 32 32" fill="none" aria-hidden="true">
          <defs>
            <linearGradient id="lb-iph-g" x1="9" y1="4" x2="23" y2="28" gradientUnits="userSpaceOnUse">
              <stop offset="0%" stop-color="#38bdf8" />
              <stop offset="100%" stop-color="#6366f1" />
            </linearGradient>
          </defs>
          <rect x="9" y="4" width="14" height="24" rx="3.4" fill="url(#lb-iph-g)" stroke="currentColor" stroke-width="1.6" />
          <rect x="13" y="6.2" width="6" height="1.5" rx="0.75" fill="#0f172a" />
        </svg>
      );
  }
}

export function DeviceAvatar({ type, size = 'peer', label }: DeviceAvatarProps) {
  const kind = normalizeAirDropDeviceType(type);
  const [imgFailed, setImgFailed] = useState(false);

  return (
    <span
      class={`device-avatar device-avatar-${size} device-avatar-${kind}`}
      data-device-type={kind}
    >
      {!imgFailed ? (
        <img
          src={DEVICE_ASSETS[kind]}
          alt={label || kind}
          class="device-avatar-img"
          draggable={false}
          onError={() => setImgFailed(true)}
        />
      ) : (
        <FallbackDeviceGlyph kind={kind} />
      )}
    </span>
  );
}
