import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import {
  ApiError,
  fetchActiveReceiver,
  fetchActiveReceiverQR,
  fetchReceives,
  fetchSettings,
  fetchShareQR,
  fetchShares,
} from '../api/client';
import type { ToolViewProps } from '../registry';
import type {
  QRPayload,
  ReceiveRecord,
  ReceiverInfo,
  RouteHash,
  ShareItem,
  UploadRecord,
} from '../types';
import AirDropView from './AirDropView';
import { ReceivesWorkbench } from './ReceivesWorkbench';
import { SharesWorkbench } from './SharesWorkbench';

export default function FileTransferView(props: ToolViewProps) {
  const {
    routeHash,
    locale,
    lanBaseURL,
    settingsRevision,
    notify,
    openConfirm,
    onBadgeChange,
    onConnectionChange,
  } = props;
  const [shares, setShares] = useState<ShareItem[]>([]);
  const [receives, setReceives] = useState<ReceiveRecord[]>([]);
  const [uploads, setUploads] = useState<UploadRecord[]>([]);
  const [receiver, setReceiver] = useState<ReceiverInfo | null>(null);
  const [receiveQR, setReceiveQR] = useState<QRPayload | null>(null);
  const [shareQRs, setShareQRs] = useState<Record<string, QRPayload>>({});
  const [lanNotice, setLanNotice] = useState('');
  const [fallbackLanBaseURL, setFallbackLanBaseURL] = useState('');

  const qrStampsRef = useRef<Record<string, number>>({});
  const previousBaseRef = useRef<string | undefined>(undefined);
  const receiveStateRef = useRef<{ receiver: ReceiverInfo | null; receiveQR: QRPayload | null }>({
    receiver: null,
    receiveQR: null,
  });
  const refreshInFlightRef = useRef<Promise<void> | null>(null);
  const refreshQueuedRef = useRef(false);
  const pollTimerRef = useRef<number | null>(null);
  const sseRefreshTimerRef = useRef<number | null>(null);
  const lastFocusRefreshRef = useRef(0);
  const routeHashRef = useRef<RouteHash>(routeHash);
  const prevRouteHashRef = useRef<RouteHash>(routeHash);
  const uploadsRef = useRef<UploadRecord[]>(uploads);
  const mountedRef = useRef(true);

  routeHashRef.current = routeHash;
  uploadsRef.current = uploads;
  receiveStateRef.current = { receiver, receiveQR };

  const getQrStamp = useCallback((url: string): number => {
    if (!url) return 0;
    if (!qrStampsRef.current[url]) {
      qrStampsRef.current[url] = Date.now();
    }
    return qrStampsRef.current[url];
  }, []);

  const syncUploadBadges = useCallback(
    (nextUploads: UploadRecord[]) => {
      onBadgeChange({
        pendingApprovals: nextUploads.filter((u) => u.status === 'pending').length,
        activeTransfers: nextUploads.filter((u) => u.status === 'active').length,
      });
    },
    [onBadgeChange]
  );

  const loadReceiveEntry = useCallback(async () => {
    const nextReceiver = await fetchActiveReceiver();
    if (!mountedRef.current) return;
    if (!nextReceiver.url) {
      setReceiver(nextReceiver);
      setReceiveQR(null);
      return;
    }

    const prev = receiveStateRef.current;
    let nextQR = prev.receiveQR;
    if (
      !prev.receiver ||
      prev.receiver.id !== nextReceiver.id ||
      prev.receiver.url !== nextReceiver.url
    ) {
      nextQR = null;
    }
    setReceiver(nextReceiver);
    if (!nextQR || nextQR.url !== nextReceiver.url) {
      try {
        nextQR = await fetchActiveReceiverQR();
      } catch (err) {
        if (err instanceof ApiError && (err.status === 404 || err.status === 503)) {
          nextQR = null;
        } else {
          throw err;
        }
      }
    }
    if (!mountedRef.current) return;
    setReceiveQR(nextQR);
  }, []);

  const schedulePollRef = useRef<() => void>(() => {});

  const refreshAll = useCallback(async () => {
    if (!mountedRef.current) return;
    if (refreshInFlightRef.current) {
      refreshQueuedRef.current = true;
      return refreshInFlightRef.current;
    }

    const task = (async () => {
      try {
        const [sharesRes, receivesRes] = await Promise.all([
          fetchShares(),
          fetchReceives(),
          loadReceiveEntry(),
        ]);
        if (!mountedRef.current) return;

        const nextUploads = receivesRes.uploads || [];
        setShares(sharesRes.shares || []);
        setReceives(receivesRes.receives || []);
        setUploads(nextUploads);
        syncUploadBadges(nextUploads);
        onConnectionChange('connected');
      } catch (err) {
        if (!mountedRef.current) return;
        onConnectionChange('error');
        notify(err instanceof Error ? err.message : String(err), 'error');
      } finally {
        refreshInFlightRef.current = null;
        if (mountedRef.current) {
          schedulePollRef.current();
        }
      }
    })();

    refreshInFlightRef.current = task;
    await task;
    if (refreshQueuedRef.current && mountedRef.current) {
      refreshQueuedRef.current = false;
      return refreshAll();
    }
  }, [loadReceiveEntry, notify, onConnectionChange, syncUploadBadges]);

  const schedulePoll = useCallback(() => {
    if (!mountedRef.current) return;
    if (pollTimerRef.current !== null) {
      window.clearTimeout(pollTimerRef.current);
    }
    const fast =
      routeHashRef.current === 'receives' ||
      uploadsRef.current.some((u) => u.status === 'active' || u.status === 'pending');
    const delay = fast ? 2000 : 15000;
    pollTimerRef.current = window.setTimeout(() => {
      pollTimerRef.current = null;
      if (!mountedRef.current) return;
      if (!refreshInFlightRef.current) {
        void refreshAll();
      } else {
        schedulePoll();
      }
    }, delay);
  }, [refreshAll]);

  schedulePollRef.current = schedulePoll;

  // Fetch LAN address notice (and fallback base URL) on mount and whenever settings sync
  useEffect(() => {
    let cancelled = false;
    void fetchSettings()
      .then((res) => {
        if (cancelled || !mountedRef.current) return;
        setLanNotice(res.lan_address_notice || '');
        setFallbackLanBaseURL(res.lan_base_url || '');
      })
      .catch(() => {
        // Primary connection error reporting is handled by refreshAll and App bootstrap
      });
    return () => {
      cancelled = true;
    };
  }, [settingsRevision]);

  const effectiveLanBaseURL = lanBaseURL || fallbackLanBaseURL;

  // Reset QR cache and reload active receiver when LAN base URL changes
  useEffect(() => {
    const prevBase = previousBaseRef.current;
    previousBaseRef.current = effectiveLanBaseURL;
    if (prevBase !== undefined && prevBase !== effectiveLanBaseURL) {
      setShareQRs({});
      qrStampsRef.current = {};
      void loadReceiveEntry().catch(() => {});
    }
  }, [effectiveLanBaseURL, loadReceiveEntry]);

  // Refresh immediately when switching into Receives sub-view and reschedule polling cadence
  useEffect(() => {
    if (prevRouteHashRef.current === routeHash) return;
    prevRouteHashRef.current = routeHash;
    if (routeHash === 'receives') {
      void refreshAll();
    }
    schedulePoll();
  }, [routeHash, refreshAll, schedulePoll]);

  // SSE + focus + visibilitychange + initial refresh
  useEffect(() => {
    mountedRef.current = true;
    let eventSource: EventSource | null = null;
    let sseHasOpened = false;

    const scheduleSSERefresh = () => {
      if (!mountedRef.current) return;
      if (sseRefreshTimerRef.current !== null) return;
      sseRefreshTimerRef.current = window.setTimeout(() => {
        sseRefreshTimerRef.current = null;
        void refreshAll();
      }, 250);
    };

    if (typeof EventSource !== 'undefined') {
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

    const triggerFocusRefresh = () => {
      const now = Date.now();
      if (now - lastFocusRefreshRef.current < 1000) return;
      lastFocusRefreshRef.current = now;
      void refreshAll();
    };

    const onVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        lastFocusRefreshRef.current = Date.now();
        void refreshAll();
      }
    };

    window.addEventListener('focus', triggerFocusRefresh);
    document.addEventListener('visibilitychange', onVisibilityChange);

    void refreshAll();

    return () => {
      mountedRef.current = false;
      if (eventSource) {
        eventSource.close();
      }
      if (pollTimerRef.current !== null) {
        window.clearTimeout(pollTimerRef.current);
        pollTimerRef.current = null;
      }
      if (sseRefreshTimerRef.current !== null) {
        window.clearTimeout(sseRefreshTimerRef.current);
        sseRefreshTimerRef.current = null;
      }
      window.removeEventListener('focus', triggerFocusRefresh);
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, [refreshAll]);

  const ensureShareQR = useCallback(
    async (shareId: string): Promise<QRPayload | null> => {
      try {
        const qr = await fetchShareQR(shareId);
        if (!mountedRef.current) return null;
        setShareQRs((prev) => ({ ...prev, [shareId]: qr }));
        return qr;
      } catch (err) {
        if (mountedRef.current) {
          notify(err instanceof Error ? err.message : String(err), 'error');
        }
        return null;
      }
    },
    [notify]
  );

  const onShareCreated = useCallback(async (created: ShareItem) => {
    setShares((prev) => [created, ...prev.filter((item) => item.id !== created.id)]);
    try {
      const qr = await fetchShareQR(created.id);
      if (!mountedRef.current) return;
      setShareQRs((prev) => ({ ...prev, [created.id]: qr }));
    } catch {
      // LAN address may not be configured yet
    }
  }, []);

  const onShareDeleted = useCallback((shareId: string) => {
    setShares((prev) => prev.filter((item) => item.id !== shareId));
    setShareQRs((prev) => {
      const next = { ...prev };
      delete next[shareId];
      return next;
    });
  }, []);

  const onSharesCleared = useCallback(() => {
    setShares([]);
    setShareQRs({});
  }, []);

  const onReceivesCleared = useCallback(() => {
    setReceives([]);
    setUploads([]);
    syncUploadBadges([]);
  }, [syncUploadBadges]);

  if (routeHash === 'airdrop') {
    return <AirDropView key="airdrop" {...props} />;
  }

  if (routeHash === 'receives') {
    return (
      <ReceivesWorkbench
        key="receives"
        locale={locale}
        receives={receives}
        uploads={uploads}
        receiver={receiver}
        receiveQR={receiveQR}
        getQrStamp={getQrStamp}
        notify={notify}
        openConfirm={openConfirm}
        refreshAll={refreshAll}
        onReceivesCleared={onReceivesCleared}
      />
    );
  }

  return (
    <SharesWorkbench
      key="shares"
      locale={locale}
      lanBaseURL={effectiveLanBaseURL}
      lanNotice={lanNotice}
      shares={shares}
      shareQRs={shareQRs}
      getQrStamp={getQrStamp}
      notify={notify}
      openConfirm={openConfirm}
      ensureShareQR={ensureShareQR}
      onShareCreated={onShareCreated}
      onShareDeleted={onShareDeleted}
      onSharesCleared={onSharesCleared}
    />
  );
}
