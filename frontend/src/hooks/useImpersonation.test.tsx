import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { renderHook, act, waitFor } from '@testing-library/react';
import { createElement, type ReactNode } from 'react';
import { BrowserRouter, useLocation, useNavigate } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { deferred } from '../test/deferred';
import { useViewableAddresses } from './useAddressVisibility';
import { useChainStats } from './useChainStats';
import {
  ImpersonationProvider,
  ImpersonationTokenMirror,
  useImpersonation,
  getImpersonationTokenHeader,
} from './useImpersonation';

vi.mock('../lib/auth', () => ({
  useAuth: () => ({ auth: { did: 'did:test:viewer', expiresAt: 123 }, isAuthenticated: true, isLoading: false }),
}));

function wrapper({ children }: { children: ReactNode }) {
  return createElement(ImpersonationProvider, null,
    createElement(ImpersonationTokenMirror, { key: 'mirror' }),
    children,
  );
}

function routerWrapper({ children }: { children: ReactNode }) {
  return wrapper({ children: createElement(BrowserRouter, { basename: '/explorer' }, children) });
}

function useDisclosureAccess() {
  const session = useImpersonation();
  const location = useLocation();
  return { ...session, location, disclosuresEnabled: !session.isActive && !session.restoring };
}

function queryWrapper(client: QueryClient) {
  return ({ children }: { children: ReactNode }) => createElement(
    QueryClientProvider, { client }, routerWrapper({ children })
  );
}

function mockFetch(responses: Array<{ status: number; body?: unknown }>) {
  let i = 0;
  return vi.fn(async () => {
    const r = responses[i++] ?? responses[responses.length - 1];
    return new Response(JSON.stringify(r.body ?? {}), { status: r.status });
  });
}

