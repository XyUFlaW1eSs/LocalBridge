import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import {
  ApiError,
  cancelAppleIDSignIn,
  fetchAirDropStatus,
  importAppleContacts,
  importMacAppleIdentity,
  refreshAppleIdentity,
  signOutAppleIdentity,
  startAppleIDSignIn,
  submitAppleIDCode,
} from '../api/client';
import { t } from '../i18n/translations';
import type {
  AirDropStatus,
  AppleClientProfile,
  AppleSignInRegion,
  ConfirmDialogOptions,
  Locale,
} from '../types';
import { Icon } from './Icons';

interface AirDropIdentitySettingsSectionProps {
  locale: Locale;
  notify: (message: string, tone?: 'info' | 'success' | 'error') => void;
  openConfirm: (options: ConfirmDialogOptions) => void;
  onIdentityChanged?: () => void;
}

function formatExpiryDate(iso?: string): string {
  if (!iso) return '?';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso.slice(0, 10);
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

export function AirDropIdentitySettingsSection({
  locale,
  notify,
  openConfirm,
  onIdentityChanged,
}: AirDropIdentitySettingsSectionProps) {
  const [status, setStatus] = useState<AirDropStatus | null>(null);
  const [tab, setTab] = useState<'appleid' | 'mac'>('appleid');
  const [busy, setBusy] = useState(false);

  // Apple ID sign-in state (password never persisted)
  const [region, setRegion] = useState<AppleSignInRegion>('cn');
  const [callingCode, setCallingCode] = useState('1');
  const [clientProfile, setClientProfile] = useState<AppleClientProfile>('auto');
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [code, setCode] = useState('');

  // Mac import state
  const [certFile, setCertFile] = useState<File | null>(null);
  const [keyFile, setKeyFile] = useState<File | null>(null);
  const [recordFile, setRecordFile] = useState<File | null>(null);
  const [contactsFile, setContactsFile] = useState<File | null>(null);
  const [macFolder, setMacFolder] = useState('');
  const [macPassphrase, setMacPassphrase] = useState('');
  const [showPassphrase, setShowPassphrase] = useState(false);
  const [macError, setMacError] = useState('');

  const vcfInputRef = useRef<HTMLInputElement | null>(null);
  const certInputRef = useRef<HTMLInputElement | null>(null);
  const keyInputRef = useRef<HTMLInputElement | null>(null);
  const recordInputRef = useRef<HTMLInputElement | null>(null);
  const macVcfInputRef = useRef<HTMLInputElement | null>(null);
  const passphraseInputRef = useRef<HTMLInputElement | null>(null);
  const prevSignInStateRef = useRef<string>('idle');
  const prevSignInErrorRef = useRef<string>('');
  const hasInitialStatusRef = useRef(false);
  const regionTouchedRef = useRef(false);
  const mountedRef = useRef(true);
  const notifyRef = useRef(notify);
  notifyRef.current = notify;
  const onIdentityChangedRef = useRef(onIdentityChanged);
  onIdentityChangedRef.current = onIdentityChanged;
  const localeRef = useRef(locale);
  localeRef.current = locale;

  const applyStatus = useCallback((next: AirDropStatus) => {
    if (!mountedRef.current) return;
    const prevState = prevSignInStateRef.current;
    const prevError = prevSignInErrorRef.current;
    const currState = next.apple_identity?.signin_state || 'idle';
    const currError = next.apple_identity?.signin_error || '';
    const wasInitialized = hasInitialStatusRef.current;
    hasInitialStatusRef.current = true;
    prevSignInStateRef.current = currState;
    prevSignInErrorRef.current = currError;
    if (!regionTouchedRef.current && next.apple_identity?.region) {
      const serverRegion = next.apple_identity.region === 'global' ? 'global' : 'cn';
      setRegion(serverRegion);
      if (serverRegion === 'global' && next.apple_identity.country_code && next.apple_identity.country_code !== '86') {
        setCallingCode(next.apple_identity.country_code);
      }
    }
    setStatus(next);

    if (wasInitialized && prevState !== currState && (currState === 'done' || currState === 'later')) {
      setCode('');
      notifyRef.current(
        t(localeRef.current, currState === 'done' ? 'pluginAppleSignInDone' : 'pluginAppleSignInPending'),
        currState === 'done' ? 'success' : 'info'
      );
      onIdentityChangedRef.current?.();
    } else if (
      wasInitialized &&
      currState === 'error' &&
      currError &&
      (prevState !== 'error' || prevError !== currError)
    ) {
      notifyRef.current(currError, 'error');
    }
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    void fetchAirDropStatus()
      .then((next) => applyStatus(next))
      .catch(() => {
        // Ignore transient status fetch failure when modal opens
      });

    let source: EventSource | null = null;
    if (typeof EventSource !== 'undefined') {
      source = new EventSource('/api/v1/airdrop/events');
      source.addEventListener('status', (evt) => {
        try {
          const parsed = JSON.parse((evt as MessageEvent<string>).data) as AirDropStatus;
          applyStatus(parsed);
        } catch {
          // Ignore malformed event
        }
      });
    }

    return () => {
      mountedRef.current = false;
      source?.close();
    };
  }, [applyStatus]);

  const identity = status?.apple_identity;
  const signInState = identity?.signin_state || 'idle';
  const isWorking = signInState === 'working';
  const needsCode = signInState === 'need_code';

  const handleStartSignIn = async () => {
    const cleanEmail = email.trim();
    if (!cleanEmail || !password) return;
    const pwd = password;
    setPassword('');
    setBusy(true);
    try {
      const cleanCC =
        region === 'cn'
          ? '86'
          : callingCode.replace(/[^\d]/g, '').slice(0, 4) || '1';
      const next = await startAppleIDSignIn(cleanEmail, pwd, {
        region,
        country_code: cleanCC,
        client_profile: clientProfile,
      });
      applyStatus(next);
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusy(false);
    }
  };

  const handleSubmitCode = async () => {
    const cleanCode = code.trim();
    if (cleanCode.length < 6) return;
    setBusy(true);
    try {
      const next = await submitAppleIDCode(cleanCode);
      setCode('');
      applyStatus(next);
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusy(false);
    }
  };

  const handleCancelSignIn = async () => {
    setBusy(true);
    try {
      const next = await cancelAppleIDSignIn();
      setCode('');
      applyStatus(next);
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusy(false);
    }
  };

  const handleRefresh = async () => {
    setBusy(true);
    try {
      const next = await refreshAppleIdentity();
      applyStatus(next);
      notify(t(locale, 'pluginAppleRefreshed'), 'success');
      onIdentityChanged?.();
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusy(false);
    }
  };

  const handleImportVcfFile = async (file: File) => {
    setBusy(true);
    try {
      const next = await importAppleContacts(file);
      applyStatus(next);
      notify(
        t(locale, 'pluginAppleVcfImported', {
          count: next.apple_identity?.contact_count ?? 0,
        }),
        'success'
      );
      onIdentityChanged?.();
    } catch (err) {
      notify(err instanceof Error ? err.message : String(err), 'error');
    } finally {
      setBusy(false);
    }
  };

  const handleSignOutClick = () => {
    openConfirm({
      title: t(locale, 'pluginAppleSignOutConfirmTitle'),
      description: t(locale, 'pluginAppleSignOutConfirmDesc'),
      confirmLabel: t(locale, 'pluginAppleSignOutConfirmBtn'),
      tone: 'danger',
      onConfirm: async () => {
        const next = await signOutAppleIdentity();
        applyStatus(next);
        notify(t(locale, 'pluginAppleSignedOut'), 'info');
        onIdentityChanged?.();
      },
    });
  };

  const handleMacImport = async () => {
    setMacError('');
    const usingFiles = Boolean(certFile && keyFile && recordFile);
    const usingFolder = macFolder.trim().length > 0;
    if (!usingFiles && !usingFolder) {
      setMacError(t(locale, 'pluginAppleMacGuide'));
      return;
    }
    setBusy(true);
    try {
      let next = await importMacAppleIdentity(
        usingFiles && certFile && keyFile && recordFile
          ? {
              passphrase: macPassphrase,
              files: {
                certificate: certFile,
                key: keyFile,
                record: recordFile,
                contacts: contactsFile,
              },
            }
          : {
              folder: macFolder.trim(),
              passphrase: macPassphrase,
            }
      );
      if (!usingFiles && usingFolder && contactsFile) {
        next = await importAppleContacts(contactsFile);
      }
      setMacPassphrase('');
      setShowPassphrase(false);
      setMacError('');
      applyStatus(next);
      notify(
        t(locale, 'pluginAppleMacImported', {
          date: formatExpiryDate(next.apple_identity?.certificate_until),
        }),
        'success'
      );
      onIdentityChanged?.();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setMacError(msg);
      if (
        err instanceof ApiError &&
        (err.code === 'needs_passphrase' || err.code === 'wrong_passphrase')
      ) {
        setShowPassphrase(true);
        setMacPassphrase('');
        window.setTimeout(() => passphraseInputRef.current?.focus(), 0);
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <section class="plugin-apple-section" aria-label={t(locale, 'pluginAppleIdentityTitle')}>
      <div class="plugin-apple-head">
        <div>
          <h3 class="plugin-apple-title">{t(locale, 'pluginAppleIdentityTitle')}</h3>
          <p class="plugin-apple-subtitle">{t(locale, 'pluginAppleIdentitySubtitle')}</p>
        </div>
      </div>

      {/* Current Identity Status Card */}
      <div class={`plugin-apple-status-card ${identity?.present ? 'is-ready' : ''}`}>
        {identity?.present ? (
          <>
            <div class="plugin-apple-status-main">
              <span class="status-pill status-pill-ok">
                <Icon name="userCheck" className="icon-xs" />
                <span>
                  {identity.source === 'appleid'
                    ? t(locale, 'pluginAppleStatusPresentAppleId', {
                        account: identity.account || 'Apple ID',
                      })
                    : t(locale, 'pluginAppleStatusPresentMac')}
                </span>
              </span>
              <span class="plugin-apple-status-meta">
                {t(locale, 'pluginAppleStatusUntil', {
                  date: formatExpiryDate(identity.certificate_until),
                })}{' '}
                ·{' '}
                {t(locale, 'pluginAppleStatusContacts', {
                  count: identity.contact_count ?? 0,
                })}
              </span>
            </div>
            <div class="plugin-apple-status-actions">
              {identity.source === 'appleid' && identity.can_sign_in && (
                <button
                  type="button"
                  class="btn btn-secondary btn-xs"
                  disabled={busy || isWorking}
                  onClick={() => void handleRefresh()}
                >
                  <Icon name="refresh" className="icon-xs" />
                  <span>{t(locale, 'pluginAppleRefreshBtn')}</span>
                </button>
              )}
              <input
                ref={vcfInputRef}
                type="file"
                accept=".vcf,text/vcard"
                class="sr-only"
                onChange={(e) => {
                  const input = e.target as HTMLInputElement;
                  const f = input.files?.[0];
                  input.value = '';
                  if (f) void handleImportVcfFile(f);
                }}
              />
              <button
                type="button"
                class="btn btn-secondary btn-xs"
                disabled={busy || isWorking}
                onClick={() => vcfInputRef.current?.click()}
              >
                <Icon name="upload" className="icon-xs" />
                <span>{t(locale, 'pluginAppleImportVcfBtn')}</span>
              </button>
              <button
                type="button"
                class="btn btn-danger-ghost btn-xs"
                disabled={busy}
                onClick={handleSignOutClick}
              >
                <span>{t(locale, 'pluginAppleSignOutBtn')}</span>
              </button>
            </div>
          </>
        ) : (
          <div class="plugin-apple-status-empty">
            <span class="plugin-apple-status-meta">{t(locale, 'pluginAppleStatusMissing')}</span>
            {identity?.has_local_state && (
              <button
                type="button"
                class="btn btn-danger-ghost btn-xs"
                disabled={busy}
                onClick={handleSignOutClick}
              >
                <span>{t(locale, 'pluginAppleClearStateBtn')}</span>
              </button>
            )}
          </div>
        )}
      </div>

      {/* Acquisition Method Tabs */}
      <div class="subnav-pill glass-pill plugin-apple-tabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={tab === 'appleid'}
          class={tab === 'appleid' ? 'subnav-item active' : 'subnav-item'}
          onClick={() => setTab('appleid')}
        >
          {t(locale, 'pluginAppleTabSignIn')}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={tab === 'mac'}
          class={tab === 'mac' ? 'subnav-item active' : 'subnav-item'}
          onClick={() => setTab('mac')}
        >
          {t(locale, 'pluginAppleTabMac')}
        </button>
      </div>

      {tab === 'appleid' ? (
        <div class="plugin-apple-pane">
          {identity && !identity.can_sign_in && (
            <div class="plugin-apple-warn" role="note">
              <Icon name="alert" className="icon-xs" />
              <span>{t(locale, 'pluginAppleNoTool')}</span>
            </div>
          )}

          {needsCode ? (
            <div class="plugin-apple-code-box">
              <p class="plugin-apple-guide">
                {t(
                  locale,
                  identity?.signin_method === 'sms' || (!identity?.signin_method && !identity?.signin_sent)
                    ? 'pluginAppleCodeSentSms'
                    : 'pluginAppleCodeSentDevices'
                )}
              </p>
              <p class="plugin-apple-guide">
                {t(
                  locale,
                  identity?.signin_method === 'sms' || (!identity?.signin_method && !identity?.signin_sent)
                    ? 'pluginAppleCodeSmsTip'
                    : 'pluginAppleCodeFallbackTip'
                )}
              </p>
              <div class="plugin-apple-code-row">
                <input
                  type="text"
                  inputMode="numeric"
                  maxLength={8}
                  class="glass-input"
                  placeholder={t(locale, 'pluginAppleCodePlaceholder')}
                  value={code}
                  onInput={(e) => setCode((e.target as HTMLInputElement).value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      e.preventDefault();
                      void handleSubmitCode();
                    }
                  }}
                />
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  disabled={busy || code.trim().length < 6}
                  onClick={() => void handleSubmitCode()}
                >
                  {t(locale, 'pluginAppleVerifyCodeBtn')}
                </button>
                <button
                  type="button"
                  class="btn btn-secondary btn-sm"
                  disabled={busy}
                  onClick={() => void handleCancelSignIn()}
                >
                  {t(locale, 'pluginAppleCancelBtn')}
                </button>
              </div>
            </div>
          ) : (
            <div class="plugin-apple-form-grid">
              <div class="plugin-apple-region-block">
                <span class="setting-title">{t(locale, 'pluginAppleRegionLabel')}</span>
                <div class="plugin-apple-region-row">
                  <div class="subnav-pill glass-pill plugin-apple-region-pill" role="radiogroup" aria-label={t(locale, 'pluginAppleRegionLabel')}>
                    <button
                      type="button"
                      role="radio"
                      aria-checked={region === 'cn'}
                      disabled={busy || isWorking}
                      class={region === 'cn' ? 'subnav-item active' : 'subnav-item'}
                      onClick={() => {
                        regionTouchedRef.current = true;
                        setRegion('cn');
                      }}
                    >
                      {t(locale, 'pluginAppleRegionCn')}
                    </button>
                    <button
                      type="button"
                      role="radio"
                      aria-checked={region === 'global'}
                      disabled={busy || isWorking}
                      class={region === 'global' ? 'subnav-item active' : 'subnav-item'}
                      onClick={() => {
                        regionTouchedRef.current = true;
                        setRegion('global');
                      }}
                    >
                      {t(locale, 'pluginAppleRegionGlobal')}
                    </button>
                  </div>
                  {region === 'global' && (
                    <label class="plugin-apple-cc-inline">
                      <span>{t(locale, 'pluginAppleCallingCodeLabel')}</span>
                      <input
                        type="text"
                        inputMode="numeric"
                        maxLength={5}
                        class="glass-input plugin-apple-cc-input"
                        disabled={busy || isWorking}
                        placeholder={t(locale, 'pluginAppleCallingCodePlaceholder')}
                        value={callingCode}
                        onInput={(e) => {
                          regionTouchedRef.current = true;
                          setCallingCode((e.target as HTMLInputElement).value.replace(/[^\d+]/g, ''));
                        }}
                      />
                    </label>
                  )}
                </div>
                <p class="plugin-apple-guide">
                  {t(locale, region === 'cn' ? 'pluginAppleRegionHintCn' : 'pluginAppleRegionHintGlobal')}
                </p>
              </div>
              <label class="plugin-input-field">
                <span class="setting-title">{t(locale, 'pluginAppleEmailLabel')}</span>
                <input
                  type="text"
                  class="glass-input"
                  autoComplete="username"
                  disabled={busy || isWorking}
                  placeholder={t(
                    locale,
                    region === 'cn' ? 'pluginAppleEmailPlaceholder' : 'pluginAppleEmailPlaceholderGlobal'
                  )}
                  value={email}
                  onInput={(e) => setEmail((e.target as HTMLInputElement).value)}
                />
              </label>
              <label class="plugin-input-field">
                <span class="setting-title">{t(locale, 'pluginApplePasswordLabel')}</span>
                <input
                  type="password"
                  class="glass-input"
                  autoComplete="current-password"
                  disabled={busy || isWorking}
                  placeholder={t(locale, 'pluginApplePasswordPlaceholder')}
                  value={password}
                  onInput={(e) => setPassword((e.target as HTMLInputElement).value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      e.preventDefault();
                      void handleStartSignIn();
                    }
                  }}
                />
              </label>
              <div class="plugin-apple-advanced">
                <button
                  type="button"
                  class="plugin-apple-advanced-toggle"
                  aria-expanded={showAdvanced}
                  onClick={() => setShowAdvanced((v) => !v)}
                >
                  <span>{showAdvanced ? '▾' : '▸'}</span>
                  <span>{t(locale, 'pluginAppleAdvancedToggle')}</span>
                </button>
                {showAdvanced && (
                  <label class="plugin-input-field">
                    <span class="setting-title">{t(locale, 'pluginAppleClientProfileLabel')}</span>
                    <select
                      class="glass-input"
                      disabled={busy || isWorking}
                      value={clientProfile}
                      onChange={(e) =>
                        setClientProfile((e.target as HTMLSelectElement).value as AppleClientProfile)
                      }
                    >
                      <option value="auto">{t(locale, 'pluginAppleProfileAuto')}</option>
                      <option value="macos-akd">{t(locale, 'pluginAppleProfileMacAkd')}</option>
                      <option value="macos-akd-27">{t(locale, 'pluginAppleProfileMacAkd27')}</option>
                      <option value="icloud-15">{t(locale, 'pluginAppleProfileIcloud15')}</option>
                      <option value="itunes">{t(locale, 'pluginAppleProfileItunes')}</option>
                    </select>
                  </label>
                )}
              </div>
              <div class="plugin-apple-actions-row">
                {isWorking ? (
                  <button
                    type="button"
                    class="btn btn-secondary btn-sm"
                    disabled={busy}
                    onClick={() => void handleCancelSignIn()}
                  >
                    {t(locale, 'pluginAppleCancelBtn')}
                  </button>
                ) : (
                  <button
                    type="button"
                    class="btn btn-primary btn-sm"
                    disabled={
                      busy ||
                      !identity?.can_sign_in ||
                      email.trim().length === 0 ||
                      password.length === 0
                    }
                    onClick={() => void handleStartSignIn()}
                  >
                    <Icon name="key" className="icon-xs" />
                    <span>{t(locale, 'pluginAppleSignInBtn')}</span>
                  </button>
                )}
              </div>
            </div>
          )}

          {isWorking && (
            <div class="plugin-apple-progress">
              {typeof identity?.download_progress === 'number' &&
                identity.download_progress > 0 && (
                  <progress
                    class="upload-progress"
                    max={100}
                    value={identity.download_progress}
                  />
                )}
              {identity?.signin_message && (
                <p class="plugin-apple-status-meta">{identity.signin_message}</p>
              )}
            </div>
          )}

          {signInState === 'later' && identity?.signin_message && (
            <p class="plugin-apple-status-meta">{identity.signin_message}</p>
          )}

          {signInState === 'error' && identity?.signin_error && (
            <div class="airdrop-wifi-error" role="alert">
              <Icon name="alert" className="icon-xs" />
              <span>{identity.signin_error}</span>
            </div>
          )}
        </div>
      ) : (
        <div class="plugin-apple-pane">
          <p class="plugin-apple-guide">{t(locale, 'pluginAppleMacGuide')}</p>

          <div class="plugin-mac-files-grid">
            {(
              [
                {
                  labelKey: 'pluginAppleMacCertLabel' as const,
                  file: certFile,
                  accept: '.pem,.crt,.cer',
                  ref: certInputRef,
                  onPick: setCertFile,
                },
                {
                  labelKey: 'pluginAppleMacKeyLabel' as const,
                  file: keyFile,
                  accept: '.pem,.key',
                  ref: keyInputRef,
                  onPick: setKeyFile,
                },
                {
                  labelKey: 'pluginAppleMacRecordLabel' as const,
                  file: recordFile,
                  accept: '.cms,.plist,.p7m',
                  ref: recordInputRef,
                  onPick: setRecordFile,
                },
                {
                  labelKey: 'pluginAppleMacContactsLabel' as const,
                  file: contactsFile,
                  accept: '.vcf,text/vcard',
                  ref: macVcfInputRef,
                  onPick: setContactsFile,
                },
              ] as const
            ).map((item) => (
              <div key={item.labelKey} class="plugin-mac-file-row">
                <div class="plugin-mac-file-info">
                  <span class="setting-title">{t(locale, item.labelKey)}</span>
                  <span class="plugin-mac-file-name">
                    {item.file ? item.file.name : t(locale, 'pluginAppleMacNotPicked')}
                  </span>
                </div>
                <input
                  ref={item.ref}
                  type="file"
                  accept={item.accept}
                  class="sr-only"
                  onChange={(e) => {
                    const input = e.target as HTMLInputElement;
                    item.onPick(input.files?.[0] ?? null);
                    setMacError('');
                  }}
                />
                <button
                  type="button"
                  class="btn btn-secondary btn-xs"
                  onClick={() => item.ref.current?.click()}
                >
                  {t(locale, 'pluginAppleMacPickFile')}
                </button>
              </div>
            ))}
          </div>

          <label class="plugin-input-field">
            <span class="setting-title">{t(locale, 'pluginAppleMacFolderLabel')}</span>
            <input
              type="text"
              class="glass-input"
              placeholder={t(locale, 'pluginAppleMacFolderPlaceholder')}
              value={macFolder}
              onInput={(e) => {
                setMacFolder((e.target as HTMLInputElement).value);
                setMacError('');
              }}
            />
          </label>

          {showPassphrase && (
            <label class="plugin-input-field">
              <span class="setting-title">{t(locale, 'pluginAppleMacPassphraseLabel')}</span>
              <input
                ref={passphraseInputRef}
                type="password"
                class="glass-input"
                placeholder={t(locale, 'pluginAppleMacPassphrasePlaceholder')}
                value={macPassphrase}
                onInput={(e) => setMacPassphrase((e.target as HTMLInputElement).value)}
              />
            </label>
          )}

          {macError && (
            <div class="airdrop-wifi-error" role="alert">
              <Icon name="alert" className="icon-xs" />
              <span>{macError}</span>
            </div>
          )}

          <div class="plugin-apple-actions-row">
            <button
              type="button"
              class="btn btn-primary btn-sm"
              disabled={busy || (!(certFile && keyFile && recordFile) && macFolder.trim().length === 0)}
              onClick={() => void handleMacImport()}
            >
              <Icon name="upload" className="icon-xs" />
              <span>{t(locale, 'pluginAppleMacImportBtn')}</span>
            </button>
          </div>
        </div>
      )}
    </section>
  );
}
