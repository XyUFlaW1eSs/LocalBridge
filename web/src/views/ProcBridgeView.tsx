import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import {
  createProcBridgeRule,
  createProcBridgeUpstream,
  deleteProcBridgeRule,
  deleteProcBridgeUpstream,
  elevateProcBridge,
  fetchProcBridgeProcesses,
  fetchProcBridgeStatus,
  startProcBridgeEngine,
  startProcBridgeSidecar,
  stopProcBridgeEngine,
  stopProcBridgeSidecar,
  testProcBridgeUpstream,
  updateProcBridgeRule,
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
  ProcBridgeUpstream,
} from '../types';
import { formatBytes } from '../utils/format';
import { requestOpenPluginModal } from '../utils/pluginModal';

type SubTab = 'rules' | 'upstreams' | 'connections';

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

  const lastErrorRef = useRef<string>('');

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
    const timer = window.setInterval(() => {
      void refresh();
    }, 4000);
    return () => window.clearInterval(timer);
  }, [refresh]);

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

  const rules: ProcBridgeRule[] = Array.isArray(status?.rules) ? status.rules : [];
  const upstreams: ProcBridgeUpstream[] = Array.isArray(status?.upstreams) ? status.upstreams : [];
  const connections: ProcBridgeConnection[] = Array.isArray(status?.connections)
    ? status.connections
    : [];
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
            {(['rules', 'upstreams', 'connections'] as SubTab[]).map((tab) => (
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
                  : `${t(locale, 'procbridgeTabConnections')} (${connections.filter((c) => c.active).length})`}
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
              {connections.length === 0 ? (
                <p class="pb-item-meta">{t(locale, 'procbridgeConnsEmpty')}</p>
              ) : (
                <div class="pb-list">
                  {connections.slice(0, 60).map((c) => (
                    <div key={c.id} class="pb-item-row">
                      <div>
                        <strong>{c.process_name}</strong>{' '}
                        <code class="pb-code">{c.target_host}:{c.target_port}</code>
                      </div>
                      <div class="pb-item-meta">
                        {c.upstream_id} · {c.sniffed_by || 'ip'} · ↑{formatBytes(c.bytes_up)} / ↓{formatBytes(c.bytes_down)}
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
