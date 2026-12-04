const VALID_VIEWS = new Set(['shares', 'receives', 'settings']);
const state = {
  view: 'shares',
  shares: [],
  receives: [],
  uploads: [],
  settings: null,
  qr: {},
  qrStamps: {},
  openShare: null,
  receiver: null,
  receiveQR: null,
  openReceiveSession: null,
  settingsBusy: false,
  clearingReceives: false,
  snapshots: { shares: '', receives: '', settings: '' },
};

const $ = (s) => document.querySelector(s);

function notice(text, error) {
  const n = $('#notice');
  n.textContent = text;
  n.className = 'notice' + (error ? ' error' : '');
  n.hidden = false;
  clearTimeout(notice.timer);
  notice.timer = setTimeout(() => {
    n.hidden = true;
  }, 5000);
}

async function api(path, options = {}) {
  const r = await fetch(path, options);
  const id = r.headers.get('X-Request-ID') || '';
  let b = {};
  try {
    b = await r.json();
  } catch {}
  if (!r.ok) {
    const error = new Error((b.error || r.statusText) + (id ? ' · request_id ' + id : ''));
    error.status = r.status;
    throw error;
  }
  return b;
}

function esc(v) {
  return String(v ?? '').replace(/[&<>'"]/g, (c) => ({
    '&': '&amp;',
    '<': '&lt;',
    '>': '&gt;',
    "'": '&#39;',
    '"': '&quot;',
  }[c]));
}

function size(n) {
  if (n < 1024) return n + ' B';
  if (n < 1048576) return (n / 1024).toFixed(1) + ' KB';
  if (n < 1073741824) return (n / 1048576).toFixed(1) + ' MB';
  return (n / 1073741824).toFixed(2) + ' GB';
}

function when(v) {
  return v ? new Date(v).toLocaleString() : '—';
}

function key() {
  return 'gui-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2);
}

function qrStamp(url) {
  if (!url) return 0;
  if (!state.qrStamps[url]) {
    state.qrStamps[url] = Date.now();
  }
  return state.qrStamps[url];
}

function statusLabel(status, kind) {
  switch (status) {
    case 'active':
      return kind === 'share' ? '生效中' : '传输中';
    case 'pending':
      return '待确认';
    case 'completed':
      return '已完成';
    case 'failed':
      return '失败';
    case 'rejected':
      return '已拒绝';
    case 'mixed':
      return '多状态';
    default:
      return status || '';
  }
}

