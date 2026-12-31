export type ThemeMode = 'system' | 'light' | 'dark';
export type Locale = 'zh-CN' | 'en';
export type RouteHash =
  | 'shares'
  | 'receives'
  | 'airdrop'
  | 'clipboard'
  | 'procbridge'
  | 'plugins'
  | 'settings';
export type ConnectionState = 'connecting' | 'connected' | 'error';
export type TrayMemoryMode = 'hide' | 'delayed_release' | 'immediate_release';
export type PluginSortMode = 'custom' | 'usage' | 'added_at' | 'updated_at';
export type ServiceStartupMode = 'auto' | 'on_demand';

export interface BrandInfo {
  id: string;
  app_name: string;
  display_name_zh: string;
  display_name_en: string;
  tagline_zh?: string;
  tagline_en?: string;
  data_dir_name: string;
  autostart_key: string;
  context_menu_key: string;
  service_name: string;
  service_display_name: string;
  service_pipe_name: string;
  publisher: string;
}

export interface ManagedPluginInfo {
  plugin_id: string;
  running: boolean;
  pid?: number;
  started_at?: string;
  last_error?: string;
}

export interface PrivilegeServiceStatus {
  supported: boolean;
  binary_available: boolean;
  installed: boolean;
  running: boolean;
  connected: boolean;
  service_name: string;
  startup_mode: ServiceStartupMode;
  version?: string;
  pid?: number;
  uptime_seconds?: number;
  managed_plugins: ManagedPluginInfo[];
  last_error?: string;
}

export const DEFAULT_TRAY_MEMORY_MODE: TrayMemoryMode = 'delayed_release';

export function normalizeTrayMemoryMode(value?: string | null): TrayMemoryMode {
  if (value === 'hide' || value === 'delayed_release' || value === 'immediate_release') {
    return value;
  }
  return DEFAULT_TRAY_MEMORY_MODE;
}

export interface FileEntry {
  id: string;
  name: string;
  size: number;
  mime_type: string;
  sha256: string;
}

export interface ShareItem {
  id: string;
  token?: string;
  files: FileEntry[];
  status: string;
  created_at: string;
  expires_at: string;
  url?: string;
}

export interface QRPayload {
  version: number;
  type: string;
  url: string;
  expires_at: string;
}

export interface ReceiverInfo {
  id: string;
  token?: string;
  status: string;
  created_at: string;
  expires_at: string;
  url?: string;
}

export interface UploadRecord {
  id: string;
  receiver_id: string;
  idempotency_key?: string;
  session_id: string;
  name: string;
  size: number;
  sha256?: string;
  received_bytes: number;
  status: string;
  error?: string;
  created_at: string;
  updated_at: string;
  completed_at?: string;
}

export interface ReceiveRecord {
  id: string;
  upload_id: string;
  session_id: string;
  name: string;
  size: number;
  sha256: string;
  created_at: string;
  completed_at?: string;
}

export interface ReceiveGroup {
  id: string;
  uploads: UploadRecord[];
  receives: ReceiveRecord[];
  latestTime: number;
  totalSize: number;
  totalCount: number;
  status: string;
}

export interface NetworkCandidate {
  address: string;
  interface: string;
  family: string;
  private: boolean;
  virtual: boolean;
}

export interface SettingsPayload {
  version: number;
  auto_start: boolean;
  minimize_to_tray: boolean;
  tray_memory_mode: TrayMemoryMode;
  explorer_context_menu: boolean;
  auto_accept: boolean;
  receive_dir: string;
  auto_save_receive_dir: boolean;
  notification_sound: boolean;
  send_sound: boolean;
  receive_sound: boolean;
  lan_address: string;
}

export interface SettingsView extends SettingsPayload {
  has_unsaved_changes: boolean;
  default_receive_dir?: string;
  effective_receive_dir?: string;
  configured_lan_address: string;
  effective_lan_address?: string;
  lan_address_candidates: NetworkCandidate[];
  lan_address_available: boolean;
  lan_address_valid: boolean;
  lan_selection_state: string;
  lan_base_url?: string;
  lan_address_notice?: string;
}

export interface ClipboardStatusResponse {
  module: string;
  enabled: boolean;
  has_latest: boolean;
}

export interface ClipboardStatusState {
  state: 'loading' | 'ready' | 'unauthorized' | 'unavailable';
  data?: ClipboardStatusResponse;
  error?: string;
}

export interface ToastMessage {
  id: number;
  text: string;
  tone: 'info' | 'success' | 'error';
}

export interface ConfirmDialogOptions {
  title: string;
  description: string;
  confirmLabel: string;
  cancelLabel?: string;
  tone?: 'primary' | 'danger';
  onConfirm: () => Promise<void> | void;
}

export type PluginRuntimeKind =
  | 'builtin'
  | 'sidecar_service'
  | 'sidecar_binary'
  | 'external_app';

export interface PluginConfigOption {
  value: string;
  label: string;
}

export interface PluginConfigField {
  key: string;
  label: string;
  description?: string;
  type: 'string' | 'boolean' | 'select' | 'number' | string;
  default_value?: unknown;
  options?: PluginConfigOption[];
  placeholder?: string;
}

