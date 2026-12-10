import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderHook, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { useChainStats } from './useChainStats';

const mocks = vi.hoisted(() => ({
  auth: vi.fn(),
  impersonation: vi.fn(),
  getStats: vi.fn(),
}));

vi.mock('../lib/auth', () => ({ useAuth: mocks.auth }));
vi.mock('./useImpersonation', () => ({ useImpersonation: mocks.impersonation }));
vi.mock('../lib/api', () => ({ api: { getStats: mocks.getStats } }));

describe('useChainStats', () => {
  it('scopes stats to the signed-in viewer and the current View-as session', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const auth = { did: 'did:test:viewer', expiresAt: 123 };
    mocks.auth.mockReturnValue({ auth, isLoading: true });
    mocks.impersonation.mockReturnValue({ session: null });
    mocks.getStats.mockResolvedValue({ totalTransactions: 12 });
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const { result, rerender } = renderHook(() => useChainStats(), { wrapper });
    expect(mocks.getStats).not.toHaveBeenCalled();

    mocks.auth.mockReturnValue({ auth, isLoading: false });
    rerender();
    await waitFor(() => expect(result.current.data?.totalTransactions).toBe(12));

    window.history.replaceState(null, '', '/?as=view-as-token');
    rerender();
    expect(result.current.data).toBeUndefined();
    expect(mocks.getStats).toHaveBeenCalledTimes(1);

    mocks.impersonation.mockReturnValue({
      session: { token: 'view-as-token', targetDID: 'did:test:target', orgID: 'org', expiresAt: new Date(5000) },
    });
    mocks.getStats.mockResolvedValue({ totalTransactions: 3 });
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.totalTransactions).toBe(3));
    expect(mocks.getStats).toHaveBeenLastCalledWith('view-as-token', expect.any(AbortSignal));
    expect(JSON.stringify(client.getQueryCache().getAll().map((query) => query.queryKey))).not.toContain('view-as-token');

    mocks.auth.mockReturnValue({ auth: { did: null, expiresAt: null }, isLoading: false });
    mocks.impersonation.mockReturnValue({ session: null });
    window.history.replaceState(null, '', '/');
    mocks.getStats.mockResolvedValue({ totalTransactions: 0 });
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.totalTransactions).toBe(0));
    expect(mocks.getStats).toHaveBeenLastCalledWith(null, expect.any(AbortSignal));
    client.clear();
  });

  // ImpersonationProvider ignores an empty ?as= and never creates a session,
  // so treating it as a pending View-as would hold the stats back forever.
  it('treats an empty ?as= as no View-as and fetches the viewer stats', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    mocks.auth.mockReturnValue({ auth: { did: 'did:test:viewer', expiresAt: 1 }, isLoading: false });
    mocks.impersonation.mockReturnValue({ session: null });
    mocks.getStats.mockReset();
    mocks.getStats.mockResolvedValue({ totalTransactions: 7 });
    window.history.replaceState(null, '', '/?as=');
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(() => useChainStats(), { wrapper });
    await waitFor(() => expect(result.current.data?.totalTransactions).toBe(7));
    expect(mocks.getStats).toHaveBeenCalledWith(null, expect.any(AbortSignal));
    expect(JSON.stringify(client.getQueryCache().getAll().map((query) => query.queryKey))).not.toContain('pending-view-as');
    window.history.replaceState(null, '', '/');
    client.clear();
  });
});
