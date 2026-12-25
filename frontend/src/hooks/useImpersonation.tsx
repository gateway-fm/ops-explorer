import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { VIEW_AS_PARAM, viewAsTokenFromParams } from '../lib/viewAs';

/**
 * RD-928 "View as user" — admin-driven impersonation for tier-2 admins.
 *
 * Design notes:
 *   - The browser only ever sees the opaque session token, never the target
 *     DID directly. The token lives in the URL as ?as=<token> so refreshes
 *     and shareable links inside the org are explicit and revocable, while
 *     DIDs are kept out of history / referrers / clipboard paste.
 *   - One session at a time per tab. start() while a session is already
 *     active throws — the UI is expected to surface that as "exit first".
 *   - An expiry watcher fires stop() automatically when the token TTL
 *     passes, so a banner cannot linger beyond the BFF-honoured window.
 */

export interface ImpersonationSession {
  token: string;
  targetDID: string;
  /** RD-994: the org this session is anchored to. */
  orgID: string;
  expiresAt: Date;
}

export interface ImpersonationContextValue {
  session: ImpersonationSession | null;
  /** Convenience aliases — common access pattern, avoids `?.` everywhere. */
  token: string | null;
  targetDID: string | null;
  orgID: string | null;
  expiresAt: Date | null;
  isActive: boolean;
  /** Initial URL token has yet to be installed in the current session. */
  restoring: boolean;
  /** Last error message thrown by start/stop; null if none. */
  error: string | null;
  /**
   * Mint a session for the given target IN the given org (RD-994). Throws if
   * a session is already active (no chained impersonation), or if the backend
   * rejects (target-not-in-org or unknown target produces a 404 here;
   * org-not-administered produces a 403; both mirrored from the privacy-proxy).
   */
  start: (targetDID: string, orgID: string) => Promise<void>;
  /** Revoke + clear current session. Safe to call when no session. */
  stop: () => Promise<void>;
  /**
   * Ending View-as on logout takes two steps around the sign-out, because
   * the BFF only revokes a session for the signed-in admin who started it.
   * revokeForSignOut revokes the current session while the session cookie
   * is still valid; it is best effort and never throws. clearForSignOut then
   * drops the session locally (token, URL, banner) in the same update that
   * signs the viewer out. Pending starts are cancelled as logout begins.
   */
  revokeForSignOut: () => Promise<void>;
  clearForSignOut: () => void;
}

const ImpersonationContext = createContext<ImpersonationContextValue | undefined>(undefined);

const URL_PARAM = VIEW_AS_PARAM;
const START_ENDPOINT = '/api/impersonation/start';
const STOP_ENDPOINT = (token: string) => `/api/impersonation/${encodeURIComponent(token)}`;

interface StartResponse {
  token: string;
  expires_at: string;
  target_did: string;
  org_id: string;
}

function readTokenFromURL(): string | null {
  if (typeof window === 'undefined') return null;
  return viewAsTokenFromParams(new URLSearchParams(window.location.search));
}

function writeTokenToURL(token: string | null) {
  if (typeof window === 'undefined') return;
  const url = new URL(window.location.href);
  if (token) {
    url.searchParams.set(URL_PARAM, token);
  } else {
    url.searchParams.delete(URL_PARAM);
  }
  // This provider lives above BrowserRouter. Native replaceState does not
  // notify it, so publish the location change for useSearchParams consumers
  // and preserve the router's existing history state.
  window.history.replaceState(window.history.state, '', url.toString());
  window.dispatchEvent(new PopStateEvent('popstate', { state: window.history.state }));
}

/**
 * The provider reads ?as= on mount and restores the session in an effect.
 * ViewerIdentitySync resets queries after the token is installed, since
 * route requests can start before that effect runs.
 */
