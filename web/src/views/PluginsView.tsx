import type { JSX } from 'preact';
import { useCallback, useEffect, useMemo, useRef, useState } from 'preact/hooks';
import {
  fetchMarketSettings,
  fetchPluginCatalog,
  fetchPluginRuntime,
  fetchPlugins,
  recordPluginUsage,
  refreshPluginCatalog,
  reorderPlugins,
  resetAirDropDriver,
  resetPluginConfig,
  togglePlugin,
  updateMarketSettings,
  updatePluginConfig,
} from '../api/client';
import { AirDropIdentitySettingsSection } from '../components/AirDropIdentitySettingsSection';
import { Icon, type IconName } from '../components/Icons';
import { isSafeHttpUrl, PluginRuntimeSection } from '../components/PluginRuntimeSection';
import { t, type TranslationKey } from '../i18n/translations';
import type { ToolViewProps } from '../registry';
import type {
  MarketSettings,
  PluginCatalogItem,
  PluginConfigField,
  PluginItem,
  PluginSortMode,
  RouteHash,
} from '../types';
import { formatDateTime } from '../utils/format';
import { consumePendingPluginModal } from '../utils/pluginModal';

const DEFAULT_RELEASES_URL = 'https://github.com/XyUFlaW1eSs/LocalBridge/releases';

export function reorderPluginIds(
  items: readonly Pick<PluginItem, 'id'>[],
  sourceId: string,
  targetId: string
): string[] {
  const ids = items.map((item) => item.id);
  const fromIdx = ids.indexOf(sourceId);
  const toIdx = ids.indexOf(targetId);
  if (fromIdx < 0 || toIdx < 0 || fromIdx === toIdx) {
    return ids;
  }
  const next = [...ids];
  const [moved] = next.splice(fromIdx, 1);
  next.splice(toIdx, 0, moved);
  return next;
}

export function buildAirDropPluginConfigPayload(form: {
  mode: 'ondemand' | 'concurrent';
  runtime_dir: string;
  device_name: string;
  discoverable_default: boolean;
  auto_restore_on_disable: boolean;
  auto_restore_on_exit: boolean;
  apple_id_enabled?: boolean;
  receive_mode?: 'everyone' | 'contacts';
}): Record<string, unknown> {
  const payload: Record<string, unknown> = {
    mode: form.mode === 'concurrent' ? 'concurrent' : 'ondemand',
    runtime_dir: form.runtime_dir.trim(),
    device_name: form.device_name.trim(),
    discoverable_default: Boolean(form.discoverable_default),
    auto_restore_on_disable: Boolean(form.auto_restore_on_disable),
    auto_restore_on_exit: Boolean(form.auto_restore_on_exit),
  };
  if (typeof form.apple_id_enabled === 'boolean') {
    payload.apple_id_enabled = form.apple_id_enabled;
  }
  if (form.receive_mode === 'contacts' || form.receive_mode === 'everyone') {
    payload.receive_mode = form.receive_mode;
  }
  return payload;
}

export function normalizeMarketSettings(raw?: Partial<MarketSettings> | null): MarketSettings {
  const customSources = Array.isArray(raw?.custom_sources)
    ? raw.custom_sources.filter((s): s is string => typeof s === 'string').map((s) => s.trim()).filter(Boolean)
    : [];
  return {
    manifest_url: typeof raw?.manifest_url === 'string' ? raw.manifest_url.trim() : '',
    mirror_base: typeof raw?.mirror_base === 'string' ? raw.mirror_base.trim() : '',
    custom_sources: customSources,
  };
}

export function isValidHttpsUrl(raw: string, allowEmpty = true): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return allowEmpty;
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === 'https:';
  } catch {
    return false;
  }
}

export interface MarketplaceEntry {
  id: string;
  plugin?: PluginItem;
  catalog?: PluginCatalogItem;
  compiledIn: boolean;
  compatible: boolean;
  displayName: string;
  description: string;
  version: string;
  category: string;
  author: string;
  tags: string[];
  license: string;
  runtimeKind: string;
  hasRuntime: boolean;
}

export function resolveCatalogReleaseUrl(catalog?: PluginCatalogItem | null): string {
  if (isSafeHttpUrl(catalog?.runtime_spec?.default_release_page_url)) {
    return catalog!.runtime_spec!.default_release_page_url.trim();
  }
  if (isSafeHttpUrl(catalog?.release_page_url)) {
    return catalog!.release_page_url!.trim();
  }
  return DEFAULT_RELEASES_URL;
}

export function mergeMarketplaceEntries(
  localPlugins: readonly PluginItem[] | null | undefined,
  catalogItems: readonly PluginCatalogItem[] | null | undefined
): MarketplaceEntry[] {
  const locals = Array.isArray(localPlugins) ? localPlugins : [];
  const catalog = Array.isArray(catalogItems) ? catalogItems : [];
  const catalogById = new Map<string, PluginCatalogItem>();
  for (const item of catalog) {
    if (item && item.id) {
      catalogById.set(item.id, item);
    }
  }

  const entries: MarketplaceEntry[] = [];
  const seenIds = new Set<string>();

  for (const plugin of locals) {
    seenIds.add(plugin.id);
    const remote = catalogById.get(plugin.id);
    const pluginTags = Array.isArray(plugin.tags) ? plugin.tags : [];
    const remoteTags = Array.isArray(remote?.tags) ? remote.tags : [];
    entries.push({
      id: plugin.id,
      plugin,
      catalog: remote,
      compiledIn: true,
      compatible: remote?.compatible !== false,
      displayName: plugin.display_name || plugin.name || plugin.id,
      description: plugin.description || remote?.description || '',
      version: plugin.version || remote?.latest_version || remote?.version || '1.0.0',
      category: plugin.category || remote?.category || 'utility',
      author: plugin.author || remote?.author || 'LocalBridge',
      tags: pluginTags.length > 0 ? pluginTags : remoteTags,
      license: plugin.license || remote?.license || '',
      runtimeKind: plugin.runtime_kind || remote?.runtime_kind || 'builtin',
      hasRuntime: Boolean(plugin.has_runtime || remote?.has_runtime),
    });
  }

  for (const item of catalog) {
    if (!item || !item.id || seenIds.has(item.id)) continue;
    seenIds.add(item.id);
    entries.push({
      id: item.id,
      catalog: item,
      compiledIn: false,
      compatible: item.compatible !== false,
      displayName: item.display_name || item.name || item.id,
      description: item.description || '',
      version: item.latest_version || item.version || '0.1.0',
      category: item.category || 'utility',
      author: item.author || item.upstream_source || 'LocalBridge',
      tags: Array.isArray(item.tags) ? item.tags : [],
      license: item.license || '',
      runtimeKind: item.runtime_kind || 'builtin',
      hasRuntime: Boolean(item.has_runtime),
    });
  }

  return entries;
}

