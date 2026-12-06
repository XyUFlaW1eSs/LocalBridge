import type { Locale, ThemeMode } from '../types';

const zhCN = {
  // Brand & Shell
  appTitle: 'LocalBridge',
  appSubtitle: '局域网工作台',
  navLabel: '主导航',
  subNavLabel: '功能切换',
  connectionConnected: '本机服务 · 已连接',
  connectionOffline: '连接异常',
  connectionConnecting: '正在连接…',
  lanReady: '局域网就绪',
  lanLocalOnly: '仅限本机访问',
  themeLight: '浅色',
  themeSystem: '跟随系统',
  themeDark: '深色',
  themeLabel: '外观主题',
  langLabel: '界面语言',
  langSwitchTo: 'EN',
  langSwitchAria: '切换到英文',
  sidebarFootnote: '文件与数据仅在局域网本机流转，不经云端。',
  windowControlsLabel: '窗口控制',
  windowMinimize: '最小化',
  windowMaximize: '最大化',
  windowRestore: '还原',
  windowClose: '关闭',

  // Tools & Sub-views
  toolFileTransfer: '文件传输',
  toolClipboard: '剪贴板',
  toolSettings: '设置',
  subShares: '文件分享',
  subReceives: '接收记录',

  // Common actions & states
  copyUrl: '复制链接',
  copiedUrl: '链接已复制',
  copyFailed: '无法自动复制，请手动选择链接',
  refresh: '刷新',
  clearAll: '一键清除',
  deleteAction: '删除',
  clearAction: '清除',
  cancel: '取消',
  confirm: '确认',
  close: '关闭',
  loadingModule: '正在加载模块…',
  statusActiveShare: '生效中',
  statusActiveUpload: '传输中',
  statusPending: '待确认',
  statusCompleted: '已完成',
  statusFailed: '失败',
  statusRejected: '已拒绝',
  statusMixed: '多状态',
  statusExpired: '已过期',
  fileCount: '{count} 个文件',
  moreFilesBadge: '+{count}',
  createdAt: '创建于 {time}',
  updatedAt: '更新于 {time}',
  completedAt: '完成于 {time}',
  expiresAt: '有效期至 {time}',
  offlineQrHint: '二维码在本机离线生成，手机扫码即可直接打开。',
  lanUnavailableBadge: '局域网地址不可用',

  // Shares view
  sharesTitle: '文件分享',
  sharesSubtitle: '拖入或选择文件，生成可扫码直连的局域网分享。',
  dropzoneTitle: '选择多个文件，或拖拽到这里',
  dropzoneDesc: '文件仅保存至本机受控目录，绝不暴露源文件路径。',
  dropzoneUploading: '正在上传 {count} 个文件… {percent}%',
  sharesEmptyTitle: '还没有分享记录',
  sharesEmptyDesc: '一次选择的多个文件会合并为一条分享，右侧可随时查看二维码。',
  shareCreated: '分享已创建',
  shareDeleted: '分享已清除',
  sharesCleared: '分享记录已清除',
  shareClearAllTitle: '清除全部文件分享？',
  shareClearAllDesc: '将立即撤销所有当前生效的分享链接和二维码，其他设备将无法继续下载。',
  shareClearAllConfirm: '确认清除全部',
  inspectorTitle: '分享详情与二维码',
  inspectorEmptyTitle: '选择一条分享查看二维码',
  inspectorEmptyDesc: '点击左侧任意分享卡片，即可在这里扫码、复制链接或检查文件校验值。',
  inspectorFilesTitle: '包含文件（{count}）',
  inspectorNoLanUrl: '当前没有可供其他设备访问的局域网地址，请在设置中选择有效网卡。',
  inspectorGeneratingUrl: '正在生成局域网链接…',
  inspectorQrAlt: '分享二维码',
  showSha256: '显示 SHA-256',
  hideSha256: '隐藏 SHA-256',
  lanCurrentAddress: '当前局域网地址',

  // Receives view
  receivesTitle: '接收记录',
  receivesSubtitle: '通过右侧二维码向本机发送文件，并在左侧审批与管理接收会话。',
  receivesEmptyTitle: '还没有接收记录',
  receivesEmptyDesc: '用手机扫描右侧二维码后，上传的文件会实时出现在这里。',
  receivesClearedNotice: '接收记录已清除（本地文件已保留）',
  receiveClearAllTitle: '清除全部接收记录？',
  receiveClearAllDesc: '仅清空界面中的接收历史记录，已保存到本机目录的文件会被完整保留。',
  receiveClearAllConfirm: '确认清除记录',
  receiveDeleted: '记录已删除',
  pendingApprovalsTitle: '待确认的接收请求（{count}）',
  pendingApprovalsSubtitle: '确认后发送端将自动开始传输文件，拒绝则会立即中止。',
  approveAction: '允许',
  rejectAction: '拒绝',
  approveSuccess: '已允许接收，发送端将继续上传',
  rejectSuccess: '已拒绝接收',
  failureReason: '原因：{reason}',
  mobileStageTitle: '手机上传入口',
  mobileStageDesc: '使用手机扫描下方二维码或打开链接，即可将文件直传到本机。',
  mobileStageQrAlt: '接收二维码',
  mobileStageQrUnavailable: '二维码暂不可用，请稍后刷新。',
  mobileStageNoLan: '当前没有可供其他设备访问的局域网地址，请先在设置中检查网络。',
  receiveUrlCopied: '接收链接已复制',
  receiveUrlCopyFailed: '无法复制接收链接，请手动选择链接',
  sessionExpand: '展开会话详情',
  sessionCollapse: '收起会话详情',

  // Clipboard view
  clipboardTitle: '剪贴板',
  clipboardSubtitle: '查看剪贴板同步服务状态，并快速复制 iPhone 快捷指令接口地址。',
  clipboardStatusTitle: '服务运行状态',
  clipboardStatusActive: '运行中',
  clipboardStatusHasLatest: '已捕获最近文本',
  clipboardStatusEmpty: '暂无最近文本',
  clipboardStatusAuthRequired: '需要认证凭据',
  clipboardStatusAuthDesc: '当前服务端启用了访问认证，剪贴板状态接口需要有效凭据或本机放行。',
  clipboardStatusUnavailable: '服务暂不可用',
  clipboardStatusUnavailableDesc: '未能获取剪贴板模块状态，请确认 LocalBridge 剪贴板模块已启用。',
  clipboardStatusLoading: '正在检测剪贴板状态…',
  clipboardPrivacyNote: '为保护隐私，本桌面端仅展示模块运行状态与接口地址，绝不读取或明文显示剪贴板正文。',
  clipboardLanCardTitle: '局域网服务基址',
  clipboardLanCardDesc: '在 iPhone 快捷指令或同一局域网设备中使用以下地址访问剪贴板 API。',
  clipboardShortcutsTitle: 'iPhone 快捷指令接口',
  clipboardPushTitle: '推送文本到 Windows（Push）',
  clipboardPushDesc: '将手机剪贴板文本发送到本机 Windows 剪贴板。支持 text/plain 或 JSON 请求体。',
  clipboardPullTitle: '从 Windows 拉取文本（Pull）',
  clipboardPullDesc: '获取本机最新捕获的剪贴板文本（需要携带 Bearer Token 认证头）。',
  clipboardAuthHint: '认证头：Authorization: Bearer <你的配对 Token>',
  clipboardPayloadHint: 'JSON 示例：{"content": "剪贴板文本"}',
  clipboardCopyEndpoint: '复制接口地址',
  clipboardEndpointCopied: '接口地址已复制',

  // Settings view
  settingsTitle: '设置',
  settingsSubtitle: '开关更改立即生效；点击“保存设置”后将在下次启动时保持生效，配置不含密码或分享 Token。',
  settingsUnsavedBanner: '当前有未保存的更改：已立即生效，点击“保存设置”后下次启动将继续生效；直接退出将恢复为上次保存的设置。',
  settingsGroupNetwork: '网络与局域网地址',
  settingsGroupDesktop: '桌面与系统集成',
  settingsGroupTransfer: '传输与提示音',
  settingLanAddress: '分享地址',
  settingLanEffective: '当前有效地址：{address}。留空表示自动选择最佳地址。',
  settingLanNone: '当前没有可供其他设备访问的地址。留空表示自动选择最佳地址。',
  settingLanAuto: '自动选择最佳地址',
  settingLanAutoWithCurrent: '自动选择最佳地址（当前 {address}）',
  settingLanStale: '{address} · 当前不可用',
  settingLanVirtual: '虚拟接口',
  settingLanFallbackInterface: '网络接口',
  settingAutoStart: '开机自启',
  settingAutoStartDesc: '在 Windows 当前用户注册表中启用或关闭开机启动。',
  settingMinimizeToTray: '关闭最小化托盘',
  settingMinimizeToTrayDesc: '开启后关闭原生窗口会隐藏到托盘；从托盘可再次恢复。',
  settingTrayMemoryMode: '托盘内存回收',
  settingTrayMemoryModeDesc: '控制窗口隐藏到系统托盘后何时释放 WebView2 渲染内存（默认延迟 60 秒释放）。',
  trayMemoryModeHide: '仅隐藏窗口（常驻内存）',
  trayMemoryModeDelayedRelease: '延迟 60 秒释放（推荐）',
  trayMemoryModeImmediateRelease: '隐藏时立即释放',
  settingExplorerMenu: 'Explorer 右键菜单',
  settingExplorerMenuDesc: '在当前用户 Explorer 文件菜单中添加或移除“通过 LocalBridge 分享”。',
  settingAutoAccept: '自动接受',
  settingAutoAcceptDesc: '开启后直接接收；关闭时需在“接收记录”中逐项允许或拒绝。',
  settingNotificationSound: '通知声音',
  settingNotificationSoundDesc: '控制 Windows 文件完成通知的声音总开关。',
  settingSendSound: '发送提示音',
  settingSendSoundDesc: '其他设备完整下载文件后播放提示音。',
  settingReceiveSound: '接收提示音',
  settingReceiveSoundDesc: '文件接收完成时播放提示音。',
  settingsSave: '保存设置',
  settingsDiscard: '放弃未保存更改',
  settingsReset: '恢复默认',
  settingsAppliedUnsaved: '已立即生效（点击“保存设置”可在下次启动保留）',
  settingsAppliedSynced: '已与上次保存的设置一致',
  settingsSaved: '设置已保存，下次启动将继续生效',
  settingsDiscarded: '已还原为上次保存的设置',
  settingsResetApplied: '已应用默认设置（点击“保存设置”可在下次启动保留）',
  settingsResetModalTitle: '恢复默认设置？',
  settingsResetModalDesc: '恢复默认设置将立即关闭开机自启、Explorer 集成并恢复其他默认项（仅保留提示音开启，需点击“保存设置”才会在下次启动生效），是否继续？',
  settingsResetModalConfirm: '恢复默认设置',
} as const;