export function ImpersonationProvider({ children }: { children: ReactNode }) {
  const [state, setSession] = useState<ImpersonationSession | 'restoring' | null>(
    () => readTokenFromURL() ? 'restoring' : null
  );
  const restoring = state === 'restoring';
  const session = restoring ? null : state;
  const [error, setError] = useState<string | null>(null);
  const expiryTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const sessionTokenRef = useRef<string | null>(null);
  const restoreRequestRef = useRef<AbortController | null>(null);
  const startControllerRef = useRef<AbortController | null>(null);

  const clearSession = useCallback(() => {
    sessionTokenRef.current = null;
    setSession(null);
    writeTokenToURL(null);
  }, []);

  const clearExpiryTimer = useCallback(() => {
    if (expiryTimerRef.current) {
      clearTimeout(expiryTimerRef.current);
      expiryTimerRef.current = null;
    }
  }, []);

  const endLocally = useCallback(() => {
    clearExpiryTimer();
    restoreRequestRef.current?.abort();
    clearSession();
  }, [clearExpiryTimer, clearSession]);

  const revoke = useCallback(async (token: string, opts: { silent?: boolean } = {}) => {
    try {
      await fetch(STOP_ENDPOINT(token), { method: 'DELETE', credentials: 'include' });
    } catch (err) {
      // Best-effort: revocation failure should not leave the UI stuck in
      // view-as mode. The local session is cleared regardless.
      if (!opts.silent) {
        console.warn('impersonation: stop request failed', err);
      }
    }
  }, []);

  const internalStop = useCallback(
    async (token: string | null, opts: { silent?: boolean } = {}) => {
      if (sessionTokenRef.current !== token) return;
      endLocally();
      if (token) await revoke(token, opts);
    },
    [endLocally, revoke]
  );

  const revokeForSignOut = useCallback(async () => {
    const startController = startControllerRef.current ??= new AbortController();
    startController.abort();
    const token = sessionTokenRef.current;
    if (token) await revoke(token);
  }, [revoke]);

  const clearForSignOut = useCallback(() => {
    startControllerRef.current = null;
    if (sessionTokenRef.current !== null) endLocally();
  }, [endLocally]);

  const stop = useCallback(async () => {
    setError(null);
    await internalStop(session?.token ?? null);
  }, [internalStop, session]);

  const start = useCallback(
    async (targetDID: string, orgID: string) => {
      const { signal } = startControllerRef.current ??= new AbortController();
      signal.throwIfAborted();
      if (sessionTokenRef.current) {
        const msg = 'Already viewing as another user — stop the current view-as session first.';
        setError(msg);
        throw new Error(msg);
      }
      if (!orgID) {
        // RD-994: the org is mandatory. The dashboard always supplies it; a
        // missing org means the entry URL lacked ?org=. Fail fast with a
        // clear, actionable message rather than letting the BFF 400.
        const msg = 'No organization selected for view-as. Open it from the admin dashboard with an org selected.';
        setError(msg);
        throw new Error(msg);
      }
      setError(null);
      const resp = await fetch(START_ENDPOINT, {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ target_did: targetDID, org_id: orgID }),
        signal,
      });
      signal.throwIfAborted();
      if (!resp.ok) {
        // Mirror the BFF response shape. 404 is "target not visible in this
        // org" (could be cross-org or simply nonexistent); 403 is "you don't
        // administer that org / not allowed". We keep the wording generic to
        // avoid information leak.
        let msg: string;
        switch (resp.status) {
          case 404:
            msg = 'User not found or not a member of the selected org.';
            break;
          case 403:
            msg = 'You are not authorised to view-as in the selected org.';
            break;
          case 401:
            msg = 'You must be signed in to use view-as.';
            break;
          case 400:
            msg = 'Invalid view-as request (missing org).';
            break;
          default:
            msg = `Failed to start view-as session (${resp.status}).`;
        }
        setError(msg);
        throw new Error(msg);
      }
      const data: StartResponse = await resp.json();
      signal.throwIfAborted();
      const next: ImpersonationSession = {
        token: data.token,
        targetDID: data.target_did,
        orgID: data.org_id,
        expiresAt: new Date(data.expires_at),
      };
      restoreRequestRef.current?.abort();
      sessionTokenRef.current = next.token;
      setSession(next);
      writeTokenToURL(next.token);
    },
    []
  );

  // Schedule an auto-stop when the token TTL passes. Re-runs on every
  // session change so successive view-as sessions all get their own timer.
  useEffect(() => {
    clearExpiryTimer();
    if (!session) return;
    const ms = session.expiresAt.getTime() - Date.now();
    if (ms <= 0) {
      // Already expired — clean up immediately. The setState happens via
      // internalStop, which is the documented external-state-sync action
      // for this effect (clearing a server-bound session that's gone stale).
      // eslint-disable-next-line react-hooks/set-state-in-effect -- intentional clear of an externally-expired session
      void internalStop(session.token, { silent: true });
      return;
    }
    expiryTimerRef.current = setTimeout(() => {
      void internalStop(session.token, { silent: true });
    }, ms);
    return clearExpiryTimer;
  }, [session, internalStop, clearExpiryTimer]);

  useEffect(() => {
    const reconcileHistoryToken = () => {
      const historyToken = readTokenFromURL();
      // Keep the current session authoritative after mount. Going back can
      // revisit an entry from a stopped session (drop its stale token) or an
      // entry from before View-as started while the session is still active
      // (add the token, so a reload keeps the session).
      if (historyToken !== sessionTokenRef.current) {
        writeTokenToURL(sessionTokenRef.current);
      }
    };
    window.addEventListener('popstate', reconcileHistoryToken);
    return () => window.removeEventListener('popstate', reconcileHistoryToken);
  }, []);

  // Restore from the opening URL only. Requests can use the token while the
  // best-effort metadata lookup fills in the banner and expiry information.
  useEffect(() => {
    const tok = readTokenFromURL();
    if (!tok) {
      // eslint-disable-next-line react-hooks/set-state-in-effect -- the URL may have changed before this effect ran
      setSession(null);
      return;
    }
    sessionTokenRef.current = tok;
    setSession({
      token: tok,
      targetDID: '',
      orgID: '',
      expiresAt: new Date(Date.now() + 60 * 60 * 1000), // optimistic upper bound
    });
    const controller = new AbortController();
    restoreRequestRef.current = controller;
    void (async () => {
      try {
        const resp = await fetch(`/api/impersonation/${encodeURIComponent(tok)}`, {
          method: 'GET',
          credentials: 'include',
          signal: controller.signal,
        });
        if (controller.signal.aborted) return;
        if (resp.ok) {
          const data = (await resp.json()) as { target_did: string; org_id: string; expires_at: string };
          if (controller.signal.aborted) return;
          setSession({
            token: tok,
            targetDID: data.target_did,
            orgID: data.org_id,
            expiresAt: new Date(data.expires_at),
          });
        } else if (resp.status === 401 || resp.status === 404) {
          clearSession();
        }
      } catch {
        // network blip — leave the placeholder so the user isn't kicked
        // out of view-as on a transient error.
      }
    })();
    return () => controller.abort();
  }, [clearSession]);

  const value = useMemo<ImpersonationContextValue>(
    () => ({
      session,
      token: session?.token ?? null,
      targetDID: session?.targetDID ?? null,
      orgID: session?.orgID ?? null,
      expiresAt: session?.expiresAt ?? null,
      isActive: session !== null,
      restoring,
      error,
      start,
      stop,
      revokeForSignOut,
      clearForSignOut,
    }),
    [session, restoring, error, start, stop, revokeForSignOut, clearForSignOut]
  );

  return <ImpersonationContext.Provider value={value}>{children}</ImpersonationContext.Provider>;
}

