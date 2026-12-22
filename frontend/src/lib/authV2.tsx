import { useCallback, useEffect, useRef, useSyncExternalStore, type Context, type ReactNode } from 'react';
import { flushSync } from 'react-dom';
import { useQueryClient } from '@tanstack/react-query';
import type { AuthContextType, LogoutStep } from './authContext';
import { appSession } from './v2Session';
import { NativeAuthenticationPrompt } from '../components/NativeAuthenticationPrompt';

export function V2AuthProvider({ children, context: Context, gate }: { children: ReactNode; context: Context<AuthContextType | undefined>; gate?: (content: ReactNode) => ReactNode }) {
  const state = useSyncExternalStore(appSession.subscribe, appSession.snapshot);
  const queries = useQueryClient();
  useEffect(() => {
    appSession.onClear(() => { void queries.cancelQueries(); queries.clear(); });
    void appSession.check();
    const timer = window.setInterval(() => { appSession.tick(); }, 500);
    const focus = () => { void appSession.check(); };
    const notice = (event: StorageEvent) => { flushSync(() => appSession.notice(event)); };
    const hide = () => { flushSync(() => appSession.suspend()); };
    const show = (event: PageTransitionEvent) => { if (event.persisted) window.location.reload(); };
    window.addEventListener('focus', focus); window.addEventListener('storage', notice); window.addEventListener('pagehide', hide); window.addEventListener('pageshow', show);
    return () => { clearInterval(timer); window.removeEventListener('focus', focus); window.removeEventListener('storage', notice); window.removeEventListener('pagehide', hide); window.removeEventListener('pageshow', show); appSession.discard(); };
  }, [queries]);
  const logoutSteps = useRef(new Set<LogoutStep>());
  const registerLogoutStep = useCallback((step: LogoutStep) => {
    logoutSteps.current.add(step);
    return () => { logoutSteps.current.delete(step); };
  }, []);
  const logout = useCallback(async () => {
    const steps = [...logoutSteps.current];
    await Promise.allSettled(steps.map(async (step) => step.beforeSignOut()));
    try { await appSession.logout(); } finally { for (const step of steps) step.onSignOut(); }
  }, []);
  const identity = state.identity && state.identity.expires > Math.floor(Date.now() / 1000) ? state.identity : null;
  // Sign-in always goes through OPS in native V2, so login is always available.
  const value: AuthContextType = { isAuthenticated: !!identity, isLoading: state.loading, loginEnabled: true, auth: { authenticated: !!identity, did: identity?.actor ?? null, expiresAt: identity?.expires ?? null }, logout, checkStatus: () => appSession.check(), registerLogoutStep };
  const fallback = <NativeAuthenticationPrompt state={state} />;
  return <Context.Provider value={value}>{identity ? children : gate ? gate(fallback) : fallback}</Context.Provider>;
}
