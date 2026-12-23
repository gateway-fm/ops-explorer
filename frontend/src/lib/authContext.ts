import { createContext, useContext } from 'react';

export interface AuthState {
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

export interface AuthContextType {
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

export const AuthContext = createContext<AuthContextType | undefined>(undefined);

export function useAuth() {
  const context = useContext(AuthContext);
  if (context === undefined) throw Error('useAuth must be used within an AuthProvider');
  return context;
}
