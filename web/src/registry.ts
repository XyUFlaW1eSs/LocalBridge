import type { ComponentType } from 'preact';
import type { IconName } from './components/Icons';
import type { TranslationKey } from './i18n/translations';
import type {
  ConfirmDialogOptions,
  ConnectionState,
  Locale,
  RouteHash,
  SettingsView,
} from './types';

export interface ToolBadgeContext {
  pendingApprovals: number;
  activeTransfers: number;
  hasUnsavedSettings: boolean;
}

export interface ToolViewProps {
  routeHash: RouteHash;
  locale: Locale;
  lanBaseURL: string;
  settingsRevision: number;
  notify: (text: string, tone?: 'info' | 'success' | 'error') => void;
  openConfirm: (options: ConfirmDialogOptions) => void;
  onNavigate: (hash: RouteHash) => void;
  onBadgeChange: (patch: Partial<ToolBadgeContext>) => void;
  onConnectionChange: (state: ConnectionState) => void;
  onSettingsSynced: (settings: SettingsView) => void;
}

export interface ToolSubView {
  id: RouteHash;
  routeHash: RouteHash;
  labelKey: TranslationKey;
  badgeCount?: (ctx: ToolBadgeContext) => number;
}

export interface ToolModule {
  id: string;
  routeHashes: RouteHash[];
  defaultHash: RouteHash;
  labelKey: TranslationKey;
  icon: IconName;
  badgeCount?: (ctx: ToolBadgeContext) => number;
  subViews?: ToolSubView[];
  load: () => Promise<{ default: ComponentType<ToolViewProps> }>;
}

export const TOOL_REGISTRY: readonly ToolModule[] = [
  {
    id: 'file-transfer',
    routeHashes: ['shares', 'receives'],
    defaultHash: 'shares',
    labelKey: 'toolFileTransfer',
    icon: 'transfer',
    badgeCount: (ctx) => ctx.pendingApprovals,
    subViews: [
      {
        id: 'shares',
        routeHash: 'shares',
        labelKey: 'subShares',
      },
      {
        id: 'receives',
        routeHash: 'receives',
        labelKey: 'subReceives',
        badgeCount: (ctx) => ctx.pendingApprovals,
      },
    ],
    load: () => import('./views/FileTransferView'),
  },
  {
    id: 'clipboard',
    routeHashes: ['clipboard'],
    defaultHash: 'clipboard',
    labelKey: 'toolClipboard',
    icon: 'clipboard',
    load: () => import('./views/ClipboardView'),
  },
  {
    id: 'settings',
    routeHashes: ['settings'],
    defaultHash: 'settings',
    labelKey: 'toolSettings',
    icon: 'settings',
    badgeCount: (ctx) => (ctx.hasUnsavedSettings ? 1 : 0),
    load: () => import('./views/SettingsView'),
  },
];

export const VALID_ROUTE_HASHES: ReadonlySet<RouteHash> = new Set(
  TOOL_REGISTRY.flatMap((mod) => mod.routeHashes)
);

export function normalizeRouteHash(rawHash: string): RouteHash {
  const cleaned = rawHash.replace(/^#\/?/, '').trim() as RouteHash;
  return VALID_ROUTE_HASHES.has(cleaned) ? cleaned : 'shares';
}

export function resolveToolForHash(hash: RouteHash): ToolModule {
  return TOOL_REGISTRY.find((mod) => mod.routeHashes.includes(hash)) ?? TOOL_REGISTRY[0];
}