export interface PluginRuntimeSpec {
  id: string;
  runtime_kind: PluginRuntimeKind | string;
  target_subdir: string;
  default_manifest_url: string;
  default_release_page_url: string;
  upstream_repo_url: string;
  requires_elevation: boolean;
  supports_mirror: boolean;
}

export interface MarketSettings {
  manifest_url: string;
  mirror_base: string;
  custom_sources: string[];
}

export interface PluginCatalogItem {
  id: string;
  name: string;
  display_name?: string;
  category: string;
  description: string;
  author?: string;
  icon?: string;
  runtime_kind?: PluginRuntimeKind | string;
  has_runtime?: boolean;
  version: string;
  latest_version?: string;
  min_app_version?: string;
  asset_name?: string;
  download_url?: string;
  mirrored_url?: string;
  size_bytes?: number;
  sha256?: string;
  upstream_source?: string;
  license?: string;
  appleid_variant?: string;
  tags?: string[];
  workspace_route?: string;
  builtin?: boolean;
  enabled?: boolean;
  installed?: boolean;
  compiled_in?: boolean;
  update_available?: boolean;
  compatible?: boolean;
  requires_app_upgrade?: boolean;
  release_page_url?: string;
  upstream_repo_url?: string;
  runtime_spec?: PluginRuntimeSpec;
  runtime_state?: string;
  runtime?: PluginRuntimeStatus;
}

export interface PluginCatalogResponse {
  items: PluginCatalogItem[];
  manifest_url: string;
  mirror_base: string;
  fetched_at?: string;
  remote_error?: string;
}

export type PluginRuntimeState =
  | 'not_installed'
  | 'bundled_uninitialized'
  | 'ready'
  | 'path_mismatch'
  | 'conflict'
  | 'incompatible'
  | 'error';

export type PluginRuntimeSource =
  | ''
  | 'bundled'
  | 'downloaded'
  | 'external_nekodrop'
  | 'configured';

export interface PluginRuntimeProgress {
  action: string;
  percent: number;
  bytes_done: number;
  bytes_total: number;
  message: string;
  error: string;
  updated_at: string;
}

export interface PluginRuntimeStatus {
  plugin_id: string;
  runtime_kind: PluginRuntimeKind | string;
  state: PluginRuntimeState | string;
  source: PluginRuntimeSource | string;
  installed_version: string;
  variant: 'localbridge-patched' | 'upstream' | '' | string;
  managed_by_localbridge: boolean;
  service_installed: boolean;
  service_running: boolean;
  service_path_mismatch: boolean;
  conflict_detected: boolean;
  conflict_detail: string;
  can_provision: boolean;
  can_repair: boolean;
  can_uninstall: boolean;
  can_switch_to_bundled: boolean;
  pending_upgrade: boolean;
  warnings: string[];
  notice: string;
  spec?: PluginRuntimeSpec;
  progress: PluginRuntimeProgress;
}

export interface PluginItem {
  id: string;
  name: string;
  display_name: string;
  version: string;
  author: string;
  category: string;
  description: string;
  icon: string;
  enabled: boolean;
  order: number;
  added_at: string;
  updated_at: string;
  usage_count: number;
  workspace_route?: string;
  runtime_kind?: PluginRuntimeKind | string;
  has_runtime?: boolean;
  tags?: string[];
  license?: string;
  runtime_spec?: PluginRuntimeSpec;
  config_schema?: PluginConfigField[];
  config: Record<string, unknown>;
}

export interface AirDropNIC {
  hw: string;
  name: string;
  recognized: boolean;
}

export type AirDropDeviceType = 'iphone' | 'ipad' | 'mac' | 'android' | 'other' | 'pc';

export interface AirDropWiFiNetwork {
  ssid: string;
  bssid?: string;
  channel?: number;
  dbm?: number;
  security?: string;
  saved?: boolean;
  auto?: boolean;
  connected?: boolean;
}

export interface AirDropKnownNetwork {
  ssid: string;
  auto: boolean;
  hidden?: boolean;
}

export interface AirDropPeer {
  id: string;
  name: string;
  model: string;
  device_type: AirDropDeviceType | string;
  device_type_source?: 'custom' | 'auto' | string;
  rssi: number;
  verified: boolean;
  last_seen: string;
}

export interface AirDropTransfer {
  id: string;
  direction: 'send' | 'receive';
  peer_id?: string;
  peer_name: string;
  file_name: string;
  size: number;
  progress: number;
  status: 'pending_approval' | 'queued' | 'transferring' | 'completed' | 'failed' | 'declined' | string;
  error?: string;
  saved_name?: string;
  created_at: string;
  updated_at: string;
}

export interface AirDropQueuedFile {
  id: string;
  name: string;
  size: number;
}

export interface AirDropRestoreResult {
  restored: boolean;
  method: string;
  message: string;
  driver_off: boolean;
}

export type AppleSignInRegion = 'cn' | 'global';
export type AppleClientProfile = 'auto' | 'macos-akd' | 'macos-akd-27' | 'icloud-15' | 'itunes';