beforeEach(() => {
  // Reset URL between tests so ?as= doesn't bleed across cases.
  window.history.replaceState({}, '', '/');
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe('useImpersonation', () => {
  it.each(['pending', 'completed'])('resumes viewer stats and grants on Back with %s revocation', async (revocation) => {
    window.history.replaceState({}, '', '/explorer/?page=2&as=TOK-X#results');
    const metadata = deferred<Response>();
    const revoke = deferred<Response>();
    const statsTokens: Array<string | null> = [];
    const grantsTokens: Array<string | null> = [];
    let restoreSignal: AbortSignal | null | undefined;
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (url, init) => {
      if (String(url).endsWith('/impersonation/TOK-X')) {
        if (init?.method === 'DELETE') return revoke.promise;
        restoreSignal = init?.signal;
        return metadata.promise;
      }
      const token = new Headers(init?.headers).get('X-Impersonate-Token');
      if (String(url).endsWith('/stats')) {
        statsTokens.push(token);
        return Response.json({ totalTransactions: token ? 3 : 7 });
      }
      grantsTokens.push(token);
      return Response.json({ disclosed_addresses: [{ grant_id: 'viewer-grant' }] });
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { result, unmount } = renderHook(() => {
      const location = useLocation();
      const navigate = useNavigate();
      const { isActive, stop } = useImpersonation();
      const { data: stats } = useChainStats(location.pathname === '/');
      const { data: grants } = useViewableAddresses();
      return { location, navigate, isActive, stop, stats, grants };
    }, { wrapper: queryWrapper(client) });

    await waitFor(() => expect(result.current.stats?.totalTransactions).toBe(3));
    expect(statsTokens).toEqual(['TOK-X']);
    expect(grantsTokens).toEqual([]);
    act(() => { void result.current.navigate('/blocks'); });
    expect(result.current.location.pathname).toBe('/blocks');
    let stopped: Promise<void>;
    act(() => { stopped = result.current.stop(); });
    if (revocation === 'completed') {
      await act(async () => {
        revoke.resolve(new Response(null, { status: 204 }));
        await stopped;
      });
    }

    act(() => window.history.back());
    await waitFor(() => expect(result.current.location.pathname).toBe('/'));
    expect(result.current.location.search).toBe('?page=2');
    expect(result.current.location.hash).toBe('#results');
    expect(result.current.isActive).toBe(false);
    await waitFor(() => expect(result.current.stats?.totalTransactions).toBe(7));
    await waitFor(() => expect(result.current.grants?.disclosedAddresses[0].grantId).toBe('viewer-grant'));
    expect(statsTokens).toEqual(['TOK-X', null]);
    expect(grantsTokens).toEqual([null]);
    expect(restoreSignal?.aborted).toBe(true);
    expect(fetchSpy.mock.calls.filter(([url, init]) => String(url).endsWith('/impersonation/TOK-X') && init?.method === 'GET')).toHaveLength(1);

    await act(async () => {
      metadata.resolve(Response.json({ target_did: 'did:p:x', org_id: 'org-7', expires_at: new Date(Date.now() + 3600000).toISOString() }));
      revoke.resolve(new Response(null, { status: 204 }));
      await stopped;
    });
    expect(result.current.isActive).toBe(false);
    expect(result.current.location.search).toBe('?page=2');
    unmount();
    client.clear();
  });

  it('treats an empty ?as= as no View-as and fetches the viewer stats', async () => {
    window.history.replaceState({}, '', '/explorer/?as=');
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => Response.json({ totalTransactions: 7 }));
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { result, unmount } = renderHook(() => ({
      stats: useChainStats().data,
      restoring: useImpersonation().restoring,
    }), { wrapper: queryWrapper(client) });
    await waitFor(() => expect(result.current.stats?.totalTransactions).toBe(7));
    expect(result.current.restoring).toBe(false);
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(String(fetchSpy.mock.calls[0][0])).toMatch(/\/stats$/);
    unmount();
    client.clear();
  });

  it('resumes router-based disclosures after stopping a restored View-as session', async () => {
    window.history.replaceState({ preserved: 'router state' }, '', '/explorer/transactions?page=2&as=TOK-X#results');
    vi.spyOn(globalThis, 'fetch').mockImplementation(mockFetch([
      { status: 200, body: { target_did: 'did:p:x', org_id: 'org-7', expires_at: new Date(Date.now() + 3600000).toISOString() } },
      { status: 200 },
    ]) as typeof fetch);
    const { result } = renderHook(useDisclosureAccess, { wrapper: routerWrapper });
    expect(result.current.disclosuresEnabled).toBe(false);
    await waitFor(() => expect(result.current.targetDID).toBe('did:p:x'));
    await act(async () => { await result.current.stop(); });
    expect(result.current.disclosuresEnabled).toBe(true);
    expect(result.current.location.pathname).toBe('/transactions');
    expect(result.current.location.search).toBe('?page=2');
    expect(result.current.location.hash).toBe('#results');
    expect(window.history.state.preserved).toBe('router state');
  });

  it.each([401, 404])('resumes router-based disclosures after rejecting a restored token (%s)', async (status) => {
    window.history.replaceState({}, '', '/explorer/privacy?as=invalid&org=org-7');
    let rejectRestore!: () => void;
    const response = new Promise<Response>((resolve) => {
      rejectRestore = () => resolve(new Response(null, { status }));
    });
    vi.spyOn(globalThis, 'fetch').mockReturnValue(response);
    const { result } = renderHook(useDisclosureAccess, { wrapper: routerWrapper });
    expect(result.current.disclosuresEnabled).toBe(false);
    await act(async () => { rejectRestore(); });
    await waitFor(() => expect(result.current.disclosuresEnabled).toBe(true));
    expect(result.current.location.search).toBe('?org=org-7');
  });

  it('keeps the active session in the URL when Back reaches a page from before View-as', async () => {
    window.history.replaceState({}, '', '/explorer/blocks?page=3');
    vi.spyOn(globalThis, 'fetch').mockImplementation((async () =>
      new Response(JSON.stringify({
        token: 'TOK-B',
        expires_at: new Date(Date.now() + 60 * 60 * 1000).toISOString(),
        target_did: 'did:p:target',
        org_id: 'org-7',
      }), { status: 200 })) as unknown as typeof fetch);

    const { result } = renderHook(() => {
      const session = useImpersonation();
      return { ...session, location: useLocation(), navigate: useNavigate() };
    }, { wrapper: routerWrapper });

    act(() => result.current.navigate('/users'));
    await act(async () => {
      await result.current.start('did:p:target', 'org-7');
    });
    act(() => result.current.navigate('/tx/0xabc?as=TOK-B'));
    await waitFor(() => expect(result.current.location.pathname).toBe('/tx/0xabc'));

    act(() => window.history.back());
    await waitFor(() => expect(result.current.location.pathname).toBe('/users'));
    act(() => window.history.back());
    await waitFor(() => expect(result.current.location.pathname).toBe('/blocks'));

    expect(result.current.isActive).toBe(true);
    await waitFor(() => expect(new URLSearchParams(result.current.location.search).get('as')).toBe('TOK-B'));
    expect(new URLSearchParams(result.current.location.search).get('page')).toBe('3');
    expect(new URLSearchParams(window.location.search).get('as')).toBe('TOK-B');
  });

  it('starts a session and exposes target DID + org + token', async () => {
    const fetchSpy = vi.fn(async () =>
      new Response(
        JSON.stringify({
          token: 'TOK-1',
          expires_at: new Date(Date.now() + 60 * 60 * 1000).toISOString(),
          target_did: 'did:p:target',
          org_id: 'org-7',
        }),
        { status: 200 }
      )
    );
    vi.spyOn(globalThis, 'fetch').mockImplementation(fetchSpy as unknown as typeof fetch);

    const { result } = renderHook(() => useImpersonation(), { wrapper });
    expect(result.current.isActive).toBe(false);

    await act(async () => {
      await result.current.start('did:p:target', 'org-7');
    });

    expect(result.current.isActive).toBe(true);
    expect(result.current.token).toBe('TOK-1');
    expect(result.current.targetDID).toBe('did:p:target');
    expect(result.current.orgID).toBe('org-7');
    // The start request must carry both target_did and org_id (RD-994).
    const startCall = fetchSpy.mock.calls.find(
      (c) => String(c[0]).includes('/api/impersonation/start')
    );
    expect(startCall).toBeDefined();
    const sentBody = JSON.parse(String((startCall![1] as RequestInit).body));
    expect(sentBody).toEqual({ target_did: 'did:p:target', org_id: 'org-7' });
    // URL must carry ?as=TOK-1 so refreshes preserve view-as state.
    expect(new URLSearchParams(window.location.search).get('as')).toBe('TOK-1');
    // The module-level mirror used by fetch wrapper sees the same token.
    await waitFor(() => expect(getImpersonationTokenHeader()).toBe('TOK-1'));
  });

  // RD-994 — start without an org throws before any fetch is made.
  it('rejects start when no org is provided', async () => {
    const fetchSpy = vi.fn();
    vi.spyOn(globalThis, 'fetch').mockImplementation(fetchSpy as unknown as typeof fetch);

    const { result } = renderHook(() => useImpersonation(), { wrapper });
    await act(async () => {
      await expect(result.current.start('did:p:target', '')).rejects.toThrow(/organization/i);
    });
    expect(result.current.isActive).toBe(false);
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('rejects chained start while a session is active', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(
      mockFetch([
        {
          status: 200,
          body: {
            token: 'TOK-1',
            expires_at: new Date(Date.now() + 60 * 60 * 1000).toISOString(),
            target_did: 'did:p:a',
            org_id: 'org-7',
          },
        },
      ]) as unknown as typeof fetch
    );
    const { result } = renderHook(() => useImpersonation(), { wrapper });
    await act(async () => {
      await result.current.start('did:p:a', 'org-7');
    });

    await act(async () => {
      await expect(result.current.start('did:p:b', 'org-7')).rejects.toThrow();
    });
    expect(result.current.targetDID).toBe('did:p:a');
  });

  it('stop() clears session + URL and calls DELETE', async () => {
    const calls: Array<{ url: string; method?: string }> = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(((url: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(url), method: init?.method });
      if (init?.method === 'DELETE') {
        return Promise.resolve(new Response(null, { status: 204 }));
      }
      return Promise.resolve(
        new Response(
          JSON.stringify({
            token: 'TOK-X',
            expires_at: new Date(Date.now() + 1000 * 60 * 60).toISOString(),
            target_did: 'did:p:x',
            org_id: 'org-7',
          }),
          { status: 200 }
        )
      );
    }) as unknown as typeof fetch);

    const { result } = renderHook(() => useImpersonation(), { wrapper });
    await act(async () => {
      await result.current.start('did:p:x', 'org-7');
    });
    expect(result.current.isActive).toBe(true);

    await act(async () => {
      await result.current.stop();
    });

    expect(result.current.isActive).toBe(false);
    expect(new URLSearchParams(window.location.search).get('as')).toBeNull();
    expect(calls.some((c) => c.url.includes('/api/impersonation/TOK-X') && c.method === 'DELETE')).toBe(true);
    await waitFor(() => expect(getImpersonationTokenHeader()).toBeNull());
  });

  it('surfaces friendly error on 404 from the BFF', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ error: 'Target user not found' }), { status: 404 })
    );

    const { result } = renderHook(() => useImpersonation(), { wrapper });

    await act(async () => {
      await expect(result.current.start('did:p:nonexistent', 'org-7')).rejects.toThrow(/not found/);
    });
    expect(result.current.isActive).toBe(false);
    expect(result.current.error).toMatch(/not found/i);
  });
});