export function filterMarketplaceEntries(
  entries: readonly MarketplaceEntry[],
  filter: { query?: string; category?: string }
): MarketplaceEntry[] {
  const q = (filter.query || '').trim().toLowerCase();
  const cat = (filter.category || 'all').trim().toLowerCase();

  return entries.filter((entry) => {
    if (cat && cat !== 'all' && entry.category.toLowerCase() !== cat) {
      return false;
    }
    if (!q) return true;
    const haystack = [
      entry.id,
      entry.displayName,
      entry.description,
      entry.author,
      entry.category,
      entry.license,
      ...entry.tags,
    ]
      .join(' ')
      .toLowerCase();
    return haystack.includes(q);
  });
}

export function collectMarketplaceCategories(entries: readonly MarketplaceEntry[]): string[] {
  const seen = new Set<string>(['all']);
  for (const entry of entries) {
    const c = (entry.category || '').trim().toLowerCase();
    if (c) seen.add(c);
  }
  return Array.from(seen);
}

export function buildGenericConfigDraft(
  schema: readonly PluginConfigField[] | undefined,
  config: Record<string, unknown> | undefined
): Record<string, unknown> {
  const fields = Array.isArray(schema) ? schema : [];
  const cfg = config || {};
  const draft: Record<string, unknown> = {};
  for (const field of fields) {
    if (Object.prototype.hasOwnProperty.call(cfg, field.key) && cfg[field.key] !== undefined) {
      draft[field.key] = cfg[field.key];
    } else if (field.default_value !== undefined) {
      draft[field.key] = field.default_value;
    } else if (field.type === 'boolean') {
      draft[field.key] = false;
    } else if (field.type === 'number') {
      draft[field.key] = 0;
    } else {
      draft[field.key] = '';
    }
  }
  return draft;
}

export function buildGenericConfigPayload(
  schema: readonly PluginConfigField[] | undefined,
  draft: Record<string, unknown>
): Record<string, unknown> {
  const fields = Array.isArray(schema) ? schema : [];
  const payload: Record<string, unknown> = {};
  for (const field of fields) {
    const val = draft[field.key];
    if (field.type === 'boolean') {
      payload[field.key] = Boolean(val);
    } else if (field.type === 'number') {
      const num = typeof val === 'number' ? val : Number(val);
      payload[field.key] = Number.isFinite(num) ? num : 0;
    } else if (typeof val === 'string') {
      payload[field.key] = val.trim();
    } else if (val !== undefined) {
      payload[field.key] = val;
    }
  }
  return payload;
}

export function categoryLabel(locale: ToolViewProps['locale'], category: string): string {
  switch (category.toLowerCase()) {
    case 'all':
      return t(locale, 'pluginsFilterAll');
    case 'transfer':
    case 'file-transfer':
      return t(locale, 'pluginsCategoryTransfer');
    case 'network':
      return t(locale, 'pluginsCategoryNetwork');
    case 'utility':
      return t(locale, 'pluginsCategoryUtility');
    case 'integration':
      return t(locale, 'pluginsCategoryIntegration');
    default:
      return category;
  }
}

function runtimeKindLabel(locale: ToolViewProps['locale'], kind: string): string {
  switch (kind) {
    case 'sidecar_service':
      return t(locale, 'pluginsRuntimeKindSidecarService');
    case 'sidecar_binary':
      return t(locale, 'pluginsRuntimeKindSidecarBinary');
    case 'external_app':
      return t(locale, 'pluginsRuntimeKindExternalApp');
    default:
      return t(locale, 'pluginsRuntimeKindBuiltin');
  }
}

interface AirDropConfigDraft {
  mode: 'ondemand' | 'concurrent';
  runtime_dir: string;
  device_name: string;
  discoverable_default: boolean;
  auto_restore_on_disable: boolean;
  auto_restore_on_exit: boolean;
}

function draftFromPlugin(plugin: PluginItem): AirDropConfigDraft {
  const cfg = plugin.config || {};
  return {
    mode: cfg.mode === 'concurrent' ? 'concurrent' : 'ondemand',
    runtime_dir: typeof cfg.runtime_dir === 'string' ? cfg.runtime_dir : '',
    device_name: typeof cfg.device_name === 'string' ? cfg.device_name : '',
    discoverable_default: cfg.discoverable_default !== false,
    auto_restore_on_disable: cfg.auto_restore_on_disable !== false,
    auto_restore_on_exit: cfg.auto_restore_on_exit !== false,
  };
}

