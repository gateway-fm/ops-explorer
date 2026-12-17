import { createContext, useContext, useState, useEffect, useCallback, type ReactNode } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { api } from './api';

interface AuthState {
  authenticated: boolean;
  did: string | null;
  expiresAt: number | null;
  walletManagementUrl?: string;
}

interface AuthContextType {
  isAuthenticated: boolean;
  isLoading: boolean;
  // SSO login is available (reported by /auth/status, independent of /stats).
  loginEnabled: boolean;
  auth: AuthState;
  logout: () => Promise<void>;
  checkStatus: () => Promise<void>;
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

  const queryClient = useQueryClient();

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

  const logout = useCallback(async () => {
    try {
      await api.auth.logout();
    } finally {
      setAuth({ authenticated: false, did: null, expiresAt: null });
      // Invalidate all queries so mounted components refetch with the new
      // (unauthenticated) auth state.  clear() only removes queries from
      // the cache without triggering refetches, so components keep showing
      // stale authenticated data until a manual page refresh.
      await queryClient.invalidateQueries();
    }
  }, [queryClient]);

  return (
    <AuthContext.Provider
      value={{
        isAuthenticated: auth.authenticated,
        isLoading,
        loginEnabled,
        auth,
        logout,
        checkStatus,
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
