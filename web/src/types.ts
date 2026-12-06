export type ThemeMode = 'system' | 'light' | 'dark';
export type Locale = 'zh-CN' | 'en';
export type RouteHash = 'shares' | 'receives' | 'clipboard' | 'settings';
export type ConnectionState = 'connecting' | 'connected' | 'error';
export type TrayMemoryMode = 'hide' | 'delayed_release' | 'immediate_release';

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
  notification_sound: boolean;
  send_sound: boolean;
  receive_sound: boolean;
  lan_address: string;
}

export interface SettingsView extends SettingsPayload {
  has_unsaved_changes: boolean;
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