export default function PluginsView({
  locale,
  notify,
  openConfirm,
  onNavigate,
  onPluginsSynced,
  onConnectionChange,
}: ToolViewProps) {
  const [sortMode, setSortMode] = useState<PluginSortMode>('custom');
  const [plugins, setPlugins] = useState<PluginItem[]>([]);
  const [catalogItems, setCatalogItems] = useState<PluginCatalogItem[]>([]);
  const [catalogMeta, setCatalogMeta] = useState<{
    manifest_url: string;
    mirror_base: string;
    fetched_at?: string;
    remote_error?: string;
  }>({ manifest_url: '', mirror_base: '' });
  const [marketSettings, setMarketSettings] = useState<MarketSettings>({
    manifest_url: '',
    mirror_base: '',
    custom_sources: [],
  });
  const [customSourcesText, setCustomSourcesText] = useState('');
  const [showMarketDrawer, setShowMarketDrawer] = useState(false);
  const [savingMarket, setSavingMarket] = useState(false);
  const [refreshingCatalog, setRefreshingCatalog] = useState(false);

  const [searchQuery, setSearchQuery] = useState('');
  const [categoryFilter, setCategoryFilter] = useState('all');

  const [loading, setLoading] = useState(true);
  const [togglingId, setTogglingId] = useState<string | null>(null);
  const [draggingId, setDraggingId] = useState<string | null>(null);
  const [dragOverId, setDragOverId] = useState<string | null>(null);

  const [selectedPlugin, setSelectedPlugin] = useState<PluginItem | null>(null);
  const [focusRuntime, setFocusRuntime] = useState(false);
  const [draft, setDraft] = useState<AirDropConfigDraft>(() => ({
    mode: 'ondemand',
    runtime_dir: '',
    device_name: '',
    discoverable_default: true,
    auto_restore_on_disable: true,
    auto_restore_on_exit: true,
  }));
  const [genericDraft, setGenericDraft] = useState<Record<string, unknown>>({});
  const [savingConfig, setSavingConfig] = useState(false);

  const runtimeSectionRef = useRef<HTMLDivElement | null>(null);

  const syncSelectedDraft = useCallback((plugin: PluginItem) => {
    setDraft(draftFromPlugin(plugin));
    setGenericDraft(buildGenericConfigDraft(plugin.config_schema, plugin.config));
  }, []);

  const openModal = useCallback(
    (plugin: PluginItem, focusOnRuntime = false) => {
      setSelectedPlugin(plugin);
      setFocusRuntime(focusOnRuntime);
      syncSelectedDraft(plugin);
    },
    [syncSelectedDraft]
  );

  useEffect(() => {
    if (!selectedPlugin || !focusRuntime) return;
    const timer = window.setTimeout(() => {
      runtimeSectionRef.current?.scrollIntoView?.({ behavior: 'smooth', block: 'start' });
    }, 60);
    return () => window.clearTimeout(timer);
  }, [selectedPlugin, focusRuntime]);

  const loadPlugins = useCallback(
    async (mode: PluginSortMode) => {
      try {
        const res = await fetchPlugins(mode);
        const list = Array.isArray(res.plugins) ? res.plugins : [];
        setPlugins(list);
        onPluginsSynced(list);
        onConnectionChange('connected');
        const pendingModal = consumePendingPluginModal();
        if (pendingModal) {
          const target = list.find((item) => item.id === pendingModal);
          if (target) {
            openModal(target, Boolean(target.has_runtime));
          }
        } else {
          setSelectedPlugin((prev) => {
            if (!prev) return null;
            const updated = list.find((item) => item.id === prev.id);
            if (updated) {
              syncSelectedDraft(updated);
              return updated;
            }
            return prev;
          });
        }
      } catch (err) {
        onConnectionChange('error');
        notify(err instanceof Error ? err.message : String(err), 'error');
      } finally {
        setLoading(false);
      }
    },
    [notify, onConnectionChange, onPluginsSynced, openModal, syncSelectedDraft]
  );

  const loadMarketplace = useCallback(async () => {
    const [catalogRes, settingsRes] = await Promise.allSettled([
      fetchPluginCatalog(),
      fetchMarketSettings(),
    ]);
    if (catalogRes.status === 'fulfilled') {
      const data = catalogRes.value;
      setCatalogItems(Array.isArray(data.items) ? data.items : []);
      setCatalogMeta({
        manifest_url: data.manifest_url || '',
        mirror_base: data.mirror_base || '',
        fetched_at: data.fetched_at,
        remote_error: data.remote_error,
      });
    }
    if (settingsRes.status === 'fulfilled') {
      const normalized = normalizeMarketSettings(settingsRes.value.settings);
      setMarketSettings(normalized);
      setCustomSourcesText(normalized.custom_sources.join('\n'));
    }
  }, []);

  useEffect(() => {
    void loadPlugins(sortMode);
  }, [loadPlugins, sortMode]);

  useEffect(() => {
    void loadMarketplace();
  }, [loadMarketplace]);

  const handleRefreshCatalog = async () => {
    setRefreshingCatalog(true);
    try {
      const data = await refreshPluginCatalog();
      setCatalogItems(Array.isArray(data.items) ? data.items : []);
      setCatalogMeta({
        manifest_url: data.manifest_url || '',
        mirror_base: data.mirror_base || '',
        fetched_at: data.fetched_at,
        remote_error: data.remote_error,
      });
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setRefreshingCatalog(false);
    }
  };

  const handleSaveMarketSettings = async (e: JSX.TargetedEvent<HTMLFormElement>) => {
    e.preventDefault();
    const customList = customSourcesText
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean);

    if (
      !isValidHttpsUrl(marketSettings.manifest_url, true) ||
      !isValidHttpsUrl(marketSettings.mirror_base, true) ||
      customList.some((src) => !isValidHttpsUrl(src, false))
    ) {
      notify(t(locale, 'pluginsMarketInvalidUrl'), 'error');
      return;
    }

    setSavingMarket(true);
    try {
      const res = await updateMarketSettings({
        manifest_url: marketSettings.manifest_url.trim(),
        mirror_base: marketSettings.mirror_base.trim(),
        custom_sources: customList,
      });
      const normalized = normalizeMarketSettings(res.settings);
      setMarketSettings(normalized);
      setCustomSourcesText(normalized.custom_sources.join('\n'));
      await handleRefreshCatalog();
      notify(t(locale, 'pluginsMarketSaved'), 'success');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setSavingMarket(false);
    }
  };

  const handleToggle = async (plugin: PluginItem, nextEnabled: boolean) => {
    setTogglingId(plugin.id);
    try {
      if (nextEnabled && plugin.has_runtime) {
        try {
          const rtRes = await fetchPluginRuntime(plugin.id);
          if (rtRes.runtime && rtRes.runtime.state !== 'ready') {
            openModal(plugin, true);
            notify(t(locale, 'pluginRuntimeRequiredToast'), 'info');
            return;
          }
        } catch {
          // Proceed to backend toggle if runtime probe fails
        }
      }

      const res = await togglePlugin(plugin.id, nextEnabled);
      const updated = plugins.map((item) => (item.id === plugin.id ? res.plugin : item));
      setPlugins(updated);
      onPluginsSynced(updated);
      if (selectedPlugin?.id === plugin.id) {
        setSelectedPlugin(res.plugin);
      }
      notify(t(locale, nextEnabled ? 'pluginsToggledOn' : 'pluginsToggledOff'), 'success');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setTogglingId(null);
    }
  };

  const applyOrder = async (nextOrder: string[]) => {
    const prev = plugins;
    const byId = new Map(prev.map((item) => [item.id, item]));
    const optimistic = nextOrder
      .map((id, index) => {
        const found = byId.get(id);
        return found ? { ...found, order: index } : null;
      })
      .filter((x): x is PluginItem => x !== null);
    setPlugins(optimistic);

    try {
      const res = await reorderPlugins(nextOrder);
      const synced = Array.isArray(res.plugins) ? res.plugins : optimistic;
      setPlugins(synced);
      onPluginsSynced(synced);
      notify(t(locale, 'pluginsOrderSaved'), 'success');
    } catch (err) {
      setPlugins(prev);
      notify(err instanceof Error ? err.message : String(err), 'error');
    }
  };

  const handleDropOnCard = async (targetId: string) => {
    if (!draggingId || draggingId === targetId || sortMode !== 'custom') {
      setDraggingId(null);
      setDragOverId(null);
      return;
    }
    const nextOrder = reorderPluginIds(plugins, draggingId, targetId);
    setDraggingId(null);
    setDragOverId(null);
    await applyOrder(nextOrder);
  };

  const handleStepMove = async (index: number, delta: -1 | 1) => {
    if (sortMode !== 'custom') return;
    const targetIdx = index + delta;
    if (targetIdx < 0 || targetIdx >= plugins.length) return;
    const nextOrder = reorderPluginIds(plugins, plugins[index].id, plugins[targetIdx].id);
    await applyOrder(nextOrder);
  };

  const handleOpenWorkspace = async (plugin: PluginItem) => {
    if (!plugin.enabled || !plugin.workspace_route) return;
    try {
      const res = await recordPluginUsage(plugin.id);
      const updated = plugins.map((item) => (item.id === plugin.id ? res.plugin : item));
      setPlugins(updated);
      onPluginsSynced(updated);
    } catch {
      // Usage tracking is non-blocking for navigation
    }
    onNavigate(plugin.workspace_route as RouteHash);
  };

  const handleSaveConfig = async (e: JSX.TargetedEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!selectedPlugin) return;
    setSavingConfig(true);
    try {
      const payload =
        selectedPlugin.id === 'airdrop'
          ? buildAirDropPluginConfigPayload(draft)
          : buildGenericConfigPayload(selectedPlugin.config_schema, genericDraft);
      const res = await updatePluginConfig(selectedPlugin.id, payload);
      const updated = plugins.map((item) => (item.id === res.plugin.id ? res.plugin : item));
      setPlugins(updated);
      onPluginsSynced(updated);
      setSelectedPlugin(res.plugin);
      syncSelectedDraft(res.plugin);
      notify(t(locale, 'pluginConfigSaved'), 'success');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setSavingConfig(false);
    }
  };

  const handleResetConfig = async () => {
    if (!selectedPlugin) return;
    setSavingConfig(true);
    try {
      const res = await resetPluginConfig(selectedPlugin.id);
      const updated = plugins.map((item) => (item.id === res.plugin.id ? res.plugin : item));
      setPlugins(updated);
      onPluginsSynced(updated);
      setSelectedPlugin(res.plugin);
      syncSelectedDraft(res.plugin);
      notify(t(locale, 'pluginConfigResetDone'), 'info');
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setSavingConfig(false);
    }
  };

  const handleResetDriverNow = async () => {
    try {
      const res = await resetAirDropDriver();
      notify(
        t(locale, 'airdropResetDone', { message: res.restore.message }),
        res.restore.restored ? 'success' : 'error'
      );
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    }
  };

  const mergedEntries = useMemo(
    () => mergeMarketplaceEntries(plugins, catalogItems),
    [plugins, catalogItems]
  );

  const categories = useMemo(
    () => collectMarketplaceCategories(mergedEntries),
    [mergedEntries]
  );

  const filteredEntries = useMemo(
    () =>
      filterMarketplaceEntries(mergedEntries, {
        query: searchQuery,
        category: categoryFilter,
      }),
    [mergedEntries, searchQuery, categoryFilter]
  );

  const isFiltered = searchQuery.trim().length > 0 || categoryFilter !== 'all';
  const canReorder = sortMode === 'custom' && !isFiltered && plugins.length > 1;

  const sortOptions: readonly { mode: PluginSortMode; labelKey: TranslationKey }[] = [
    { mode: 'custom', labelKey: 'pluginsSortCustom' },
    { mode: 'usage', labelKey: 'pluginsSortUsage' },
    { mode: 'added_at', labelKey: 'pluginsSortAdded' },
    { mode: 'updated_at', labelKey: 'pluginsSortUpdated' },
  ];

  return (
    <div class="single-column-stage plugins-stage">
      <header class="view-header">
        <div class="view-header-text">
          <h1 class="view-title">{t(locale, 'pluginsTitle')}</h1>
          <p class="view-subtitle">{t(locale, 'pluginsSubtitle')}</p>
        </div>
        <div class="view-header-actions">
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            disabled={refreshingCatalog}
            onClick={() => void handleRefreshCatalog()}
          >
            <Icon
              name="refresh"
              className={refreshingCatalog ? 'icon-xs is-spinning' : 'icon-xs'}
            />
            <span>
              {t(locale, refreshingCatalog ? 'pluginsRefreshingCatalog' : 'pluginsRefreshCatalog')}
            </span>
          </button>

          <button
            type="button"
            class={showMarketDrawer ? 'btn btn-primary btn-sm' : 'btn btn-secondary btn-sm'}
            aria-expanded={showMarketDrawer}
            onClick={() => setShowMarketDrawer((prev) => !prev)}
          >
            <Icon name="sliders" className="icon-xs" />
            <span>{t(locale, 'pluginsMarketSettingsBtn')}</span>
          </button>

          <div class="subnav-pill glass-pill plugins-sort-pill" role="tablist">
            {sortOptions.map((opt) => (
              <button
                key={opt.mode}
                type="button"
                role="tab"
                aria-selected={sortMode === opt.mode}
                class={sortMode === opt.mode ? 'subnav-item active' : 'subnav-item'}
                onClick={() => setSortMode(opt.mode)}
              >
                {t(locale, opt.labelKey)}
              </button>
            ))}
          </div>
        </div>
      </header>

      {showMarketDrawer && (
        <section class="glass-card plugins-market-drawer">
          <div class="plugins-market-drawer-head">
            <h2 class="panel-heading">{t(locale, 'pluginsMarketSettingsTitle')}</h2>
            <button
              type="button"
              class="btn btn-icon-subtle"
              aria-label={t(locale, 'close')}
              onClick={() => setShowMarketDrawer(false)}
            >
              <Icon name="close" className="icon-sm" />
            </button>
          </div>
          <form class="plugins-market-form" onSubmit={(e) => void handleSaveMarketSettings(e)}>
            <label class="plugin-input-field">
              <span class="setting-title">{t(locale, 'pluginsMarketManifestUrl')}</span>
              <input
                type="url"
                class="glass-input"
                value={marketSettings.manifest_url}
                placeholder="https://github.com/XyUFlaW1eSs/LocalBridge/releases/latest/download/plugins-manifest.json"
                onInput={(e) =>
                  setMarketSettings((prev) => ({
                    ...prev,
                    manifest_url: (e.target as HTMLInputElement).value,
                  }))
                }
              />
            </label>

            <label class="plugin-input-field">
              <span class="setting-title">{t(locale, 'pluginsMarketMirrorBase')}</span>
              <input
                type="url"
                class="glass-input"
                value={marketSettings.mirror_base}
                placeholder="https://gh-proxy.com/"
                onInput={(e) =>
                  setMarketSettings((prev) => ({
                    ...prev,
                    mirror_base: (e.target as HTMLInputElement).value,
                  }))
                }
              />
              <span class="setting-desc">{t(locale, 'pluginsMarketMirrorHint')}</span>
            </label>

            <label class="plugin-input-field">
              <span class="setting-title">{t(locale, 'pluginsMarketCustomSources')}</span>
              <textarea
                class="glass-input plugins-market-textarea"
                rows={2}
                value={customSourcesText}
                placeholder="https://example.com/localbridge-plugins.json"
                onInput={(e) => setCustomSourcesText((e.target as HTMLTextAreaElement).value)}
              />
              <span class="setting-desc">{t(locale, 'pluginsMarketCustomSourcesHint')}</span>
            </label>

            <div class="plugins-market-actions">
              <button
                type="submit"
                class="btn btn-primary btn-sm"
                disabled={savingMarket}
              >
                {t(locale, 'pluginsMarketSave')}
              </button>
            </div>
          </form>
        </section>
      )}

      <div class="plugins-toolbar">
        <div class="plugins-search-wrap">
          <Icon name="search" className="icon-xs plugins-search-icon" />
          <input
            type="search"
            class="glass-input plugins-search-input"
            value={searchQuery}
            placeholder={t(locale, 'pluginsSearchPlaceholder')}
            aria-label={t(locale, 'pluginsSearchPlaceholder')}
            onInput={(e) => setSearchQuery((e.target as HTMLInputElement).value)}
          />
          {searchQuery && (
            <button
              type="button"
              class="btn btn-icon-subtle plugins-search-clear"
              aria-label={t(locale, 'pluginsSearchClear')}
              onClick={() => setSearchQuery('')}
            >
              <Icon name="close" className="icon-xs" />
            </button>
          )}
        </div>

        <div class="plugins-category-pills" role="tablist">
          {categories.map((cat) => (
            <button
              key={cat}
              type="button"
              role="tab"
              aria-selected={categoryFilter === cat}
              class={categoryFilter === cat ? 'plugins-filter-pill active' : 'plugins-filter-pill'}
              onClick={() => setCategoryFilter(cat)}
            >
              {categoryLabel(locale, cat)}
            </button>
          ))}
        </div>
      </div>

      {(catalogMeta.remote_error || catalogMeta.fetched_at) && (
        <div class="inline-notice plugins-catalog-status">
          <Icon name={catalogMeta.remote_error ? 'alert' : 'globe'} className="icon-xs" />
          <span>
            {catalogMeta.remote_error
              ? t(locale, 'pluginsCatalogRemoteError', { error: catalogMeta.remote_error })
              : t(locale, 'pluginsCatalogFetchedAt', {
                  time: formatDateTime(catalogMeta.fetched_at || '', locale),
                })}
          </span>
        </div>
      )}

      {canReorder && (
        <div class="inline-notice plugins-hint-bar">
          <Icon name="grip" className="icon-xs" />
          <span>{t(locale, 'pluginsDragHint')}</span>
        </div>
      )}

      {loading ? (
        <div class="loading-stage glass-card">{t(locale, 'loadingModule')}</div>
      ) : filteredEntries.length === 0 ? (
        <div class="glass-card plugins-empty-card">{t(locale, 'pluginsEmptyFilter')}</div>
      ) : (
        <div class="plugins-grid">
          {filteredEntries.map((entry) => {
            if (!entry.compiledIn || !entry.plugin) {
              const releaseLink = resolveCatalogReleaseUrl(entry.catalog);

              return (
                <article
                  key={entry.id}
                  class="glass-card plugin-card plugin-card-catalog"
                >
                  <div class="plugin-card-top">
                    <div class="plugin-card-identity">
                      <div class="plugin-emblem">
                        <Icon
                          name={(entry.catalog?.icon || 'plugins') as IconName}
                          className="icon-lg"
                        />
                      </div>
                      <div class="plugin-meta-block">
                        <div class="plugin-title-row">
                          <h2 class="plugin-title">{entry.displayName}</h2>
                          <span class="plugin-version-badge">v{entry.version}</span>
                        </div>
                        <div class="status-pill-group">
                          <span class="status-pill status-pill-warn">
                            {t(locale, 'pluginsUpgradeRequiredBadge')}
                          </span>
                          {entry.license && (
                            <span class="status-pill status-pill-subtle">{entry.license}</span>
                          )}
                        </div>
                      </div>
                    </div>
                  </div>

                  <p class="plugin-card-desc">
                    {entry.description || t(locale, 'pluginsComingSoonDesc')}
                  </p>

                  {entry.tags.length > 0 && (
                    <div class="plugin-tags-row">
                      {entry.tags.map((tag) => (
                        <span key={tag} class="plugin-tag-pill">
                          {tag}
                        </span>
                      ))}
                    </div>
                  )}

                  <div class="plugin-card-footer">
                    <span class="plugin-catalog-note">{t(locale, 'pluginsComingSoonDesc')}</span>
                    <a
                      class="btn btn-secondary btn-sm plugin-external-btn"
                      href={releaseLink}
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      <span>{t(locale, 'pluginsViewReleases')}</span>
                      <Icon name="externalLink" className="icon-xs" />
                    </a>
                  </div>
                </article>
              );
            }

            const plugin = entry.plugin;
            const localIndex = plugins.findIndex((p) => p.id === plugin.id);
            const isDragging = draggingId === plugin.id;
            const isDragOver = dragOverId === plugin.id && draggingId !== plugin.id;
            const isToggling = togglingId === plugin.id;
            const iconName = (plugin.icon || 'plugins') as IconName;

            return (
              <article
                key={plugin.id}
                draggable={canReorder}
                onDragStart={(e) => {
                  if (!canReorder) return;
                  setDraggingId(plugin.id);
                  if (e.dataTransfer) {
                    e.dataTransfer.effectAllowed = 'move';
                    e.dataTransfer.setData('text/plain', plugin.id);
                  }
                }}
                onDragOver={(e) => {
                  if (!canReorder) return;
                  e.preventDefault();
                  setDragOverId(plugin.id);
                }}
                onDragLeave={() => {
                  if (dragOverId === plugin.id) setDragOverId(null);
                }}
                onDrop={(e) => {
                  e.preventDefault();
                  void handleDropOnCard(plugin.id);
                }}
                onDragEnd={() => {
                  setDraggingId(null);
                  setDragOverId(null);
                }}
                class={[
                  'glass-card',
                  'plugin-card',
                  plugin.enabled ? 'plugin-card-enabled' : '',
                  isDragging ? 'plugin-card-dragging' : '',
                  isDragOver ? 'plugin-card-drop-target' : '',
                ]
                  .filter(Boolean)
                  .join(' ')}
              >
                <div class="plugin-card-top">
                  <div class="plugin-card-identity" onClick={() => openModal(plugin, false)}>
                    <div
                      class={
                        plugin.enabled
                          ? 'plugin-emblem plugin-emblem-active'
                          : 'plugin-emblem'
                      }
                    >
                      <Icon name={iconName} className="icon-lg" />
                    </div>
                    <div class="plugin-meta-block">
                      <div class="plugin-title-row">
                        <h2 class="plugin-title">{entry.displayName}</h2>
                        <span class="plugin-version-badge">v{plugin.version}</span>
                      </div>
                      <div class="status-pill-group">
                        <span
                          class={
                            plugin.enabled
                              ? 'status-pill status-pill-ok'
                              : 'status-pill status-pill-muted'
                          }
                        >
                          {t(
                            locale,
                            plugin.enabled ? 'pluginsEnabledBadge' : 'pluginsDisabledBadge'
                          )}
                        </span>
                        <span class="status-pill status-pill-subtle">
                          {t(locale, 'pluginsUsageCount', { count: plugin.usage_count })}
                        </span>
                        {entry.hasRuntime && (
                          <span class="status-pill status-pill-subtle">
                            {runtimeKindLabel(locale, entry.runtimeKind)}
                          </span>
                        )}
                        {!entry.compatible && (
                          <span class="status-pill status-pill-warn">
                            {t(locale, 'pluginsUpgradeRequiredBadge')}
                          </span>
                        )}
                      </div>
                    </div>
                  </div>

                  <div class="plugin-card-switch-col">
                    {canReorder && localIndex >= 0 && (
                      <div class="plugin-reorder-btns">
                        <button
                          type="button"
                          class="btn btn-icon-subtle"
                          disabled={localIndex === 0}
                          aria-label={t(locale, 'pluginsMoveUp')}
                          title={t(locale, 'pluginsMoveUp')}
                          onClick={() => void handleStepMove(localIndex, -1)}
                        >
                          <Icon name="chevronUp" className="icon-xs" />
                        </button>
                        <button
                          type="button"
                          class="btn btn-icon-subtle"
                          disabled={localIndex === plugins.length - 1}
                          aria-label={t(locale, 'pluginsMoveDown')}
                          title={t(locale, 'pluginsMoveDown')}
                          onClick={() => void handleStepMove(localIndex, 1)}
                        >
                          <Icon name="chevronDown" className="icon-xs" />
                        </button>
                      </div>
                    )}
                    <label
                      class="switch"
                      aria-label={entry.displayName}
                    >
                      <input
                        type="checkbox"
                        checked={plugin.enabled}
                        disabled={isToggling}
                        onChange={(e) =>
                          void handleToggle(plugin, (e.target as HTMLInputElement).checked)
                        }
                      />
                      <span class="slider" />
                    </label>
                  </div>
                </div>

                <p class="plugin-card-desc" onClick={() => openModal(plugin, false)}>
                  {plugin.description}
                </p>

                {entry.tags.length > 0 && (
                  <div class="plugin-tags-row">
                    {entry.tags.map((tag) => (
                      <span key={tag} class="plugin-tag-pill">
                        {tag}
                      </span>
                    ))}
                  </div>
                )}

                <div class="plugin-card-footer">
                  <button
                    type="button"
                    class="btn btn-secondary btn-sm"
                    onClick={() => openModal(plugin, false)}
                  >
                    <Icon name="sliders" className="icon-xs" />
                    <span>{t(locale, 'pluginsDetailsBtn')}</span>
                  </button>

                  {plugin.workspace_route && (
                    <button
                      type="button"
                      class="btn btn-primary btn-sm"
                      disabled={!plugin.enabled}
                      onClick={() => void handleOpenWorkspace(plugin)}
                    >
                      <Icon name="airdrop" className="icon-xs" />
                      <span>{t(locale, 'pluginsOpenWorkspace')}</span>
                    </button>
                  )}
                </div>
              </article>
            );
          })}
        </div>
      )}

      {selectedPlugin && (
        <div
          class="modal-backdrop"
          role="dialog"
          aria-modal="true"
          aria-labelledby="plugin-modal-title"
          onClick={(e) => {
            if (e.target === e.currentTarget) {
              setSelectedPlugin(null);
              setFocusRuntime(false);
            }
          }}
        >
          <div class="glass-modal plugin-detail-modal">
            <div class="modal-header plugin-modal-header">
              <div class="modal-icon">
                <Icon
                  name={(selectedPlugin.icon || 'plugins') as IconName}
                  className="icon-sm"
                />
              </div>
              <div class="modal-titles">
                <h2 id="plugin-modal-title" class="modal-title">
                  {selectedPlugin.display_name || selectedPlugin.name}
                </h2>
                <p class="modal-desc">{selectedPlugin.description}</p>
              </div>
              <button
                type="button"
                class="btn btn-icon-subtle"
                aria-label={t(locale, 'close')}
                onClick={() => {
                  setSelectedPlugin(null);
                  setFocusRuntime(false);
                }}
              >
                <Icon name="close" className="icon-sm" />
              </button>
            </div>

            <div class="plugin-modal-meta-grid">
              <div class="plugin-meta-cell">
                <span class="plugin-meta-label">{t(locale, 'pluginModalVersion')}</span>
                <span class="plugin-meta-val">v{selectedPlugin.version}</span>
              </div>
              <div class="plugin-meta-cell">
                <span class="plugin-meta-label">{t(locale, 'pluginModalAuthor')}</span>
                <span class="plugin-meta-val">{selectedPlugin.author}</span>
              </div>
              <div class="plugin-meta-cell">
                <span class="plugin-meta-label">{t(locale, 'pluginModalAdded')}</span>
                <span class="plugin-meta-val">
                  {formatDateTime(selectedPlugin.added_at, locale)}
                </span>
              </div>
              <div class="plugin-meta-cell">
                <span class="plugin-meta-label">{t(locale, 'pluginModalUpdated')}</span>
                <span class="plugin-meta-val">
                  {formatDateTime(selectedPlugin.updated_at, locale)}
                </span>
              </div>
              {selectedPlugin.runtime_kind && (
                <div class="plugin-meta-cell">
                  <span class="plugin-meta-label">{t(locale, 'pluginModalRuntimeKind')}</span>
                  <span class="plugin-meta-val">
                    {runtimeKindLabel(locale, selectedPlugin.runtime_kind)}
                  </span>
                </div>
              )}
              {selectedPlugin.license && (
                <div class="plugin-meta-cell">
                  <span class="plugin-meta-label">{t(locale, 'pluginModalLicense')}</span>
                  <span class="plugin-meta-val">{selectedPlugin.license}</span>
                </div>
              )}
            </div>

            {selectedPlugin.has_runtime && (
              <div ref={runtimeSectionRef}>
                <PluginRuntimeSection
                  plugin={selectedPlugin}
                  locale={locale}
                  defaultMirrorBase={marketSettings.mirror_base || catalogMeta.mirror_base}
                  highlighted={focusRuntime}
                  notify={notify}
                  openConfirm={openConfirm}
                  onRuntimeChanged={() => void loadPlugins(sortMode)}
                />
              </div>
            )}

            {selectedPlugin.id === 'airdrop' && (
              <AirDropIdentitySettingsSection
                locale={locale}
                notify={notify}
                openConfirm={openConfirm}
                onIdentityChanged={() => void loadPlugins(sortMode)}
              />
            )}

            {selectedPlugin.id === 'airdrop' ? (
              <form class="plugin-config-form" onSubmit={(e) => void handleSaveConfig(e)}>
                <div class="setting-row-select plugin-form-row">
                  <div class="setting-copy">
                    <span class="setting-title">{t(locale, 'pluginConfigMode')}</span>
                  </div>
                  <select
                    class="address-select"
                    value={draft.mode}
                    onChange={(e) =>
                      setDraft((prev) => ({
                        ...prev,
                        mode:
                          (e.target as HTMLSelectElement).value === 'concurrent'
                            ? 'concurrent'
                            : 'ondemand',
                      }))
                    }
                  >
                    <option value="ondemand">{t(locale, 'pluginConfigModeOnDemand')}</option>
                    <option value="concurrent">{t(locale, 'pluginConfigModeConcurrent')}</option>
                  </select>
                </div>

                <label class="plugin-input-field">
                  <span class="setting-title">{t(locale, 'pluginConfigRuntimeDir')}</span>
                  <input
                    type="text"
                    class="glass-input"
                    value={draft.runtime_dir}
                    placeholder="C:\Program Files\nekodrop"
                    onInput={(e) =>
                      setDraft((prev) => ({
                        ...prev,
                        runtime_dir: (e.target as HTMLInputElement).value,
                      }))
                    }
                  />
                  <span class="setting-desc">{t(locale, 'pluginConfigRuntimeDirHint')}</span>
                </label>

                <label class="plugin-input-field">
                  <span class="setting-title">{t(locale, 'pluginConfigDeviceName')}</span>
                  <input
                    type="text"
                    class="glass-input"
                    value={draft.device_name}
                    maxLength={64}
                    placeholder={t(locale, 'pluginConfigDeviceNamePlaceholder')}
                    onInput={(e) =>
                      setDraft((prev) => ({
                        ...prev,
                        device_name: (e.target as HTMLInputElement).value,
                      }))
                    }
                  />
                </label>

                <label class="plugin-checkbox-row">
                  <input
                    type="checkbox"
                    checked={draft.discoverable_default}
                    onChange={(e) =>
                      setDraft((prev) => ({
                        ...prev,
                        discoverable_default: (e.target as HTMLInputElement).checked,
                      }))
                    }
                  />
                  <span>{t(locale, 'pluginConfigDiscoverableDefault')}</span>
                </label>

                <label class="plugin-checkbox-row">
                  <input
                    type="checkbox"
                    checked={draft.auto_restore_on_disable}
                    onChange={(e) =>
                      setDraft((prev) => ({
                        ...prev,
                        auto_restore_on_disable: (e.target as HTMLInputElement).checked,
                      }))
                    }
                  />
                  <span>{t(locale, 'pluginConfigAutoRestoreDisable')}</span>
                </label>

                <label class="plugin-checkbox-row">
                  <input
                    type="checkbox"
                    checked={draft.auto_restore_on_exit}
                    onChange={(e) =>
                      setDraft((prev) => ({
                        ...prev,
                        auto_restore_on_exit: (e.target as HTMLInputElement).checked,
                      }))
                    }
                  />
                  <span>{t(locale, 'pluginConfigAutoRestoreExit')}</span>
                </label>

                <div class="modal-actions plugin-modal-actions">
                  <button
                    type="button"
                    class="btn btn-danger-ghost btn-sm"
                    onClick={() => void handleResetDriverNow()}
                  >
                    <Icon name="rotateCcw" className="icon-xs" />
                    <span>{t(locale, 'airdropResetDriverBtn')}</span>
                  </button>
                  <button
                    type="button"
                    class="btn btn-secondary btn-sm"
                    disabled={savingConfig}
                    onClick={() => void handleResetConfig()}
                  >
                    {t(locale, 'pluginConfigReset')}
                  </button>
                  <button
                    type="submit"
                    class="btn btn-primary btn-sm"
                    disabled={savingConfig}
                  >
                    {t(locale, 'pluginConfigSave')}
                  </button>
                </div>
              </form>
            ) : Array.isArray(selectedPlugin.config_schema) && selectedPlugin.config_schema.length > 0 ? (
              <form class="plugin-config-form" onSubmit={(e) => void handleSaveConfig(e)}>
                {selectedPlugin.config_schema.map((field) => {
                  const val = genericDraft[field.key];
                  if (field.type === 'boolean') {
                    return (
                      <label key={field.key} class="plugin-checkbox-row">
                        <input
                          type="checkbox"
                          checked={Boolean(val)}
                          onChange={(e) =>
                            setGenericDraft((prev) => ({
                              ...prev,
                              [field.key]: (e.target as HTMLInputElement).checked,
                            }))
                          }
                        />
                        <span>{field.label}</span>
                      </label>
                    );
                  }
                  if (field.type === 'select') {
                    const options = Array.isArray(field.options) ? field.options : [];
                    return (
                      <div key={field.key} class="setting-row-select plugin-form-row">
                        <div class="setting-copy">
                          <span class="setting-title">{field.label}</span>
                          {field.description && (
                            <span class="setting-desc">{field.description}</span>
                          )}
                        </div>
                        <select
                          class="address-select"
                          value={typeof val === 'string' ? val : String(val ?? '')}
                          onChange={(e) =>
                            setGenericDraft((prev) => ({
                              ...prev,
                              [field.key]: (e.target as HTMLSelectElement).value,
                            }))
                          }
                        >
                          {options.map((opt) => (
                            <option key={opt.value} value={opt.value}>
                              {opt.label}
                            </option>
                          ))}
                        </select>
                      </div>
                    );
                  }
                  return (
                    <label key={field.key} class="plugin-input-field">
                      <span class="setting-title">{field.label}</span>
                      <input
                        type={field.type === 'number' ? 'number' : 'text'}
                        class="glass-input"
                        value={val === undefined || val === null ? '' : String(val)}
                        placeholder={field.placeholder || ''}
                        onInput={(e) =>
                          setGenericDraft((prev) => ({
                            ...prev,
                            [field.key]:
                              field.type === 'number'
                                ? Number((e.target as HTMLInputElement).value)
                                : (e.target as HTMLInputElement).value,
                          }))
                        }
                      />
                      {field.description && (
                        <span class="setting-desc">{field.description}</span>
                      )}
                    </label>
                  );
                })}

                <div class="modal-actions plugin-modal-actions">
                  <button
                    type="button"
                    class="btn btn-secondary btn-sm"
                    disabled={savingConfig}
                    onClick={() => void handleResetConfig()}
                  >
                    {t(locale, 'pluginConfigReset')}
                  </button>
                  <button
                    type="submit"
                    class="btn btn-primary btn-sm"
                    disabled={savingConfig}
                  >
                    {t(locale, 'pluginConfigSave')}
                  </button>
                </div>
              </form>
            ) : (
              <p class="plugin-config-empty">{t(locale, 'pluginConfigEmptyHint')}</p>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