function viewFromHash() {
  const raw = (window.location.hash || '').replace(/^#\/?/, '').trim();
  return VALID_VIEWS.has(raw) ? raw : 'shares';
}

async function loadReceiveEntry() {
  let receiver;
  try {
    receiver = await api('/api/v1/files/receivers/active');
  } catch (e) {
    if (e.status !== 404) throw e;
    receiver = await api('/api/v1/files/receivers/ensure', { method: 'POST' });
  }
  if (!receiver.url) {
    state.receiver = receiver;
    state.receiveQR = null;
    return;
  }
  if (!state.receiver || state.receiver.id !== receiver.id || state.receiver.url !== receiver.url) {
    state.receiveQR = null;
  }
  state.receiver = receiver;
  if (!state.receiveQR || state.receiveQR.url !== receiver.url) {
    try {
      state.receiveQR = await api('/api/v1/files/receivers/active/qr');
    } catch (e) {
      if (e.status === 404 || e.status === 503) state.receiveQR = null;
      else throw e;
    }
  }
}

function sharesSnapshot() {
  const s = state.settings || {};
  return JSON.stringify({
    shares: state.shares,
    lanBase: s.lan_base_url || '',
    lanNotice: s.lan_address_notice || '',
    openShare: state.openShare,
    qr: state.openShare ? state.qr[state.openShare] || null : null,
  });
}

function receivesSnapshot() {
  return JSON.stringify({
    receives: state.receives,
    uploads: state.uploads,
    receiver: state.receiver,
    receiveQR: state.receiveQR,
    openReceiveSession: state.openReceiveSession,
  });
}

function settingsSnapshot() {
  return JSON.stringify(state.settings || {});
}

let refreshPromise = null;
let refreshQueued = false;
let sseRefreshTimer = null;
let pollTimer = null;
let eventSource = null;
let sseHasOpened = false;
let lastFocusRefreshAt = 0;
let initialized = false;

function pollIntervalMs() {
  if (
    state.view === 'receives' ||
    state.uploads.some((u) => u.status === 'active' || u.status === 'pending')
  ) {
    return 2000;
  }
  return 15000;
}

function schedulePoll() {
  clearTimeout(pollTimer);
  pollTimer = setTimeout(() => {
    pollTimer = null;
    if (!refreshPromise) {
      refresh();
    } else {
      schedulePoll();
    }
  }, pollIntervalMs());
}

function scheduleSSERefresh() {
  if (sseRefreshTimer) return;
  sseRefreshTimer = setTimeout(() => {
    sseRefreshTimer = null;
    refresh();
  }, 250);
}

function connectEvents() {
  if (typeof EventSource === 'undefined' || eventSource) return;
  eventSource = new EventSource('/api/v1/files/events');
  eventSource.addEventListener('receives', scheduleSSERefresh);
  eventSource.onmessage = scheduleSSERefresh;
  eventSource.onopen = () => {
    if (sseHasOpened) {
      scheduleSSERefresh();
    } else {
      sseHasOpened = true;
    }
  };
}

function triggerFocusRefresh() {
  const now = Date.now();
  if (now - lastFocusRefreshAt < 1000) return;
  lastFocusRefreshAt = now;
  refresh();
}

async function refresh() {
  if (refreshPromise) {
    refreshQueued = true;
    return refreshPromise;
  }
  refreshPromise = (async () => {
    try {
      const x = await Promise.all([
        api('/api/v1/files/shares'),
        api('/api/v1/files/receives'),
        api('/api/v1/settings'),
        loadReceiveEntry(),
      ]);
      const previousBase = state.settings && state.settings.lan_base_url;
      state.shares = x[0].shares || [];
      state.receives = x[1].receives || [];
      state.uploads = x[1].uploads || [];
      state.settings = x[2];
      if (previousBase !== state.settings.lan_base_url) {
        state.qr = {};
        state.qrStamps = {};
      }
      if (state.openShare && !state.shares.some((s) => s.id === state.openShare)) {
        state.openShare = null;
      }
      renderChanged();
      $('#connection').innerHTML = '<span class="dot"></span>本机服务 · 已连接';
    } catch (e) {
      notice(e.message, true);
      $('#connection').innerHTML = '<span class="dot error"></span>连接异常';
    } finally {
      refreshPromise = null;
      schedulePoll();
    }
  })();
  await refreshPromise;
  if (refreshQueued) {
    refreshQueued = false;
    return refresh();
  }
}

function renderChanged() {
  const nextShares = sharesSnapshot();
  if (nextShares !== state.snapshots.shares) {
    renderShares();
  }
  const nextReceives = receivesSnapshot();
  if (nextReceives !== state.snapshots.receives) {
    renderReceives();
  }
  const settingsEl = $('#view-settings');
  const editingSettings = state.settingsBusy || (settingsEl && settingsEl.contains(document.activeElement));
  const nextSettings = settingsSnapshot();
  if (!editingSettings && nextSettings !== state.snapshots.settings) {
    renderSettings();
  }
}

function shareRow(s) {
  const open = state.openShare === s.id;
  const total = s.files.reduce((a, f) => a + f.size, 0);
  const q = state.qr[s.id];
  const usable = !!((state.settings || {}).lan_base_url);
  const copy = usable
    ? '<button type="button" class="button small" data-copy="' + esc(s.id) + '">复制 URL</button>'
    : '<span class="status failed">局域网地址不可用</span>';
  const statusCls = s.status === 'failed' ? ' failed' : s.status === 'active' ? '' : '';
  let h =
    '<article class="share-row"><div class="share-summary"><div class="row-main"><div class="file-symbol">⇧</div><div class="row-body"><div class="row-title">' +
    s.files.length +
    ' 个文件</div><div class="row-meta">' +
    size(total) +
    ' · 创建于 ' +
    when(s.created_at) +
    '</div></div></div><div class="row-actions"><span class="status' +
    statusCls +
    '">' +
    esc(statusLabel(s.status, 'share')) +
    '</span>' +
    copy +
    '<button type="button" class="disclosure" data-open="' +
    esc(s.id) +
    '" aria-expanded="' +
    open +
    '">' +
    (open ? '⌃' : '⌄') +
    '</button><button type="button" class="button small danger" data-delete="' +
    esc(s.id) +
    '">清除</button></div></div>';
  if (open) {
    h +=
      '<div class="share-details"><div class="share-link">' +
      esc(q ? q.url : usable ? '正在生成 URL…' : '当前没有可用的局域网 URL') +
      '</div>';
    if (q) {
      h +=
        '<div class="qr-wrap"><img alt="分享二维码" src="/api/v1/files/shares/' +
        encodeURIComponent(s.id) +
        '/qr.png?ts=' +
        qrStamp(q.url) +
        '"><div class="qr-caption">使用手机扫描<br>有效期至 ' +
        when(q.expires_at) +
        '<br>二维码在本机离线生成。</div></div>';
    }
    h +=
      s.files
        .map(
          (f) =>
            '<div class="file-line"><span>' +
            esc(f.name) +
            '<br><small>' +
            esc(f.mime_type) +
            ' · ' +
            esc(f.sha256) +
            '</small></span><span>' +
            size(f.size) +
            '</span></div>'
        )
        .join('') + '</div>';
  }
  return h + '</article>';
}

function renderShares() {
  const v = $('#view-shares');
  const s = state.settings || {};
  const base = s.lan_base_url || '';
  const noticeText = s.lan_address_notice || '';
  const access =
    '<div class="network-access"><div><div class="setting-name">局域网访问地址</div><div class="setting-desc">' +
    (base ? '当前分享和二维码使用：' : '当前没有可供其他设备访问的地址。') +
    '</div></div><code>' +
    esc(base || '仅限本机访问') +
    '</code>' +
    (noticeText ? '<div class="row-meta">' + esc(noticeText) + '</div>' : '') +
    '</div>';
  v.innerHTML =
    '<div class="section-head"><div><h1>文件分享</h1><p class="lede">选择文件或拖入这里，生成一条可扫码访问的局域网分享。</p></div><div class="actions"><button type="button" class="button danger small" id="clear-shares">一键清除</button></div></div>' +
    access +
    '<label class="dropzone" id="dropzone"><input id="file-input" class="visually-hidden" type="file" multiple><div class="drop-icon">＋</div><strong>选择多个文件，或拖拽到这里</strong><p>文件只上传到本机 LocalBridge 受控目录，不会暴露本地路径。</p></label><div class="list">' +
    (state.shares.length
      ? state.shares.map(shareRow).join('')
      : '<div class="empty">还没有分享记录<br><span class="subtle">一次选择的多个文件会显示为一条记录。</span></div>') +
    '</div>';
  state.snapshots.shares = sharesSnapshot();
  bindShares();
}

async function bindShares() {
  const input = $('#file-input');
  const drop = $('#dropzone');
  input.onchange = () => {
    const files = [...input.files];
    input.value = '';
    uploadFiles(files);
  };
  ['dragenter', 'dragover'].forEach((e) =>
    drop.addEventListener(e, (x) => {
      x.preventDefault();
      drop.classList.add('dragover');
    })
  );
  drop.addEventListener('dragleave', (x) => {
    if (!drop.contains(x.relatedTarget)) {
      drop.classList.remove('dragover');
    }
  });
  drop.addEventListener('drop', (e) => {
    e.preventDefault();
    drop.classList.remove('dragover');
    uploadFiles([...e.dataTransfer.files]);
  });
  $('#clear-shares').onclick = async () => {
    try {
      await api('/api/v1/files/shares', { method: 'DELETE' });
      state.shares = [];
      state.qr = {};
      state.openShare = null;
      renderShares();
      notice('分享记录已清除');
    } catch (e) {
      notice(e.message, true);
    }
  };
  document.querySelectorAll('[data-open]').forEach(
    (b) =>
      (b.onclick = async () => {
        const id = b.dataset.open;
        state.openShare = state.openShare === id ? null : id;
        if (state.openShare && !state.qr[state.openShare]) {
          try {
            state.qr[state.openShare] = await api('/api/v1/files/shares/' + encodeURIComponent(state.openShare) + '/qr');
          } catch (e) {
            notice(e.message, true);
          }
        }
        renderShares();
      })
  );
  document.querySelectorAll('[data-delete]').forEach(
    (b) =>
      (b.onclick = async () => {
        try {
          await api('/api/v1/files/shares/' + encodeURIComponent(b.dataset.delete), { method: 'DELETE' });
          state.shares = state.shares.filter((s) => s.id !== b.dataset.delete);
          delete state.qr[b.dataset.delete];
          if (state.openShare === b.dataset.delete) state.openShare = null;
          renderShares();
          notice('分享已清除');
        } catch (e) {
          notice(e.message, true);
        }
      })
  );
  document.querySelectorAll('[data-copy]').forEach(
    (b) =>
      (b.onclick = async () => {
        try {
          const q =
            state.qr[b.dataset.copy] ||
            (await api('/api/v1/files/shares/' + encodeURIComponent(b.dataset.copy) + '/qr'));
          state.qr[b.dataset.copy] = q;
          await navigator.clipboard.writeText(q.url);
          notice('分享 URL 已复制');
        } catch (e) {
          notice(e.message, true);
        }
      })
  );
}

async function uploadFiles(files) {
  if (!files.length) return;
  const form = new FormData();
  files.forEach((f) => form.append('files', f, f.name));
  try {
    notice('正在上传 ' + files.length + ' 个文件…');
    const s = await api('/api/v1/files/browser-shares', {
      method: 'POST',
      headers: { 'Idempotency-Key': key() },
      body: form,
    });
    state.shares.unshift(s);
    state.openShare = s.id;
    try {
      state.qr[s.id] = await api('/api/v1/files/shares/' + encodeURIComponent(s.id) + '/qr');
    } catch {}
    renderShares();
    notice('分享已创建');
  } catch (e) {
    notice(e.message, true);
  }
}

function receiveEntry() {
  const r = state.receiver || {};
  const usable = !!r.url;
  const qr = usable && state.receiveQR;
  const link = usable
    ? '<a class="receive-link" href="' + esc(r.url) + '">' + esc(r.url) + '</a>'
    : '<span class="receive-link unavailable">当前没有可供其他设备访问的局域网地址</span>';
  const copy = '<button type="button" class="button small" data-copy-receive ' + (usable ? '' : 'disabled') + '>复制 URL</button>';
  const image = qr
    ? '<div class="qr-wrap"><img alt="接收二维码" src="/api/v1/files/receivers/active/qr.png?ts=' +
      qrStamp(qr.url) +
      '"><div class="qr-caption">使用手机扫描<br>有效期至 ' +
      when(qr.expires_at) +
      '<br>二维码在本机离线生成。</div></div>'
    : usable
      ? '<div class="row-meta">二维码暂不可用，请稍后刷新。</div>'
      : '<div class="row-meta">接收入口不可用：未发现可供其他设备访问的地址。</div>';
  return (
    '<article class="receive-entry"><div class="section-head"><div><div class="setting-name">手机上传入口</div><div class="setting-desc">用手机打开下面的链接，选择文件并发送到本机；链接由当前有效接收凭据生成。</div></div>' +
    copy +
    '</div><div class="receive-link-wrap">' +
    link +
    '</div>' +
    image +
    '</article>'
  );
}

function sessionID(item) {
  return item.session_id || 'legacy-' + (item.upload_id || item.id);
}

function receiveGroups() {
  const groups = {};
  const group = (id) => groups[id] || (groups[id] = { id, uploads: [], receives: [] });
  state.receives.forEach((r) => group(sessionID(r)).receives.push(r));
  state.uploads.forEach((u) => {
    if (u.status === 'completed' && state.receives.some((r) => r.upload_id === u.id)) return;
    group(sessionID(u)).uploads.push(u);
  });
  return Object.values(groups).sort((a, b) => sessionTime(b) - sessionTime(a));
}

function sessionTime(group) {
  return Math.max(
    0,
    ...group.uploads.map((u) => new Date(u.updated_at || u.created_at).getTime()),
    ...group.receives.map((r) => new Date(r.completed_at || r.created_at).getTime())
  );
}

function sessionStatus(group) {
  const statuses = [...group.uploads.map((u) => u.status), ...group.receives.map(() => 'completed')];
  return [...new Set(statuses)].length === 1 ? statuses[0] : 'mixed';
}

function sessionRow(group) {
  const open = state.openReceiveSession === group.id;
  const items = [
    ...group.uploads.map((item) => ({ time: new Date(item.updated_at || item.created_at).getTime(), html: uploadRow(item) })),
    ...group.receives.map((item) => ({ time: new Date(item.completed_at || item.created_at).getTime(), html: receiveRow(item) })),
  ].sort((a, b) => b.time - a.time);
  const total =
    group.uploads.reduce((sum, item) => sum + item.size, 0) +
    group.receives.reduce((sum, item) => sum + item.size, 0);
  return (
    '<article class="receive-session"><button type="button" class="session-toggle" data-open-session="' +
    esc(group.id) +
    '" aria-expanded="' +
    open +
    '"><span class="row-main"><span class="file-symbol">⇩</span><span class="row-body"><span class="row-title">' +
    items.length +
    ' 个文件</span><span class="row-meta">' +
    size(total) +
    ' · ' +
    esc(statusLabel(sessionStatus(group), 'receive')) +
    ' · 更新于 ' +
    when(new Date(sessionTime(group)).toISOString()) +
    '</span></span></span><span class="session-chevron">' +
    (open ? '⌃' : '⌄') +
    '</span></button>' +
    (open ? '<div class="receive-session-details">' + items.map((item) => item.html).join('') + '</div>' : '') +
    '</article>'
  );
}

function uploadRow(u) {
  const p = u.size ? Math.min(100, Math.round((u.received_bytes / u.size) * 100)) : 0;
  const approval =
    u.status === 'pending'
      ? '<button type="button" class="button small primary" data-approve-upload="' +
        esc(u.id) +
        '">允许</button><button type="button" class="button small danger" data-reject-upload="' +
        esc(u.id) +
        '">拒绝</button>'
      : '';
  const statusCls =
    u.status === 'failed' || u.status === 'rejected'
      ? 'failed'
      : u.status === 'active' || u.status === 'pending'
        ? 'active'
        : '';
  return (
    '<article class="receive-row"><div class="receive-row-main"><div class="row-main"><div class="file-symbol">⇩</div><div class="row-body"><div class="row-title">' +
    esc(u.name) +
    '</div><div class="row-meta">' +
    size(u.received_bytes) +
    ' / ' +
    size(u.size) +
    ' · 更新于 ' +
    when(u.updated_at) +
    '</div><progress class="upload-progress" max="100" value="' +
    p +
    '"></progress></div></div><div class="row-actions"><span class="status ' +
    statusCls +
    '">' +
    esc(statusLabel(u.status, 'upload')) +
    '</span>' +
    approval +
    '</div></div>' +
    (u.error ? '<div class="row-meta receive-row-error">原因：' + esc(u.error) + '</div>' : '') +
    '</article>'
  );
}

function receiveRow(r) {
  return (
    '<article class="receive-row"><div class="receive-row-main"><div class="row-main"><div class="file-symbol">✓</div><div class="row-body"><div class="row-title">' +
    esc(r.name) +
    '</div><div class="row-meta">' +
    size(r.size) +
    ' · SHA-256 ' +
    esc(r.sha256) +
    ' · 完成于 ' +
    when(r.completed_at) +
    '</div></div></div><div class="row-actions"><button type="button" class="button small danger" data-delete-receive="' +
    esc(r.id) +
    '">删除</button></div></div></article>'
  );
}

function renderReceives() {
  const v = $('#view-receives');
  const groups = receiveGroups();
  v.innerHTML =
    '<div class="section-head"><div><h1>接收记录</h1><p class="lede">查看手机或其他设备上传到本机的会话和文件。</p></div><div class="actions"><button type="button" class="button small" id="refresh-receives">刷新</button><button type="button" class="button danger small" id="clear-receives">一键清除</button></div></div>' +
    receiveEntry() +
    '<div class="list">' +
    (groups.map(sessionRow).join('') || '<div class="empty">还没有接收记录</div>') +
    '</div>';
  state.snapshots.receives = receivesSnapshot();
  $('#refresh-receives').onclick = () => refresh();
  const clearBtn = $('#clear-receives');
  clearBtn.disabled = !!state.clearingReceives;
  clearBtn.onclick = async () => {
    if (state.clearingReceives) return;
    state.clearingReceives = true;
    clearBtn.disabled = true;
    try {
      await api('/api/v1/files/receives', { method: 'DELETE' });
      state.receives = [];
      state.uploads = [];
      state.openReceiveSession = null;
      renderReceives();
      notice('接收记录已清除（本地文件已保留）');
    } catch (e) {
      notice(e.message, true);
    } finally {
      state.clearingReceives = false;
      const currentClearBtn = $('#clear-receives');
      if (currentClearBtn) currentClearBtn.disabled = false;
    }
  };
  document.querySelectorAll('[data-open-session]').forEach(
    (b) =>
      (b.onclick = () => {
        state.openReceiveSession = state.openReceiveSession === b.dataset.openSession ? null : b.dataset.openSession;
        renderReceives();
      })
  );
  document.querySelectorAll('[data-copy-receive]').forEach(
    (b) =>
      (b.onclick = async () => {
        if (!state.receiver || !state.receiver.url) return;
        try {
          await navigator.clipboard.writeText(state.receiver.url);
          notice('接收 URL 已复制');
        } catch {
          notice('无法复制接收 URL，请手动选择链接', true);
        }
      })
  );
  document.querySelectorAll('[data-delete-receive]').forEach(
    (b) =>
      (b.onclick = async () => {
        try {
          await api('/api/v1/files/receives/' + encodeURIComponent(b.dataset.deleteReceive), { method: 'DELETE' });
          await refresh();
          notice('记录已删除');
        } catch (e) {
          notice(e.message, true);
        }
      })
  );
  document.querySelectorAll('[data-approve-upload]').forEach(
    (b) =>
      (b.onclick = async () => {
        try {
          await api('/api/v1/files/uploads/' + encodeURIComponent(b.dataset.approveUpload) + '/approve', {
            method: 'POST',
          });
          await refresh();
          notice('已允许接收，发送端将继续上传');
        } catch (e) {
          notice(e.message, true);
        }
      })
  );
  document.querySelectorAll('[data-reject-upload]').forEach(
    (b) =>
      (b.onclick = async () => {
        try {
          await api('/api/v1/files/uploads/' + encodeURIComponent(b.dataset.rejectUpload) + '/reject', {
            method: 'POST',
          });
          await refresh();
          notice('已拒绝接收');
        } catch (e) {
          notice(e.message, true);
        }
      })
  );
}

function collectSettings() {
  const value = { version: 1, lan_address: $('#lan-address') ? $('#lan-address').value : '' };
  document.querySelectorAll('[data-setting]').forEach((x) => {
    value[x.dataset.setting] = x.checked;
  });
  return value;
}

function setSettingsDisabled(disabled) {
  document.querySelectorAll('#view-settings input, #view-settings select, #view-settings button').forEach((el) => {
    if (el.id === 'lan-address' && state.settings && !state.settings.lan_address_available) {
      el.disabled = true;
      return;
    }
    el.disabled = disabled;
  });
}

async function updateSettingsResult(updated, message) {
  const previousBase = state.settings && state.settings.lan_base_url;
  state.settings = updated;
  if (previousBase !== updated.lan_base_url) {
    state.qr = {};
    state.qrStamps = {};
    try {
      await loadReceiveEntry();
    } catch {}
  }
  renderSettings();
  renderShares();
  renderReceives();
  notice(message);
}

async function applyRuntimeSettings() {
  if (state.settingsBusy) return;
  state.settingsBusy = true;
  setSettingsDisabled(true);
  try {
    const updated = await api('/api/v1/settings/runtime', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(collectSettings()),
    });
    await updateSettingsResult(
      updated,
      updated.has_unsaved_changes ? '已立即生效（点击“保存设置”可在下次启动保留）' : '已与上次保存的设置一致'
    );
  } catch (e) {
    renderSettings();
    notice(e.message, true);
  } finally {
    state.settingsBusy = false;
    setSettingsDisabled(false);
  }
}

