(() => {
  let token = '';
  let config = null;
  let status = null;
  let allProcesses = [];
  let expandedProcs = new Set();
  let lastConns = [];

  const $ = (id) => document.getElementById(id);

  function showToast(msg) {
    const el = $('toast');
    el.textContent = msg;
    el.classList.remove('hidden');
    clearTimeout(showToast._t);
    showToast._t = setTimeout(() => el.classList.add('hidden'), 3200);
  }

  function formatBytes(n) {
    n = Number(n || 0);
    if (n < 1024) return `${n} B`;
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
    if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(2)} MB`;
    return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`;
  }

  async function apiFetch(path, opts = {}) {
    const headers = Object.assign({ 'Content-Type': 'application/json' }, opts.headers || {});
    if (token) headers['Authorization'] = `Bearer ${token}`;
    const res = await fetch(path, Object.assign({}, opts, { headers }));
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    return data;
  }

  async function bootstrap() {
    // Accept one-time hash fragment #token=... passed by the local system tray, then strip from URL.
    const m = window.location.hash.match(/token=([a-fA-F0-9]{32,})/);
    if (m) {
      token = m[1];
      try { sessionStorage.setItem('pb_api_token', token); } catch {}
      if (window.history?.replaceState) {
        window.history.replaceState(null, '', window.location.pathname + window.location.search);
      }
    } else {
      try { token = sessionStorage.getItem('pb_api_token') || ''; } catch {}
    }

    const healthRes = await fetch('/api/v1/health').then((r) => r.json()).catch(() => ({}));
    if (healthRes.auth_required && !token) {
      const entered = window.prompt('请输入本地 API Token（位于 %APPDATA%\\ProcBridge\\api.token）：') || '';
      token = entered.trim();
      if (token) {
        try { sessionStorage.setItem('pb_api_token', token); } catch {}
      }
    }
    $('api-token-preview').textContent = token ? `${token.slice(0, 8)}...${token.slice(-8)}` : '(回环免认证或未设置)';
    await refreshAll();
    connectSSE();
  }

  async function refreshAll() {
    const [cfgRes, stRes, connRes] = await Promise.all([
      apiFetch('/api/v1/config'),
      apiFetch('/api/v1/status'),
      apiFetch('/api/v1/connections'),
    ]);
    config = cfgRes.config;
    status = stRes.status;
    renderHeader();
    renderRules();
    renderUpstreams();
    renderConnections(connRes.connections || []);
    renderSettings();
  }

  function renderHeader() {
    if (!config || !status) return;
    const brand = config.brand || {};
    document.title = brand.display_name_zh || brand.app_name || 'ProcBridge';
    $('brand-title').textContent = brand.display_name_zh || brand.app_name || 'ProcBridge';
    $('brand-subtitle').textContent = brand.description_zh || '';

    const pe = $('pill-engine');
    pe.textContent = status.running ? `运行中 (${status.mode})` : '已停止';
    pe.className = `pill ${status.running ? 'pill-ok' : 'pill-idle'}`;
    $('btn-toggle-engine').textContent = status.running ? '停止引擎' : '启动引擎';

    const drv = status.driver || {};
    const pd = $('pill-driver');
    pd.textContent = drv.available ? 'WinDivert 就绪' : '缺少 WinDivert 驱动';
    pd.className = `pill ${drv.available ? 'pill-ok' : 'pill-warn'}`;

    const pa = $('pill-admin');
    pa.textContent = drv.elevated ? '管理员权限' : '普通权限';
    pa.className = `pill ${drv.elevated ? 'pill-ok' : 'pill-muted'}`;
    $('btn-elevate').classList.toggle('hidden', Boolean(drv.elevated));

    const diag = $('diag-banner');
    if (status.last_error) {
      diag.textContent = `状态提示：${status.last_error}`;
      diag.classList.remove('hidden');
    } else if (config.engine.mode === 'windivert' && !drv.available) {
      diag.textContent = '未检测到 WinDivert.dll / WinDivert64.sys，请先运行 scripts/fetch-windivert.ps1 下载官方签名驱动，或在设置中切换至 Dry-Run 测试模式。';
      diag.classList.remove('hidden');
    } else {
      diag.classList.add('hidden');
    }
  }

  function renderRules() {
    const tbody = $('rules-tbody');
    const rules = Array.isArray(config?.rules) ? config.rules : [];
    const ups = Array.isArray(config?.upstreams) ? config.upstreams : [];
    const upSelect = $('rule-upstream');
    upSelect.innerHTML = ups.map((u) => `<option value="${u.id}">${u.name} (${u.host}:${u.port})</option>`).join('');

    if (!rules.length) {
      tbody.innerHTML = '<tr><td colspan="7" class="muted">暂无进程规则。点击“从运行进程选择”或“+ 新增规则”添加需要强制代理的程序（无需开启 Clash TUN）。</td></tr>';
      return;
    }
    tbody.innerHTML = rules
      .slice()
      .sort((a, b) => (a.priority || 0) - (b.priority || 0))
      .map((r) => `
        <tr>
          <td><input type="checkbox" ${r.enabled ? 'checked' : ''} data-toggle-rule="${r.id}" /></td>
          <td>${r.priority}</td>
          <td>${escapeHTML(r.name || r.pattern)}</td>
          <td><code>${escapeHTML(r.pattern)}</code> <span class="muted">(${r.match_type})</span></td>
          <td>${r.protocol.toUpperCase()}</td>
          <td>${r.action}${r.action === 'proxy' ? ` → <b>${escapeHTML(r.upstream_id || '默认')}</b>` : ''}</td>
          <td><button class="btn btn-danger" data-del-rule="${r.id}">删除</button></td>
        </tr>
      `).join('');

    tbody.querySelectorAll('[data-toggle-rule]').forEach((el) => {
      el.addEventListener('change', async () => {
        const id = el.getAttribute('data-toggle-rule');
        const target = rules.find((x) => x.id === id);
        if (!target) return;
        target.enabled = el.checked;
        await apiFetch(`/api/v1/rules/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(target) });
        showToast('规则状态已更新');
        await refreshAll();
      });
    });
    tbody.querySelectorAll('[data-del-rule]').forEach((el) => {
      el.addEventListener('click', async () => {
        const id = el.getAttribute('data-del-rule');
        await apiFetch(`/api/v1/rules/${encodeURIComponent(id)}`, { method: 'DELETE' });
        showToast('已删除规则');
        await refreshAll();
      });
    });
  }

  function renderUpstreams() {
    const wrap = $('upstreams-list');
    const ups = Array.isArray(config?.upstreams) ? config.upstreams : [];
    wrap.innerHTML = ups.map((u) => `
      <div class="up-card">
        <div class="section-head">
          <strong>${escapeHTML(u.name)}</strong>
          ${u.is_default ? '<span class="pill pill-ok">默认</span>' : ''}
        </div>
        <div class="muted">${u.type.toUpperCase()} · ${escapeHTML(u.host)}:${u.port} · ID: <code>${escapeHTML(u.id)}</code></div>
        <div class="actions">
          <button class="btn btn-ghost" data-test-up="${u.id}">测速连通性</button>
          <button class="btn btn-danger" data-del-up="${u.id}">删除</button>
        </div>
      </div>
    `).join('');

    wrap.querySelectorAll('[data-test-up]').forEach((el) => {
      el.addEventListener('click', async () => {
        const id = el.getAttribute('data-test-up');
        try {
          const res = await apiFetch(`/api/v1/upstreams/${encodeURIComponent(id)}/test`, { method: 'POST' });
          showToast(res.ok ? `连通成功 (${res.latency_ms} ms)` : `连接失败：${res.error}`);
        } catch (err) {
          showToast(err.message);
        }
      });
    });
    wrap.querySelectorAll('[data-del-up]').forEach((el) => {
      el.addEventListener('click', async () => {
        const id = el.getAttribute('data-del-up');
        try {
          await apiFetch(`/api/v1/upstreams/${encodeURIComponent(id)}`, { method: 'DELETE' });
          showToast('已删除上游');
          await refreshAll();
        } catch (err) {
          showToast(err.message);
        }
      });
    });
  }

  function groupByProcess(list) {
    const map = new Map();
    for (const c of list) {
      const name = String(c.process_name || 'unknown').trim() || 'unknown';
      const key = name.toLowerCase();
      let g = map.get(key);
      if (!g) {
        g = { key, name, items: [], active: 0, up: 0, dn: 0 };
        map.set(key, g);
      }
      g.items.push(c);
      if (c.active) g.active += 1;
      g.up += Number(c.bytes_up || 0);
      g.dn += Number(c.bytes_down || 0);
    }
    return Array.from(map.values()).sort((a, b) => (b.up + b.dn) - (a.up + a.dn) || b.active - a.active || a.key.localeCompare(b.key));
  }

  function renderConnections(conns) {
    const list = Array.isArray(conns) ? conns : [];
    lastConns = list;
    const activeTotal = list.filter((c) => c.active).length;
    $('conn-badge').textContent = activeTotal > 0 ? `${activeTotal}/${list.length}` : String(list.length);
    const connUp = list.reduce((s, c) => s + Number(c.bytes_up || 0), 0);
    const connDn = list.reduce((s, c) => s + Number(c.bytes_down || 0), 0);
    const totalUp = Math.max(Number(status?.bytes_up || 0), connUp);
    const totalDn = Math.max(Number(status?.bytes_down || 0), connDn);
    $('traffic-stats').textContent = `总上行 ${formatBytes(totalUp)} · 总下行 ${formatBytes(totalDn)} · 命中 ${status?.matched_packets ?? 0}`;

    const groups = groupByProcess(list);
    const btnAll = $('btn-toggle-expand-all');
    if (btnAll) {
      const allOpen = groups.length > 0 && groups.every((g) => expandedProcs.has(g.key));
      btnAll.textContent = allOpen ? '全部收起' : '展开全部';
      btnAll.classList.toggle('hidden', groups.length === 0);
    }

    const wrap = $('conns-tree');
    if (!groups.length) {
      wrap.innerHTML = '<div class="muted">暂无代理连接记录。</div>';
      return;
    }
    wrap.innerHTML = groups.map((g) => {
      const open = expandedProcs.has(g.key);
      const countText = g.active > 0 ? `${g.active}/${g.items.length}` : `${g.items.length}`;
      const children = open ? `<div class="tree-children">${g.items.map((c) => `
        <div class="tree-child">
          <span><span class="pill ${c.active ? 'pill-ok' : 'pill-idle'}">${c.active ? '活跃' : '已关'}</span> <code>${escapeHTML(c.target_host)}:${c.target_port}</code></span>
          <span class="muted">${escapeHTML(c.upstream_id)} · ${escapeHTML(c.sniffed_by || 'ip')} · <span class="up-val">↑${formatBytes(c.bytes_up)}</span> / <span class="dn-val">↓${formatBytes(c.bytes_down)}</span></span>
        </div>
      `).join('')}</div>` : '';
      return `
        <div class="tree-group">
          <button type="button" class="tree-head" data-toggle-proc="${escapeHTML(g.key)}">
            <span class="tree-head-left">
              <span class="tree-chevron ${open ? 'open' : ''}">▸</span>
              <strong>${escapeHTML(g.name)}</strong>
              <span class="tree-count">${countText}</span>
            </span>
            <span><span class="up-val">↑ ${formatBytes(g.up)}</span> · <span class="dn-val">↓ ${formatBytes(g.dn)}</span></span>
          </button>
          ${children}
        </div>
      `;
    }).join('');

    wrap.querySelectorAll('[data-toggle-proc]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const key = btn.getAttribute('data-toggle-proc');
        if (expandedProcs.has(key)) expandedProcs.delete(key);
        else expandedProcs.add(key);
        renderConnections(lastConns);
      });
    });
  }

  function renderSettings() {
    if (!config) return;
    $('set-app-name').value = config.brand?.app_name || '';
    $('set-display-zh').value = config.brand?.display_name_zh || '';
    $('set-display-en').value = config.brand?.display_name_en || '';
    $('set-engine-mode').value = config.engine?.mode || 'windivert';
    $('set-autostart-mode').value = config.autostart?.mode || 'elevated_task';
    $('set-fakeip-cidr').value = config.engine?.fake_ip_cidr || '198.19.0.0/16';
    $('set-autostart-enabled').checked = Boolean(config.autostart?.enabled);
    $('set-autostart-engine').checked = Boolean(config.engine?.auto_start_engine);
    $('set-bypass-lan').checked = Boolean(config.engine?.bypass_lan);
    $('set-intercept-dns').checked = Boolean(config.engine?.intercept_dns);
    $('set-block-ipv6').checked = Boolean(config.engine?.block_ipv6_for_proxied);
    $('set-udp-enabled').checked = Boolean(config.engine?.udp_enabled);
    $('set-disable-auth').checked = Boolean(config.api?.disable_auth_on_loopback);
    $('set-traffic-enabled').checked = config.traffic_log?.enabled !== false;
    $('set-traffic-granularity').value = config.traffic_log?.granularity === 'daily' ? 'daily' : 'hourly';
    $('set-traffic-dir').value = config.traffic_log?.log_dir || '';
  }

  function connectSSE() {
    const url = token ? `/api/v1/events?token=${encodeURIComponent(token)}` : '/api/v1/events';
    const es = new EventSource(url);
    es.addEventListener('snapshot', (ev) => {
      try {
        const data = JSON.parse(ev.data);
        if (data.status) { status = data.status; renderHeader(); }
        if (data.connections) renderConnections(data.connections);
      } catch {}
    });
  }

  function escapeHTML(s) {
    return String(s ?? '').replace(/[&<>"']/g, (m) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[m]));
  }

  // Event bindings
  document.querySelectorAll('.tab').forEach((btn) => {
    btn.addEventListener('click', () => {
      document.querySelectorAll('.tab').forEach((b) => b.classList.remove('active'));
      btn.classList.add('active');
      const target = btn.getAttribute('data-tab');
      ['rules', 'upstreams', 'connections', 'settings'].forEach((name) => {
        $(`tab-${name}`).classList.toggle('hidden', name !== target);
      });
    });
  });

  $('btn-toggle-engine').addEventListener('click', async () => {
    try {
      const path = status?.running ? '/api/v1/engine/stop' : '/api/v1/engine/start';
      await apiFetch(path, { method: 'POST' });
      await refreshAll();
      showToast(status?.running ? '引擎已启动' : '引擎已停止并释放驱动');
    } catch (err) {
      showToast(err.message);
    }
  });

  $('btn-elevate').addEventListener('click', async () => {
    try {
      await apiFetch('/api/v1/engine/elevate', { method: 'POST' });
      showToast('正在请求管理员权限重启...');
    } catch (err) {
      showToast(err.message);
    }
  });

  $('btn-add-rule').addEventListener('click', () => $('rule-form-wrap').classList.remove('hidden'));
  $('btn-cancel-rule').addEventListener('click', () => $('rule-form-wrap').classList.add('hidden'));
  $('btn-save-rule').addEventListener('click', async () => {
    try {
      await apiFetch('/api/v1/rules', {
        method: 'POST',
        body: JSON.stringify({
          name: $('rule-name').value.trim() || $('rule-pattern').value.trim(),
          enabled: true,
          priority: Number($('rule-priority').value || 10),
          match_type: $('rule-match-type').value,
          pattern: $('rule-pattern').value.trim(),
          protocol: $('rule-protocol').value,
          action: $('rule-action').value,
          upstream_id: $('rule-upstream').value,
          sniff_domain: $('rule-sniff').checked,
        }),
      });
      $('rule-form-wrap').classList.add('hidden');
      $('rule-name').value = '';
      $('rule-pattern').value = '';
      showToast('规则已保存并热生效');
      await refreshAll();
    } catch (err) {
      showToast(err.message);
    }
  });

  $('btn-pick-process').addEventListener('click', async () => {
    try {
      const res = await apiFetch('/api/v1/processes');
      allProcesses = Array.isArray(res.processes) ? res.processes : [];
      renderProcessModal('');
      $('proc-modal').classList.remove('hidden');
    } catch (err) {
      showToast(err.message);
    }
  });
  $('btn-close-modal').addEventListener('click', () => $('proc-modal').classList.add('hidden'));
  $('proc-search').addEventListener('input', (e) => renderProcessModal(e.target.value));

  function renderProcessModal(query) {
    const q = query.trim().toLowerCase();
    const list = allProcesses.filter((p) => !q || p.name.toLowerCase().includes(q));
    $('proc-list').innerHTML = list.slice(0, 120).map((p) => `
      <div class="proc-item" data-proc-name="${escapeHTML(p.name)}">
        <span><b>${escapeHTML(p.name)}</b> <span class="muted">PID ${p.pid}</span></span>
        <span class="btn btn-ghost">选择</span>
      </div>
    `).join('');
    $('proc-list').querySelectorAll('[data-proc-name]').forEach((el) => {
      el.addEventListener('click', () => {
        const name = el.getAttribute('data-proc-name');
        $('proc-modal').classList.add('hidden');
        $('rule-form-wrap').classList.remove('hidden');
        $('rule-name').value = name.replace(/\.exe$/i, '');
        $('rule-pattern').value = name;
        $('rule-match-type').value = 'process_name';
      });
    });
  }

  $('btn-add-upstream').addEventListener('click', () => $('upstream-form-wrap').classList.remove('hidden'));
  $('btn-cancel-upstream').addEventListener('click', () => $('upstream-form-wrap').classList.add('hidden'));
  $('btn-save-upstream').addEventListener('click', async () => {
    try {
      await apiFetch('/api/v1/upstreams', {
        method: 'POST',
        body: JSON.stringify({
          id: $('up-id').value.trim(),
          name: $('up-name').value.trim(),
          type: $('up-type').value,
          host: $('up-host').value.trim(),
          port: Number($('up-port').value),
          enabled: true,
          is_default: $('up-default').checked,
        }),
      });
      $('upstream-form-wrap').classList.add('hidden');
      showToast('上游已保存');
      await refreshAll();
    } catch (err) {
      showToast(err.message);
    }
  });

  $('btn-save-settings').addEventListener('click', async () => {
    if (!config) return;
    const next = JSON.parse(JSON.stringify(config));
    next.brand.app_name = $('set-app-name').value.trim() || next.brand.app_name;
    next.brand.display_name_zh = $('set-display-zh').value.trim() || next.brand.app_name;
    next.brand.display_name_en = $('set-display-en').value.trim() || next.brand.app_name;
    next.engine.mode = $('set-engine-mode').value;
    next.engine.auto_start_engine = $('set-autostart-engine').checked;
    next.engine.bypass_lan = $('set-bypass-lan').checked;
    next.engine.intercept_dns = $('set-intercept-dns').checked;
    next.engine.block_ipv6_for_proxied = $('set-block-ipv6').checked;
    next.engine.udp_enabled = $('set-udp-enabled').checked;
    next.engine.fake_ip_cidr = $('set-fakeip-cidr').value.trim();
    next.autostart.enabled = $('set-autostart-enabled').checked;
    next.autostart.mode = $('set-autostart-mode').value;
    next.api.disable_auth_on_loopback = $('set-disable-auth').checked;
    next.traffic_log = {
      enabled: $('set-traffic-enabled').checked,
      granularity: $('set-traffic-granularity').value === 'daily' ? 'daily' : 'hourly',
      log_dir: $('set-traffic-dir').value.trim(),
    };
    try {
      const res = await apiFetch('/api/v1/config', { method: 'PUT', body: JSON.stringify(next) });
      showToast(res.autostart_warning ? `配置已保存（自启提示：${res.autostart_warning}）` : '设置已保存并生效');
      await refreshAll();
    } catch (err) {
      showToast(err.message);
    }
  });

  $('btn-copy-token').addEventListener('click', async () => {
    if (!token) return showToast('当前无 Token');
    await navigator.clipboard.writeText(token);
    showToast('已复制 API Token');
  });

  $('btn-rotate-token').addEventListener('click', async () => {
    const res = await apiFetch('/api/v1/token/rotate', { method: 'POST' });
    token = res.token || '';
    $('api-token-preview').textContent = `${token.slice(0, 8)}...${token.slice(-8)}`;
    showToast('API Token 已重置');
  });

  $('btn-toggle-expand-all').addEventListener('click', () => {
    const groups = groupByProcess(lastConns);
    const allOpen = groups.length > 0 && groups.every((g) => expandedProcs.has(g.key));
    expandedProcs = allOpen ? new Set() : new Set(groups.map((g) => g.key));
    renderConnections(lastConns);
  });

  bootstrap().catch((err) => showToast(err.message));
})();