export interface AppleIdentityStatus {
  present: boolean;
  source?: 'appleid' | 'mac' | '' | string;
  account?: string;
  region?: AppleSignInRegion | string;
  country_code?: string;
  certificate_until?: string;
  contact_count: number;
  can_sign_in: boolean;
  has_local_state: boolean;
  signin_state: 'idle' | 'working' | 'need_code' | 'done' | 'later' | 'error' | string;
  signin_sent?: boolean;
  signin_method?: 'device' | 'sms' | string;
  signin_message?: string;
  signin_error?: string;
  download_progress?: number;
  pending?: boolean;
}

export interface AirDropStatus {
  enabled: boolean;
  device_name: string;
  service_connected: boolean;
  service_state?: 'running' | 'stopped' | 'not_installed' | 'unsupported' | string;
  runtime_found: boolean;
  runtime_source?: string;
  standalone_conflict?: boolean;
  service_path_mismatch?: boolean;
  runtime_managed?: boolean;
  runtime_state?: string;
  engine_ready: boolean;
  driver_state: 'oem_windows' | 'awdl_active' | 'restoring' | 'unavailable' | string;
  mode: 'ondemand' | 'concurrent' | 'off' | string;
  effective_mode?: string;
  active_nic?: string;
  wifi_state?: string;
  wifi_ssid?: string;
  wifi_scanning?: boolean;
  wifi_error?: string;
  wifi_networks?: AirDropWiFiNetwork[];
  wifi_known_networks?: AirDropKnownNetwork[];
  channel?: number;
  cards: AirDropNIC[];
  bluetooth_ready: boolean;
  discoverable: 'off' | 'everyone' | string;
  discoverable_until?: string;
  discoverable_remaining_seconds: number;
  apple_id_enabled?: boolean;
  receive_mode?: 'everyone' | 'contacts' | string;
  apple_identity?: AppleIdentityStatus;
  notice?: string;
  last_restore?: AirDropRestoreResult;
  peers: AirDropPeer[];
  transfers: AirDropTransfer[];
  queued_files: AirDropQueuedFile[];
}

export interface ProcBridgeBrand {
  id: string;
  app_name: string;
  display_name_zh: string;
  display_name_en: string;
  description_zh: string;
  description_en: string;
  autostart_key: string;
  data_dir_name: string;
}

export interface ProcBridgeDriverStatus {
  available: boolean;
  dll_found: boolean;
  sys_found: boolean;
  elevated: boolean;
  detail?: string;
}

export interface ProcBridgeEngineStatus {
  running: boolean;
  mode: string;
  uptime_seconds: number;
  relay_port: number;
  active_connections: number;
  bytes_up: number;
  bytes_down: number;
  matched_packets: number;
  bypassed_packets: number;
  blocked_packets: number;
  rule_count: number;
  upstream_count: number;
  driver: ProcBridgeDriverStatus;
  last_error?: string;
}

export interface ProcBridgeRule {
  id: string;
  name: string;
  enabled: boolean;
  priority: number;
  match_type: 'process_name' | 'process_path' | string;
  pattern: string;
  protocol: 'tcp' | 'udp' | 'both' | string;
  remote_port?: string;
  action: 'proxy' | 'direct' | 'block' | string;
  upstream_id?: string;
  sniff_domain: boolean;
  note?: string;
}

export interface ProcBridgeUpstream {
  id: string;
  name: string;
  type: 'socks5' | 'http' | string;
  host: string;
  port: number;
  enabled: boolean;
  is_default: boolean;
}

export interface ProcBridgeProcess {
  pid: number;
  name: string;
}

export interface ProcBridgeConnection {
  id: string;
  protocol: string;
  pid: number;
  process_name: string;
  target_host: string;
  target_port: number;
  orig_dst_ip: string;
  sniffed_by?: string;
  rule_id: string;
  rule_name?: string;
  upstream_id: string;
  active: boolean;
  bytes_up: number;
  bytes_down: number;
  started_at: string;
  error?: string;
}

export interface ProcBridgeStatus {
  enabled: boolean;
  display_name: string;
  sidecar_online: boolean;
  binary_installed: boolean;
  api_port: number;
  brand?: ProcBridgeBrand;
  engine?: ProcBridgeEngineStatus;
  rules: ProcBridgeRule[];
  upstreams: ProcBridgeUpstream[];
  connections: ProcBridgeConnection[];
  error?: string;
}

export interface ProcBridgeTrafficLogConfig {
  enabled: boolean;
  granularity: 'hourly' | 'daily' | string;
  log_dir: string;
}

export interface ProcBridgeProcessTraffic {
  name: string;
  bytes_up: number;
  bytes_down: number;
  connections: number;
}

export interface ProcBridgeTrafficLogEntry {
  period: string;
  granularity: string;
  total_up: number;
  total_down: number;
  total_bytes: number;
  updated_at: string;
  processes: ProcBridgeProcessTraffic[];
}

export interface ProcBridgeTrafficSummary {
  config: ProcBridgeTrafficLogConfig;
  effective_log_dir: string;
  current_log_file: string;
  current: ProcBridgeTrafficLogEntry;
  history: ProcBridgeTrafficLogEntry[];
}