// eslint-disable-next-line react-refresh/only-export-components
export function useImpersonation(): ImpersonationContextValue {
  const ctx = useContext(ImpersonationContext);
  if (ctx === undefined) {
    throw new Error('useImpersonation must be used within an ImpersonationProvider');
  }
  return ctx;
}

// Module-level singleton reference to the current token, so the fetch
// wrapper (non-hook context) can attach the header without requiring every
// fetch call site to be inside a React component. The provider keeps this
// in sync with `session.token`.
let currentToken: string | null = null;

/** Internal helper used by the fetch wrapper. Not exported in barrel files. */
// eslint-disable-next-line react-refresh/only-export-components
export function getImpersonationTokenHeader(): string | null {
  return currentToken;
}

/**
 * Mirrors the View-as token into the module-level variable the fetch wrapper
 * reads. ViewerIdentitySync mounts it as its first child, so in the commit
 * where the token changes it installs the new header before any page effect
 * fetches. Wrapped in useEffect rather than direct assignment so React's
 * render purity is preserved.
 */
export function ImpersonationTokenMirror() {
  const { token } = useImpersonation();
  useEffect(() => {
    currentToken = token;
    return () => {
      // No-op on unmount: ViewerIdentitySync lives for the app lifetime.
    };
  }, [token]);
  return null;
}