async function saveSettings() {
  if (state.settingsBusy) return;
  state.settingsBusy = true;
  setSettingsDisabled(true);
  try {
    const updated = await api('/api/v1/settings', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(collectSettings()),
    });
    await updateSettingsResult(updated, '设置已保存，下次启动将继续生效');
  } catch (e) {
    renderSettings();
    notice(e.message, true);
  } finally {
    state.settingsBusy = false;
    setSettingsDisabled(false);
  }
}

async function discardSettings() {
  if (state.settingsBusy) return;
  state.settingsBusy = true;
  setSettingsDisabled(true);
  try {
    const updated = await api('/api/v1/settings/runtime/discard', { method: 'POST' });
    await updateSettingsResult(updated, '已还原为上次保存的设置');
  } catch (e) {
    notice(e.message, true);
  } finally {
    state.settingsBusy = false;
    setSettingsDisabled(false);
  }
}

async function resetSettings() {
  if (state.settingsBusy) return;
  if (!window.confirm('恢复默认设置将立即关闭开机自启、Explorer 集成并恢复其他默认项（仅保留提示音开启，需点击“保存设置”才会在下次启动生效），是否继续？'))return;
  state.settingsBusy = true;
  setSettingsDisabled(true);
  try {
    const updated = await api('/api/v1/settings/runtime/reset', { method: 'POST' });
    await updateSettingsResult(updated, '已应用默认设置（点击“保存设置”可在下次启动保留）');
  } catch (e) {
    notice(e.message, true);
  } finally {
    state.settingsBusy = false;
    setSettingsDisabled(false);
  }
}