export type TranslationKey = keyof typeof zhCN;

const en: Record<TranslationKey, string> = {
  // Brand & Shell
  appTitle: 'LocalBridge',
  appSubtitle: 'LAN Workspace',
  navLabel: 'Primary navigation',
  subNavLabel: 'Section switcher',
  connectionConnected: 'Local service · Connected',
  connectionOffline: 'Connection issue',
  connectionConnecting: 'Connecting…',
  lanReady: 'LAN ready',
  lanLocalOnly: 'Localhost only',
  themeLight: 'Light',
  themeSystem: 'System',
  themeDark: 'Dark',
  themeLabel: 'Appearance',
  langLabel: 'Language',
  langSwitchTo: '中文',
  langSwitchAria: 'Switch to Simplified Chinese',
  sidebarFootnote: 'All files stay on your local network. Zero cloud relay.',
  windowControlsLabel: 'Window controls',
  windowMinimize: 'Minimize',
  windowMaximize: 'Maximize',
  windowRestore: 'Restore',
  windowClose: 'Close',

  // Tools & Sub-views
  toolFileTransfer: 'File Transfer',
  toolClipboard: 'Clipboard',
  toolSettings: 'Settings',
  subShares: 'Shares',
  subReceives: 'Receives',

  // Common actions & states
  copyUrl: 'Copy URL',
  copiedUrl: 'URL copied',
  copyFailed: 'Unable to copy automatically; select the URL manually',
  refresh: 'Refresh',
  clearAll: 'Clear all',
  deleteAction: 'Delete',
  clearAction: 'Remove',
  cancel: 'Cancel',
  confirm: 'Confirm',
  close: 'Close',
  loadingModule: 'Loading module…',
  statusActiveShare: 'Active',
  statusActiveUpload: 'Transferring',
  statusPending: 'Pending',
  statusCompleted: 'Completed',
  statusFailed: 'Failed',
  statusRejected: 'Rejected',
  statusMixed: 'Mixed',
  statusExpired: 'Expired',
  fileCount: '{count} files',
  moreFilesBadge: '+{count}',
  createdAt: 'Created {time}',
  updatedAt: 'Updated {time}',
  completedAt: 'Completed {time}',
  expiresAt: 'Expires {time}',
  offlineQrHint: 'QR code is generated offline on this PC. Scan from your phone to open directly.',
  lanUnavailableBadge: 'LAN URL unavailable',

  // Shares view
  sharesTitle: 'File Shares',
  sharesSubtitle: 'Drop or pick files to create a scannable LAN share link.',
  dropzoneTitle: 'Choose files, or drop them here',
  dropzoneDesc: 'Uploaded into your controlled LocalBridge store without exposing local paths.',
  dropzoneUploading: 'Uploading {count} file(s)… {percent}%',
  sharesEmptyTitle: 'No active shares yet',
  sharesEmptyDesc: 'Multiple files selected together appear as one share. Select any card to view its QR code.',
  shareCreated: 'Share created',
  shareDeleted: 'Share removed',
  sharesCleared: 'All shares cleared',
  shareClearAllTitle: 'Clear all file shares?',
  shareClearAllDesc: 'All active share links and QR codes will be revoked immediately.',
  shareClearAllConfirm: 'Clear all shares',
  inspectorTitle: 'QR Code & Details',
  inspectorEmptyTitle: 'Select a share to inspect',
  inspectorEmptyDesc: 'Choose any share on the left to scan its QR code, copy the link, or verify SHA-256 digests.',
  inspectorFilesTitle: 'Included Files ({count})',
  inspectorNoLanUrl: 'No LAN address is available for other devices. Check your network adapter in Settings.',
  inspectorGeneratingUrl: 'Generating LAN link…',
  inspectorQrAlt: 'Share QR code',
  showSha256: 'Show SHA-256',
  hideSha256: 'Hide SHA-256',
  lanCurrentAddress: 'Active LAN address',

  // Receives view
  receivesTitle: 'Receives',
  receivesSubtitle: 'Scan the QR code on the right from your phone, then approve and track incoming sessions here.',
  receivesEmptyTitle: 'No receive history yet',
  receivesEmptyDesc: 'Scan the upload QR code on the right and incoming files will appear here in real time.',
  receivesClearedNotice: 'Receive history cleared (local files preserved)',
  receiveClearAllTitle: 'Clear receive history?',
  receiveClearAllDesc: 'This clears the history list only. Files already saved on disk are kept intact.',
  receiveClearAllConfirm: 'Clear history',
  receiveDeleted: 'Record deleted',
  pendingApprovalsTitle: 'Pending Approvals ({count})',
  pendingApprovalsSubtitle: 'Approving lets the sender stream the file immediately; rejecting cancels the transfer.',
  approveAction: 'Approve',
  rejectAction: 'Reject',
  approveSuccess: 'Approved — sender will resume upload',
  rejectSuccess: 'Transfer rejected',
  failureReason: 'Reason: {reason}',
  mobileStageTitle: 'Mobile Upload Entry',
  mobileStageDesc: 'Scan the QR code or open the link on your phone to send files directly to this PC.',
  mobileStageQrAlt: 'Mobile upload QR code',
  mobileStageQrUnavailable: 'QR code temporarily unavailable. Try refreshing.',
  mobileStageNoLan: 'Upload entry unavailable: no reachable LAN address detected.',
  receiveUrlCopied: 'Upload URL copied',
  receiveUrlCopyFailed: 'Unable to copy upload URL; select the link manually',
  sessionExpand: 'Expand session details',
  sessionCollapse: 'Collapse session details',

  // Clipboard view
  clipboardTitle: 'Clipboard',
  clipboardSubtitle: 'Check clipboard bridge status and copy endpoints for iPhone Shortcuts.',
  clipboardStatusTitle: 'Service Status',
  clipboardStatusActive: 'Running',
  clipboardStatusHasLatest: 'Latest text captured',
  clipboardStatusEmpty: 'No text captured yet',
  clipboardStatusAuthRequired: 'Authentication required',
  clipboardStatusAuthDesc: 'Bearer authentication is active; status endpoint requires authorization or loopback access.',
  clipboardStatusUnavailable: 'Unavailable',
  clipboardStatusUnavailableDesc: 'Could not reach the clipboard module status endpoint.',
  clipboardStatusLoading: 'Checking clipboard status…',
  clipboardPrivacyNote: 'For privacy, the desktop UI only shows module health and API endpoints — clipboard plaintext is never fetched or displayed.',
  clipboardLanCardTitle: 'LAN Base URL',
  clipboardLanCardDesc: 'Use this base address in iPhone Shortcuts or any trusted device on the same LAN.',
  clipboardShortcutsTitle: 'iPhone Shortcuts Endpoints',
  clipboardPushTitle: 'Push Text to Windows',
  clipboardPushDesc: 'Send phone clipboard text to Windows clipboard. Accepts text/plain or JSON body.',
  clipboardPullTitle: 'Pull Text from Windows',
  clipboardPullDesc: 'Fetch the latest Windows clipboard text (requires Authorization Bearer header).',
  clipboardAuthHint: 'Header: Authorization: Bearer <your pairing token>',
  clipboardPayloadHint: 'JSON body: {"content": "clipboard text"}',
  clipboardCopyEndpoint: 'Copy endpoint',
  clipboardEndpointCopied: 'Endpoint copied',

  // Settings view
  settingsTitle: 'Settings',
  settingsSubtitle: 'Changes take effect immediately; click "Save settings" to persist across restarts. No passwords or tokens are stored here.',
  settingsUnsavedBanner: 'Unsaved runtime changes are active now. Click "Save settings" to keep them after restart, or exit to revert to the last saved configuration.',
  settingsGroupNetwork: 'Network & LAN Address',
  settingsGroupDesktop: 'Desktop & System Integration',
  settingsGroupTransfer: 'Transfer & Sound',
  settingLanAddress: 'Share Address',
  settingLanEffective: 'Effective address: {address}. Leave automatic to choose the best adapter.',
  settingLanNone: 'No address currently reachable from other devices. Leave automatic to detect one.',
  settingLanAuto: 'Auto-select best address',
  settingLanAutoWithCurrent: 'Auto-select best address (current: {address})',
  settingLanStale: '{address} · unavailable',
  settingLanVirtual: 'Virtual',
  settingLanFallbackInterface: 'Adapter',
  settingAutoStart: 'Launch at startup',
  settingAutoStartDesc: 'Enable or disable Windows current-user startup registry entry.',
  settingMinimizeToTray: 'Minimize to tray on close',
  settingMinimizeToTrayDesc: 'Hide the native window to the system tray when closed; reopen anytime from tray.',
  settingTrayMemoryMode: 'Tray memory mode',
  settingTrayMemoryModeDesc: 'Choose when WebView2 renderer memory is released after hiding the window to the tray (defaults to 60s delay).',
  trayMemoryModeHide: 'Hide only (keep warm)',
  trayMemoryModeDelayedRelease: 'Release after 60s (Recommended)',
  trayMemoryModeImmediateRelease: 'Release immediately on hide',
  settingExplorerMenu: 'Explorer context menu',
  settingExplorerMenuDesc: 'Add or remove "Share via LocalBridge" in the Windows Explorer file context menu.',
  settingAutoAccept: 'Auto-accept incoming files',
  settingAutoAcceptDesc: 'Receive files automatically when enabled; otherwise approve or reject each upload in Receives.',
  settingNotificationSound: 'Notification sound',
  settingNotificationSoundDesc: 'Master toggle for Windows transfer completion notification sounds.',
  settingSendSound: 'Send completion chime',
  settingSendSoundDesc: 'Play a sound after another device finishes downloading a shared file.',
  settingReceiveSound: 'Receive completion chime',
  settingReceiveSoundDesc: 'Play a sound when an incoming file finishes saving.',
  settingsSave: 'Save settings',
  settingsDiscard: 'Discard unsaved changes',
  settingsReset: 'Restore defaults',
  settingsAppliedUnsaved: 'Applied immediately (click "Save settings" to keep on next launch)',
  settingsAppliedSynced: 'Matches last saved settings',
  settingsSaved: 'Settings saved for future launches',
  settingsDiscarded: 'Reverted to last saved settings',
  settingsResetApplied: 'Defaults applied (click "Save settings" to keep on next launch)',
  settingsResetModalTitle: 'Restore default settings?',
  settingsResetModalDesc: 'Restoring defaults will immediately disable launch at startup, remove Explorer integration, and reset other options (keeping sounds enabled; click "Save settings" to persist). Continue?',
  settingsResetModalConfirm: 'Restore defaults',
};

