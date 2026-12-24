import { useState, useEffect, useCallback, useRef, type ReactNode } from 'react';
import { api } from './api';
import { isV2 } from './v2Session';
import { V2AuthProvider } from './authV2';
import { AuthContext, type AuthState, type LogoutStep } from './authContext';
// eslint-disable-next-line react-refresh/only-export-components -- useAuth stays importable from lib/auth
export { useAuth } from './authContext';
export type { AuthContextType, LogoutStep } from './authContext';

export function AuthProvider({ children }: { children: ReactNode }) {
  return isV2() ? <V2AuthProvider context={AuthContext}>{children}</V2AuthProvider> : <LegacyAuthProvider>{children}</LegacyAuthProvider>;
}

function LegacyAuthProvider({ children }: { children: ReactNode }) {
  const [isLoading, setIsLoading] = useState(true);
  const [loginEnabled, setLoginEnabled] = useState(false);
  const [auth, setAuth] = useState<AuthState>({
    authenticated: false,
    did: null,
    expiresAt: null,
  });

  const checkStatus = useCallback(async () => {
    try {
      const status = await api.auth.status();
      setLoginEnabled(status.enabled === true);
      setAuth({
        authenticated: status.authenticated,
        did: status.did || null,
        expiresAt: status.expires_at || null,
        walletManagementUrl: status.wallet_management_url,
      });
    } catch {
      setAuth({ authenticated: false, did: null, expiresAt: null });
    } finally {
      setIsLoading(false);
    }
  }, []);

  useEffect(() => {
    checkStatus();
  }, [checkStatus]);

  const logoutSteps = useRef(new Set<LogoutStep>());
  const registerLogoutStep = useCallback((step: LogoutStep) => {
    logoutSteps.current.add(step);
    return () => {
      logoutSteps.current.delete(step);
    };
  }, []);

  const logout = useCallback(async () => {
    const steps = [...logoutSteps.current];
    await Promise.allSettled(steps.map(async (step) => step.beforeSignOut()));
    try {
      await api.auth.logout();
    } finally {
      // One update: the viewer changes once, and ViewerCacheReset resets the
      // cached queries and refetches the mounted ones as the signed-out viewer.
      setAuth({ authenticated: false, did: null, expiresAt: null });
      for (const step of steps) step.onSignOut();
    }
  }, []);

  return (
    <AuthContext.Provider
      value={{
        isAuthenticated: auth.authenticated,
        isLoading,
        loginEnabled,
        auth,
        logout,
        checkStatus,
        registerLogoutStep,
      }}
    >
      {children}
    </AuthContext.Provider>
  );
}