function renderSettings() {
  const v = $('#view-settings');
  const s = state.settings || {};
  const configured = s.configured_lan_address ?? s.lan_address ?? '';
  const effective = s.effective_lan_address || '';
  const unsaved = !!s.has_unsaved_changes;
  const rows = [
    ['auto_start', '开机自启', '在 Windows 当前用户注册表中启用或关闭开机启动。'],
    ['minimize_to_tray', '关闭最小化托盘', '开启后关闭原生窗口会隐藏到托盘；从托盘可再次恢复。'],
    ['explorer_context_menu', 'Explorer 右键菜单', '在当前用户 Explorer 文件菜单中添加或移除“通过 LocalBridge 分享”。'],
    ['auto_accept', '自动接受', '开启后直接接收；关闭时需在“接收记录”中逐项允许或拒绝。'],
    ['notification_sound', '通知声音', '控制 Windows 文件完成通知的声音总开关。'],
    ['send_sound', '发送提示音', '其他设备完整下载文件后播放提示音。'],
    ['receive_sound', '接收提示音', '文件接收完成时播放提示音。'],
  ];
  const candidates = s.lan_address_candidates || [];
  const hasConfigured = candidates.some((c) => c.address === configured);
  const stale = configured && !hasConfigured;
  const staleOption = stale
    ? '<option value="' + esc(configured) + '" selected disabled>' + esc(configured) + ' · 当前不可用</option>'
    : '';
  const options =
    '<option value="" ' +
    (!configured ? 'selected' : '') +
    '>自动选择最佳地址' +
    (effective ? '（当前 ' + esc(effective) + '）' : '') +
    '</option>' +
    staleOption +
    candidates
      .map(
        (c) =>
          '<option value="' +
          esc(c.address) +
          '" ' +
          (c.address === configured ? 'selected' : '') +
          '>' +
          esc(c.address) +
          ' · ' +
          esc(c.interface || '网络接口') +
          ' ' +
          esc(c.family || '') +
          (c.virtual ? ' · 虚拟接口' : '') +
          '</option>'
      )
      .join('');
  const statusBanner = unsaved
    ? '<div class="settings-status" role="status"><span>!</span><span>当前有未保存的更改：已立即生效，点击“保存设置”后下次启动将继续生效；直接退出将恢复为上次保存的设置。</span></div>'
    : '';
  const networkBox =
    '<div class="settings-panel network-settings"><div class="setting-row"><div><label class="setting-name" for="lan-address">分享地址</label><div class="setting-desc">' +
    (effective ? '当前有效地址：' + esc(effective) + '。' : '当前没有可供其他设备访问的地址。') +
    ' 留空表示自动选择最佳地址。' +
    (s.lan_address_notice ? ' ' + esc(s.lan_address_notice) : '') +
    '</div></div><select id="lan-address" class="address-select" ' +
    (s.lan_address_available ? '' : 'disabled') +
    '>' +
    options +
    '</select></div></div>';
  const discardButton = unsaved
    ? '<button type="button" class="button" id="discard-settings">放弃未保存更改</button>'
    : '';
  v.innerHTML =
    '<div class="section-head"><div><h1>设置</h1><p class="lede">开关更改立即生效；点击“保存设置”后将在下次启动时保持生效，配置不含密码或分享 Token。</p></div></div>' +
    statusBanner +
    networkBox +
    '<div class="settings-panel">' +
    rows
      .map(
        (x) =>
          '<div class="setting-row"><div><label class="setting-name" for="setting-' +
          x[0] +
          '">' +
          x[1] +
          '</label><div class="setting-desc">' +
          x[2] +
          '</div></div><label class="switch"><input id="setting-' +
          x[0] +
          '" type="checkbox" data-setting="' +
          x[0] +
          '" ' +
          (s[x[0]] ? 'checked' : '') +
          '><span class="slider"></span></label></div>'
      )
      .join('') +
    '</div><div class="settings-actions"><button type="button" class="button primary" id="save-settings">保存设置</button>' +
    discardButton +
    '<button type="button" class="button" id="reset-settings">恢复默认</button></div>';
  state.snapshots.settings = settingsSnapshot();
  document.querySelectorAll('[data-setting]').forEach((el) => {
    el.onchange = applyRuntimeSettings;
  });
  const lanSelect = $('#lan-address');
  if (lanSelect) {
    lanSelect.onchange = applyRuntimeSettings;
  }
  $('#save-settings').onclick = saveSettings;
  if ($('#discard-settings')) {
    $('#discard-settings').onclick = discardSettings;
  }
  $('#reset-settings').onclick = resetSettings;
}

function switchView(view, syncHash = true) {
  const target = VALID_VIEWS.has(view) ? view : 'shares';
  state.view = target;
  document.querySelectorAll('.nav-item').forEach((b) => b.classList.toggle('active', b.dataset.view === target));
  document.querySelectorAll('.view').forEach((v) => {
    v.hidden = v.id !== 'view-' + target;
  });
  if (syncHash && window.location.hash !== '#' + target && window.history && window.history.replaceState) {
    window.history.replaceState(null, '', '#' + target);
  }
  if (target === 'shares') renderShares();
  if (target === 'receives') {
    renderReceives();
    if (initialized) refresh();
  }
  if (target === 'settings') renderSettings();
  if (initialized) schedulePoll();
}

document.querySelectorAll('.nav-item').forEach((b) => {
  b.onclick = () => switchView(b.dataset.view);
});
window.addEventListener('hashchange', () => switchView(viewFromHash(), false));
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'visible') {
    lastFocusRefreshAt = Date.now();
    refresh();
  }
});
window.addEventListener('focus', triggerFocusRefresh);
switchView(viewFromHash(), false);
initialized = true;
connectEvents();
refresh();
