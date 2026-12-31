import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import {
  createProcBridgeRule,
  createProcBridgeUpstream,
  deleteProcBridgeRule,
  deleteProcBridgeUpstream,
  elevateProcBridge,
  fetchProcBridgeProcesses,
  fetchProcBridgeStatus,
  fetchProcBridgeTraffic,
  startProcBridgeEngine,
  startProcBridgeSidecar,
  stopProcBridgeEngine,
  stopProcBridgeSidecar,
  testProcBridgeUpstream,
  updateProcBridgeRule,
  updateProcBridgeTrafficConfig,
} from '../api/client';
import { Icon } from '../components/Icons';
import { ViewErrorBoundary } from '../components/ViewErrorBoundary';
import { t } from '../i18n/translations';
import type { ToolViewProps } from '../registry';
import type {
  ProcBridgeConnection,
  ProcBridgeProcess,
  ProcBridgeRule,
  ProcBridgeStatus,
  ProcBridgeTrafficSummary,
  ProcBridgeUpstream,
} from '../types';
import { formatBytes } from '../utils/format';
import { requestOpenPluginModal } from '../utils/pluginModal';

type SubTab = 'rules' | 'upstreams' | 'connections' | 'traffic';

interface ProcessConnGroup {
  key: string;
  processName: string;
  connections: ProcBridgeConnection[];
  activeCount: number;
  bytesUp: number;
  bytesDown: number;
}

function groupConnectionsByProcess(connections: ProcBridgeConnection[]): ProcessConnGroup[] {
  const map = new Map<string, ProcessConnGroup>();
  for (const conn of connections) {
    const displayName = (conn.process_name || 'unknown').trim() || 'unknown';
    const key = displayName.toLowerCase();
    let group = map.get(key);
    if (!group) {
      group = {
        key,
        processName: displayName,
        connections: [],
        activeCount: 0,
        bytesUp: 0,
        bytesDown: 0,
      };
      map.set(key, group);
    }
    group.connections.push(conn);
    if (conn.active) group.activeCount += 1;
    group.bytesUp += Number(conn.bytes_up || 0);
    group.bytesDown += Number(conn.bytes_down || 0);
  }
  const groups = Array.from(map.values());
  groups.sort((a, b) => {
    const totalA = a.bytesUp + a.bytesDown;
    const totalB = b.bytesUp + b.bytesDown;
    if (totalA !== totalB) return totalB - totalA;
    if (a.activeCount !== b.activeCount) return b.activeCount - a.activeCount;
    return a.key.localeCompare(b.key);
  });
  return groups;
}