const DICTIONARIES: Record<Locale, Record<TranslationKey, string>> = {
  'zh-CN': zhCN,
  en,
};

const memoryStore = new Map<string, string>();

function readStorage(key: string): string | null {
  try {
    if (typeof window !== 'undefined' && window.localStorage) {
      return window.localStorage.getItem(key);
    }
  } catch {
    // Fallback to memory store in restricted WebView contexts
  }
  return memoryStore.get(key) ?? null;
}

function writeStorage(key: string, value: string): void {
  memoryStore.set(key, value);
  try {
    if (typeof window !== 'undefined' && window.localStorage) {
      window.localStorage.setItem(key, value);
    }
  } catch {
    // Ignore storage quota / security errors
  }
}

export const LOCALE_STORAGE_KEY = 'localbridge.locale';
export const THEME_STORAGE_KEY = 'localbridge.theme';

export function loadLocale(): Locale {
  const saved = readStorage(LOCALE_STORAGE_KEY);
  return saved === 'en' ? 'en' : 'zh-CN';
}

export function saveLocale(locale: Locale): void {
  writeStorage(LOCALE_STORAGE_KEY, locale);
}

export function loadTheme(): ThemeMode {
  const saved = readStorage(THEME_STORAGE_KEY);
  if (saved === 'light' || saved === 'dark' || saved === 'system') {
    return saved;
  }
  return 'system';
}

export function saveTheme(theme: ThemeMode): void {
  writeStorage(THEME_STORAGE_KEY, theme);
}

export function t(
  locale: Locale,
  key: TranslationKey,
  params?: Record<string, string | number>
): string {
  const dict = DICTIONARIES[locale] ?? DICTIONARIES['zh-CN'];
  let text = dict[key] ?? DICTIONARIES['zh-CN'][key] ?? key;
  if (params) {
    for (const [k, v] of Object.entries(params)) {
      text = text.replaceAll(`{${k}}`, String(v));
    }
  }
  return text;
}
