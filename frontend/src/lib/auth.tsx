import { createContext, useContext, useState, useEffect, useCallback, useRef, type ReactNode } from 'react';
import { api } from './api';

interface AuthState {
  authenticated: boolean;
  did: string | null;
  expiresAt: number | null;
  walletManagementUrl?: string;
}

/** Work that has to happen when the viewer logs out (e.g. ending View-as). */
export interface LogoutStep {
  /** Runs first, while the session cookie is still valid. Best effort: a failure does not stop the logout. */
  beforeSignOut: () => Promise<void>;
  /** Runs in the same state update that signs the viewer out. */
  onSignOut: () => void;
}

interface AuthContextType {
  isAuthenticated: boolean;
  isLoading: boolean;
  // SSO login is available (reported by /auth/status, independent of /stats).
  loginEnabled: boolean;
  auth: AuthState;
  logout: () => Promise<void>;
  checkStatus: () => Promise<void>;
  /** Adds a step to every logout; returns a function that removes it. */
  registerLogoutStep: (step: LogoutStep) => () => void;
}

const AuthContext = createContext<AuthContextType | undefined>(undefined);

export function AuthProvider({ children }: { children: ReactNode }) {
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

// eslint-disable-next-line react-refresh/only-export-components
export function useAuth() {
  const context = useContext(AuthContext);
  if (context === undefined) {
    throw new Error('useAuth must be used within an AuthProvider');
  }
  return context;
}