function ProcBridgeContent({
  locale,
  notify,
  onNavigate,
  onBadgeChange,
  onConnectionChange,
}: ToolViewProps) {
  const [status, setStatus] = useState<ProcBridgeStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [activeTab, setActiveTab] = useState<SubTab>('rules');

  const [showRuleForm, setShowRuleForm] = useState(false);
  const [ruleName, setRuleName] = useState('');
  const [rulePattern, setRulePattern] = useState('');
  const [ruleMatchType, setRuleMatchType] = useState<'process_name' | 'process_path'>('process_name');
  const [ruleProtocol, setRuleProtocol] = useState<'both' | 'tcp' | 'udp'>('both');
  const [ruleAction, setRuleAction] = useState<'proxy' | 'direct' | 'block'>('proxy');
  const [ruleUpstream, setRuleUpstream] = useState('clash_rule');
  const [rulePriority, setRulePriority] = useState(10);
  const [ruleSniff, setRuleSniff] = useState(true);

  const [showUpForm, setShowUpForm] = useState(false);
  const [upID, setUpID] = useState('');
  const [upName, setUpName] = useState('');
  const [upType, setUpType] = useState<'socks5' | 'http'>('socks5');
  const [upHost, setUpHost] = useState('127.0.0.1');
  const [upPort, setUpPort] = useState(39132);

  const [showPicker, setShowPicker] = useState(false);
  const [processes, setProcesses] = useState<ProcBridgeProcess[]>([]);
  const [procFilter, setProcFilter] = useState('');

  const [expandedProcs, setExpandedProcs] = useState<Set<string>>(() => new Set());
  const [traffic, setTraffic] = useState<ProcBridgeTrafficSummary | null>(null);
  const [logEnabled, setLogEnabled] = useState(true);
  const [logGranularity, setLogGranularity] = useState<'hourly' | 'daily'>('hourly');
  const [logDir, setLogDir] = useState('');
  const trafficInitRef = useRef(false);

  const lastErrorRef = useRef<string>('');

  const refreshTraffic = useCallback(async () => {
    try {
      const sum = await fetchProcBridgeTraffic();
      setTraffic(sum);
      if (!trafficInitRef.current && sum?.config) {
        trafficInitRef.current = true;
        setLogEnabled(Boolean(sum.config.enabled));
        setLogGranularity(sum.config.granularity === 'daily' ? 'daily' : 'hourly');
        setLogDir(sum.config.log_dir || '');
      }
    } catch {
      // Older sidecar or offline; ignore silently during background poll.
    }
  }, []);

  const refresh = useCallback(async () => {
    try {
      const data = await fetchProcBridgeStatus();
      setStatus(data);
      onConnectionChange('connected');
      const conns = Array.isArray(data.connections) ? data.connections : [];
      onBadgeChange({
        procbridgeEnabled: Boolean(data.enabled),
        procbridgeActiveConns: conns.filter((c) => c.active).length,
      });
      const errText = data.engine?.last_error || '';
      if (errText && errText !== lastErrorRef.current) {
        lastErrorRef.current = errText;
        notify(errText, 'error');
      } else if (!errText) {
        lastErrorRef.current = '';
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      if (msg !== lastErrorRef.current) {
        lastErrorRef.current = msg;
        notify(msg, 'error');
      }
    } finally {
      setLoading(false);
    }
  }, [notify, onBadgeChange, onConnectionChange]);

  useEffect(() => {
    void refresh();
    void refreshTraffic();
    const timer = window.setInterval(() => {
      void refresh();
      void refreshTraffic();
    }, 4000);
    return () => window.clearInterval(timer);
  }, [refresh, refreshTraffic]);

  const runAction = async (fn: () => Promise<unknown>, successMsg?: string) => {
    setBusy(true);
    try {
      await fn();
      if (successMsg) notify(successMsg, 'success');
      await refresh();
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusy(false);
    }
  };

  const openPluginSettings = () => {
    requestOpenPluginModal('procbridge');
    onNavigate('plugins');
  };

  const openProcessPicker = async () => {
    try {
      const res = await fetchProcBridgeProcesses();
      setProcesses(Array.isArray(res.processes) ? res.processes : []);
      setProcFilter('');
      setShowPicker(true);
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    }
  };

  const handleSaveRule = async () => {
    const pattern = rulePattern.trim();
    if (!pattern) return;
    await runAction(
      () =>
        createProcBridgeRule({
          name: ruleName.trim() || pattern.replace(/\.exe$/i, ''),
          enabled: true,
          priority: Number(rulePriority) || 10,
          match_type: ruleMatchType,
          pattern,
          protocol: ruleProtocol,
          action: ruleAction,
          upstream_id: ruleAction === 'proxy' ? ruleUpstream : '',
          sniff_domain: ruleSniff,
        }),
      t(locale, 'procbridgeSaveRule')
    );
    setShowRuleForm(false);
    setRuleName('');
    setRulePattern('');
  };

  const handleToggleRule = async (rule: ProcBridgeRule) => {
    await runAction(() =>
      updateProcBridgeRule(rule.id, { ...rule, enabled: !rule.enabled })
    );
  };

  const handleDeleteRule = async (id: string) => {
    await runAction(() => deleteProcBridgeRule(id));
  };

  const handleSaveUpstream = async () => {
    if (!upID.trim() || !upName.trim()) return;
    await runAction(() =>
      createProcBridgeUpstream({
        id: upID.trim(),
        name: upName.trim(),
        type: upType,
        host: upHost.trim() || '127.0.0.1',
        port: Number(upPort) || 39132,
        enabled: true,
        is_default: false,
      })
    );
    setShowUpForm(false);
    setUpID('');
    setUpName('');
  };

  const handleTestUpstream = async (id: string) => {
    try {
      const res = await testProcBridgeUpstream(id);
      if (res.ok) {
        notify(`${id}: ${res.latency_ms} ms`, 'success');
      } else {
        notify(res.error || 'Failed', 'error');
      }
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    }
  };

  const handleSaveTrafficConfig = async () => {
    await runAction(async () => {
      const updated = await updateProcBridgeTrafficConfig({
        enabled: logEnabled,
        granularity: logGranularity,
        log_dir: logDir.trim(),
      });
      setTraffic(updated);
      setLogEnabled(Boolean(updated.config?.enabled));
      setLogGranularity(updated.config?.granularity === 'daily' ? 'daily' : 'hourly');
      setLogDir(updated.config?.log_dir || '');
    }, t(locale, 'procbridgeTrafficSaved'));
  };

  const toggleProcessExpand = (key: string) => {
    setExpandedProcs((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  const rules: ProcBridgeRule[] = Array.isArray(status?.rules) ? status.rules : [];
  const upstreams: ProcBridgeUpstream[] = Array.isArray(status?.upstreams) ? status.upstreams : [];
  const connections: ProcBridgeConnection[] = Array.isArray(status?.connections)
    ? status.connections
    : [];
  const connGroups = groupConnectionsByProcess(connections);
  const totalActiveConns = connections.filter((c) => c.active).length;
  const totalConnBytesUp = connections.reduce((acc, c) => acc + Number(c.bytes_up || 0), 0);
  const totalConnBytesDown = connections.reduce((acc, c) => acc + Number(c.bytes_down || 0), 0);
  const engine = status?.engine;
  const driver = engine?.driver;
  const titleText =
    status?.display_name ||
    (locale === 'en' ? status?.brand?.display_name_en : status?.brand?.display_name_zh) ||
    t(locale, 'toolProcBridge');

  return (
    <div class="single-column-stage" data-view="procbridge">
      <header class="view-header">
        <div class="view-header-text">
          <h1 class="view-title">{titleText}</h1>
          <p class="view-subtitle">{t(locale, 'procbridgeSubtitle')}</p>
        </div>
        <div class="view-header-actions">
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            disabled={busy}
            onClick={() => void refresh()}
          >
            <Icon name="refresh" className="icon-xs" />
            <span>{t(locale, 'refresh')}</span>
          </button>
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            onClick={openPluginSettings}
          >
            <Icon name="sliders" className="icon-xs" />
            <span>{t(locale, 'procbridgeOpenPlugins')}</span>
          </button>
        </div>
      </header>

      {loading ? (
        <section class="glass-card pb-card">
          <span class="pb-item-meta">{t(locale, 'loadingModule')}</span>
        </section>
      ) : !status?.enabled ? (
        <section class="glass-card pb-card">
          <h2 class="pb-section-title">{t(locale, 'procbridgeDisabledTitle')}</h2>
          <p class="pb-item-meta">{t(locale, 'procbridgeDisabledDesc')}</p>
          <div class="pb-row-actions">
            <button type="button" class="btn btn-primary btn-sm" onClick={openPluginSettings}>
              {t(locale, 'procbridgeOpenPlugins')}
            </button>
          </div>
        </section>
      ) : !status.sidecar_online ? (
        <section class="glass-card pb-card">
          <h2 class="pb-section-title">{t(locale, 'procbridgeOfflineTitle')}</h2>
          <p class="pb-item-meta">{status.error || t(locale, 'procbridgeOfflineDesc')}</p>
          <div class="pb-row-actions">
            <button
              type="button"
              class="btn btn-primary btn-sm"
              disabled={busy}
              onClick={() => void runAction(() => startProcBridgeSidecar(false))}
            >
              {t(locale, 'procbridgeStartSidecar')}
            </button>
            <button
              type="button"
              class="btn btn-secondary btn-sm"
              disabled={busy}
              onClick={() => void runAction(() => startProcBridgeSidecar(true))}
            >
              {t(locale, 'procbridgeStartElevated')}
            </button>
            <button type="button" class="btn btn-secondary btn-sm" onClick={openPluginSettings}>
              {t(locale, 'procbridgeOpenPlugins')}
            </button>
          </div>
        </section>
      ) : (
        <>
          <section class="glass-card pb-status-bar">
            <div class="status-pill-group">
              <span class={`status-pill ${engine?.running ? 'status-ok' : 'status-neutral'}`}>
                {engine?.running
                  ? t(locale, 'procbridgeEngineRunning')
                  : t(locale, 'procbridgeEngineStopped')}
              </span>
              <span class={`status-pill ${driver?.available ? 'status-ok' : 'status-danger'}`}>
                {driver?.available
                  ? t(locale, 'procbridgeDriverReady')
                  : t(locale, 'procbridgeDriverMissing')}
              </span>
              <span class={`status-pill ${driver?.elevated ? 'status-active' : 'status-neutral'}`}>
                {driver?.elevated
                  ? t(locale, 'procbridgeAdminYes')
                  : t(locale, 'procbridgeAdminNo')}
              </span>
              <span class="status-pill status-neutral">
                ↑ {formatBytes(engine?.bytes_up ?? 0)} · ↓ {formatBytes(engine?.bytes_down ?? 0)}
              </span>
            </div>
            <div class="pb-row-actions">
              {engine?.running ? (
                <button
                  type="button"
                  class="btn btn-danger btn-sm"
                  disabled={busy}
                  onClick={() => void runAction(() => stopProcBridgeEngine())}
                >
                  {t(locale, 'procbridgeStopEngine')}
                </button>
              ) : (
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  disabled={busy}
                  onClick={() => void runAction(() => startProcBridgeEngine())}
                >
                  {t(locale, 'procbridgeStartEngine')}
                </button>
              )}
              {!driver?.elevated && (
                <button
                  type="button"
                  class="btn btn-secondary btn-sm"
                  disabled={busy}
                  onClick={() => void runAction(() => elevateProcBridge())}
                >
                  {t(locale, 'procbridgeStartElevated')}
                </button>
              )}
              <button
                type="button"
                class="btn btn-secondary btn-sm"
                disabled={busy}
                onClick={() => void runAction(() => stopProcBridgeSidecar())}
              >
                {t(locale, 'procbridgeStopSidecar')}
              </button>
            </div>
          </section>

          <div class="pb-row-actions">
            {(['rules', 'upstreams', 'connections', 'traffic'] as SubTab[]).map((tab) => (
              <button
                key={tab}
                type="button"
                class={`btn btn-sm ${activeTab === tab ? 'btn-primary' : 'btn-secondary'}`}
                onClick={() => setActiveTab(tab)}
              >
                {tab === 'rules'
                  ? `${t(locale, 'procbridgeTabRules')} (${rules.length})`
                  : tab === 'upstreams'
                  ? `${t(locale, 'procbridgeTabUpstreams')} (${upstreams.length})`
                  : tab === 'connections'
                  ? `${t(locale, 'procbridgeTabConnections')} (${
                      totalActiveConns > 0
                        ? `${totalActiveConns}/${connections.length}`
                        : connections.length
                    })`
                  : t(locale, 'procbridgeTabTraffic')}
              </button>
            ))}
          </div>

          {activeTab === 'rules' && (
            <section class="glass-card pb-card">
              <div class="pb-section-head">
                <h2 class="pb-section-title">{t(locale, 'procbridgeTabRules')}</h2>
                <div class="pb-row-actions">
                  <button
                    type="button"
                    class="btn btn-secondary btn-sm"
                    onClick={() => void openProcessPicker()}
                  >
                    <Icon name="search" className="icon-xs" />
                    <span>{t(locale, 'procbridgePickProcess')}</span>
                  </button>
                  <button
                    type="button"
                    class="btn btn-primary btn-sm"
                    onClick={() => setShowRuleForm((v) => !v)}
                  >
                    + {t(locale, 'procbridgeAddRule')}
                  </button>
                </div>
              </div>

              {showRuleForm && (
                <div class="pb-form-grid">
                  <label class="field-group">
                    <span>{t(locale, 'procbridgeRuleName')}</span>
                    <input
                      class="glass-input"
                      value={ruleName}
                      onInput={(e) => setRuleName((e.target as HTMLInputElement).value)}
                      placeholder="Cursor IDE"
                    />
                  </label>
                  <label class="field-group">
                    <span>{t(locale, 'procbridgeRulePattern')}</span>
                    <input
                      class="glass-input"
                      value={rulePattern}
                      onInput={(e) => setRulePattern((e.target as HTMLInputElement).value)}
                      placeholder="cursor.exe"
                    />
                  </label>
                  <label class="field-group">
                    <span>{t(locale, 'procbridgeRuleAction')}</span>
                    <select
                      class="glass-input"
                      value={ruleAction}
                      onChange={(e) =>
                        setRuleAction((e.target as HTMLSelectElement).value as 'proxy' | 'direct' | 'block')
                      }
                    >
                      <option value="proxy">Proxy</option>
                      <option value="direct">Direct</option>
                      <option value="block">Block</option>
                    </select>
                  </label>
                  <label class="field-group">
                    <span>{t(locale, 'procbridgeRuleUpstream')}</span>
                    <select
                      class="glass-input"
                      value={ruleUpstream}
                      disabled={ruleAction !== 'proxy'}
                      onChange={(e) => setRuleUpstream((e.target as HTMLSelectElement).value)}
                    >
                      {upstreams.map((u) => (
                        <option key={u.id} value={u.id}>
                          {u.name} ({u.host}:{u.port})
                        </option>
                      ))}
                    </select>
                  </label>
                  <label class="field-group">
                    <span>{t(locale, 'procbridgeRuleProtocol')}</span>
                    <select
                      class="glass-input"
                      value={ruleProtocol}
                      onChange={(e) =>
                        setRuleProtocol((e.target as HTMLSelectElement).value as 'both' | 'tcp' | 'udp')
                      }
                    >
                      <option value="both">TCP + UDP</option>
                      <option value="tcp">TCP</option>
                      <option value="udp">UDP</option>
                    </select>
                  </label>
                  <label class="field-group">
                    <span>{t(locale, 'procbridgeRulePriority')}</span>
                    <input
                      type="number"
                      class="glass-input"
                      value={rulePriority}
                      onInput={(e) => setRulePriority(Number((e.target as HTMLInputElement).value))}
                    />
                  </label>
                  <label class="pb-checkbox-row pb-form-span">
                    <input
                      type="checkbox"
                      checked={ruleSniff}
                      onChange={(e) => setRuleSniff((e.target as HTMLInputElement).checked)}
                    />
                    <span>{t(locale, 'procbridgeRuleSniff')}</span>
                  </label>
                  <div class="pb-row-actions pb-form-span">
                    <button
                      type="button"
                      class="btn btn-primary btn-sm"
                      disabled={busy}
                      onClick={() => void handleSaveRule()}
                    >
                      {t(locale, 'procbridgeSaveRule')}
                    </button>
                    <button
                      type="button"
                      class="btn btn-secondary btn-sm"
                      onClick={() => setShowRuleForm(false)}
                    >
                      {t(locale, 'cancel')}
                    </button>
                  </div>
                </div>
              )}

              {rules.length === 0 ? (
                <p class="pb-item-meta">{t(locale, 'procbridgeRulesEmpty')}</p>
              ) : (
                <div class="pb-list">
                  {rules
                    .slice()
                    .sort((a, b) => a.priority - b.priority)
                    .map((r) => (
                      <div key={r.id} class="pb-item-row">
                        <div class="pb-item-main">
                          <input
                            type="checkbox"
                            checked={r.enabled}
                            onChange={() => void handleToggleRule(r)}
                          />
                          <div>
                            <div class="pb-item-title">
                              {r.name || r.pattern}{' '}
                              <code class="pb-code">{r.pattern}</code>
                            </div>
                            <div class="pb-item-meta">
                              #{r.priority} · {r.protocol.toUpperCase()} · {r.action}
                              {r.action === 'proxy' ? ` → ${r.upstream_id || 'default'}` : ''}
                            </div>
                          </div>
                        </div>
                        <button
                          type="button"
                          class="btn btn-danger btn-sm"
                          disabled={busy}
                          onClick={() => void handleDeleteRule(r.id)}
                        >
                          {t(locale, 'deleteAction')}
                        </button>
                      </div>
                    ))}
                </div>
              )}
            </section>
          )}

          {activeTab === 'upstreams' && (
            <section class="glass-card pb-card">
              <div class="pb-section-head">
                <h2 class="pb-section-title">{t(locale, 'procbridgeTabUpstreams')}</h2>
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  onClick={() => setShowUpForm((v) => !v)}
                >
                  + {t(locale, 'procbridgeAddUpstream')}
                </button>
              </div>
              {showUpForm && (
                <div class="pb-form-grid">
                  <input class="glass-input" placeholder="ID (e.g. clash_alt)" value={upID} onInput={(e) => setUpID((e.target as HTMLInputElement).value)} />
                  <input class="glass-input" placeholder="Name" value={upName} onInput={(e) => setUpName((e.target as HTMLInputElement).value)} />
                  <select class="glass-input" value={upType} onChange={(e) => setUpType((e.target as HTMLSelectElement).value as 'socks5' | 'http')}>
                    <option value="socks5">SOCKS5</option>
                    <option value="http">HTTP</option>
                  </select>
                  <input class="glass-input" value={upHost} onInput={(e) => setUpHost((e.target as HTMLInputElement).value)} />
                  <input class="glass-input" type="number" value={upPort} onInput={(e) => setUpPort(Number((e.target as HTMLInputElement).value))} />
                  <button type="button" class="btn btn-primary btn-sm" onClick={() => void handleSaveUpstream()}>
                    {t(locale, 'confirm')}
                  </button>
                </div>
              )}
              <div class="pb-up-grid">
                {upstreams.map((u) => (
                  <div key={u.id} class="pb-up-card">
                    <div class="pb-section-head">
                      <strong>{u.name}</strong>
                      {u.is_default && <span class="status-pill status-ok">Default</span>}
                    </div>
                    <div class="pb-item-meta">
                      {u.type.toUpperCase()} · {u.host}:{u.port} · <code class="pb-code">{u.id}</code>
                    </div>
                    <div class="pb-row-actions">
                      <button
                        type="button"
                        class="btn btn-secondary btn-sm"
                        onClick={() => void handleTestUpstream(u.id)}
                      >
                        {t(locale, 'procbridgeTestUpstream')}
                      </button>
                      <button
                        type="button"
                        class="btn btn-danger btn-sm"
                        onClick={() => void runAction(() => deleteProcBridgeUpstream(u.id))}
                      >
                        {t(locale, 'deleteAction')}
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            </section>
          )}

          {activeTab === 'connections' && (
            <section class="glass-card pb-card">
              <div class="pb-conn-summary">
                <div class="pb-conn-summary-metrics">
                  <strong>{t(locale, 'procbridgeConnSummaryTotal')}</strong>
                  <span class="pb-traffic-up">
                    ↑ {formatBytes(Math.max(engine?.bytes_up ?? 0, totalConnBytesUp))}
                  </span>
                  <span class="pb-traffic-down">
                    ↓ {formatBytes(Math.max(engine?.bytes_down ?? 0, totalConnBytesDown))}
                  </span>
                  <span class="pb-item-meta">
                    {t(locale, 'procbridgeConnProcessesCount', { count: connGroups.length })} ·{' '}
                    {t(locale, 'procbridgeConnActiveCount', {
                      active: totalActiveConns,
                      total: connections.length,
                    })}
                  </span>
                </div>
                {connGroups.length > 0 && (
                  <div class="pb-row-actions">
                    <button
                      type="button"
                      class="btn btn-secondary btn-xs"
                      onClick={() => {
                        const allExpanded = connGroups.every((g) => expandedProcs.has(g.key));
                        setExpandedProcs(
                          allExpanded ? new Set() : new Set(connGroups.map((g) => g.key))
                        );
                      }}
                    >
                      {connGroups.every((g) => expandedProcs.has(g.key))
                        ? t(locale, 'procbridgeCollapseAll')
                        : t(locale, 'procbridgeExpandAll')}
                    </button>
                  </div>
                )}
              </div>

              {connGroups.length === 0 ? (
                <p class="pb-item-meta">{t(locale, 'procbridgeConnsEmpty')}</p>
              ) : (
                <div class="pb-list">
                  {connGroups.map((group) => {
                    const isOpen = expandedProcs.has(group.key);
                    return (
                      <div key={group.key} class="pb-tree-group">
                        <button
                          type="button"
                          class="pb-tree-header"
                          aria-expanded={isOpen}
                          onClick={() => toggleProcessExpand(group.key)}
                        >
                          <div class="pb-item-main">
                            <span class={`pb-tree-chevron ${isOpen ? 'open' : ''}`}>▸</span>
                            <span class={`pb-conn-dot ${group.activeCount > 0 ? 'active' : ''}`} />
                            <strong>{group.processName}</strong>
                            <span class="count-chip">
                              {group.activeCount > 0
                                ? `${group.activeCount}/${group.connections.length}`
                                : `${group.connections.length}`}
                            </span>
                          </div>
                          <div class="pb-item-meta">
                            <span class="pb-traffic-up">↑ {formatBytes(group.bytesUp)}</span>
                            {' · '}
                            <span class="pb-traffic-down">↓ {formatBytes(group.bytesDown)}</span>
                          </div>
                        </button>
                        {isOpen && (
                          <div class="pb-tree-children">
                            {group.connections.map((c) => (
                              <div key={c.id} class="pb-tree-child">
                                <div class="pb-tree-child-main">
                                  <span class={`pb-conn-dot ${c.active ? 'active' : ''}`} />
                                  <code class="pb-code">
                                    {c.target_host}:{c.target_port}
                                  </code>
                                </div>
                                <div class="pb-item-meta">
                                  {c.upstream_id} · {c.sniffed_by || 'ip'} ·{' '}
                                  <span class="pb-traffic-up">↑{formatBytes(c.bytes_up)}</span> /{' '}
                                  <span class="pb-traffic-down">↓{formatBytes(c.bytes_down)}</span>
                                </div>
                              </div>
                            ))}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              )}
            </section>
          )}

          {activeTab === 'traffic' && (
            <section class="glass-card pb-card">
              <div class="pb-section-head">
                <h2 class="pb-section-title">{t(locale, 'procbridgeTrafficLogTitle')}</h2>
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  disabled={busy}
                  onClick={() => void handleSaveTrafficConfig()}
                >
                  {t(locale, 'procbridgeTrafficSave')}
                </button>
              </div>

              <div class="pb-form-grid">
                <label class="pb-checkbox-row pb-form-span">
                  <input
                    type="checkbox"
                    checked={logEnabled}
                    onChange={(e) => setLogEnabled((e.target as HTMLInputElement).checked)}
                  />
                  <span>{t(locale, 'procbridgeTrafficLogEnabled')}</span>
                </label>
                <label class="field-group">
                  <span>{t(locale, 'procbridgeTrafficLogGranularity')}</span>
                  <select
                    class="glass-input"
                    value={logGranularity}
                    onChange={(e) =>
                      setLogGranularity(
                        (e.target as HTMLSelectElement).value === 'daily' ? 'daily' : 'hourly'
                      )
                    }
                  >
                    <option value="hourly">{t(locale, 'procbridgeTrafficHourly')}</option>
                    <option value="daily">{t(locale, 'procbridgeTrafficDaily')}</option>
                  </select>
                </label>
                <label class="field-group">
                  <span>{t(locale, 'procbridgeTrafficLogDir')}</span>
                  <input
                    class="glass-input"
                    value={logDir}
                    placeholder={t(locale, 'procbridgeTrafficLogDirPlaceholder')}
                    onInput={(e) => setLogDir((e.target as HTMLInputElement).value)}
                  />
                </label>
                {traffic?.current_log_file && (
                  <div class="pb-item-meta pb-form-span">
                    {t(locale, 'procbridgeTrafficEffectivePath', { path: traffic.current_log_file })}
                  </div>
                )}
              </div>

              {traffic?.current && (
                <div class="pb-tree-group">
                  <div class="pb-tree-header">
                    <strong>
                      {t(locale, 'procbridgeTrafficCurrentPeriod', {
                        period: traffic.current.period,
                      })}
                    </strong>
                    <div class="pb-item-meta">
                      <span class="pb-traffic-up">↑ {formatBytes(traffic.current.total_up)}</span>
                      {' · '}
                      <span class="pb-traffic-down">
                        ↓ {formatBytes(traffic.current.total_down)}
                      </span>
                    </div>
                  </div>
                  {traffic.current.processes?.length > 0 && (
                    <div class="pb-tree-children">
                      {traffic.current.processes.map((p) => (
                        <div key={p.name} class="pb-tree-child">
                          <span>
                            <strong>{p.name}</strong>{' '}
                            <span class="pb-item-meta">({p.connections})</span>
                          </span>
                          <div class="pb-item-meta">
                            <span class="pb-traffic-up">↑{formatBytes(p.bytes_up)}</span> /{' '}
                            <span class="pb-traffic-down">↓{formatBytes(p.bytes_down)}</span>
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              )}

              <div class="pb-section-head">
                <h3 class="pb-section-title">{t(locale, 'procbridgeTrafficHistoryTitle')}</h3>
              </div>
              {!traffic?.history || traffic.history.length === 0 ? (
                <p class="pb-item-meta">{t(locale, 'procbridgeTrafficHistoryEmpty')}</p>
              ) : (
                <div class="pb-list">
                  {traffic.history.map((entry) => (
                    <div key={`${entry.granularity}-${entry.period}`} class="pb-item-row">
                      <div style="flex:1;min-width:220px">
                        <div class="pb-item-title">
                          {entry.period}{' '}
                          <span class="count-chip">
                            {entry.granularity === 'daily'
                              ? t(locale, 'procbridgeTrafficDaily')
                              : t(locale, 'procbridgeTrafficHourly')}
                          </span>
                        </div>
                        {entry.processes?.length > 0 && (
                          <div class="pb-traffic-log-procs">
                            {entry.processes.slice(0, 8).map((p) => (
                              <span key={p.name} class="status-pill status-neutral">
                                {p.name}: ↑{formatBytes(p.bytes_up)} / ↓{formatBytes(p.bytes_down)}
                              </span>
                            ))}
                          </div>
                        )}
                      </div>
                      <div class="pb-item-meta">
                        <span class="pb-traffic-up">↑ {formatBytes(entry.total_up)}</span>
                        {' · '}
                        <span class="pb-traffic-down">↓ {formatBytes(entry.total_down)}</span>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </section>
          )}
        </>
      )}

      {showPicker && (
        <div class="pb-modal-backdrop" onClick={() => setShowPicker(false)}>
          <div class="glass-card pb-modal-box" onClick={(e) => e.stopPropagation()}>
            <div class="pb-section-head">
              <h3 class="pb-section-title">{t(locale, 'procbridgePickTitle')}</h3>
              <button type="button" class="btn btn-secondary btn-sm" onClick={() => setShowPicker(false)}>
                {t(locale, 'close')}
              </button>
            </div>
            <input
              class="glass-input"
              placeholder={t(locale, 'procbridgePickSearch')}
              value={procFilter}
              onInput={(e) => setProcFilter((e.target as HTMLInputElement).value)}
            />
            <div class="pb-proc-list">
              {processes
                .filter((p) => !procFilter.trim() || p.name.toLowerCase().includes(procFilter.trim().toLowerCase()))
                .slice(0, 100)
                .map((p) => (
                  <button
                    key={`${p.name}-${p.pid}`}
                    type="button"
                    class="btn btn-secondary btn-sm pb-proc-btn"
                    onClick={() => {
                      setShowPicker(false);
                      setShowRuleForm(true);
                      setRuleMatchType('process_name');
                      setRulePattern(p.name);
                      setRuleName(p.name.replace(/\.exe$/i, ''));
                    }}
                  >
                    <span>{p.name}</span>
                    <span class="pb-item-meta">PID {p.pid}</span>
                  </button>
                ))}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

export default function ProcBridgeView(props: ToolViewProps) {
  return (
    <ViewErrorBoundary locale={props.locale} resetKey={props.routeHash}>
      <ProcBridgeContent {...props} />
    </ViewErrorBoundary>
  );
}
