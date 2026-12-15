import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, act, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import { deferred } from '../test/deferred';
import { api } from './api';
import { AuthProvider, useAuth } from './auth';
import { ImpersonationProvider, getImpersonationTokenHeader, useImpersonation } from '../hooks/useImpersonation';
import { clearContractNameCache, useContractName } from '../hooks/useContractName';
import { ViewerIdentitySync } from './viewerIdentity';

// Contract: page data cached for one viewer is never shown to, or kept for,
// another. The effective viewer is the signed-in DID plus the View-as token;
// when either changes, every cached query is dropped and the mounted ones
// refetch under the new identity.

const ADDR = '0x' + '1'.repeat(40);
const CONTRACT = '0x' + 'c'.repeat(40);
const ALICE = 'did:test:alice';
const VIEW_AS_TOKEN = 'TOK-1';

type Reply = Response | Promise<Response>;

interface FakeBackend {
  /** DID the session cookie belongs to; null once logged out. */
  sessionDID: string | null;
  /** Answer for the address-page transactions request, per View-as token. */
  addressTxs: (token: string | null) => Reply;
  /** View-as token header seen on each address-page request. */
  addressTokens: Array<string | null>;
  /** View-as token header seen on each stats request. */
  statsTokens: Array<string | null>;
  /** View-as token header seen on each transactions-list request. */
  txListTokens: Array<string | null>;
  /** Answer for DELETE /api/impersonation/:token (stopping View-as). */
  stopReply: () => Reply;
  /** Session-changing calls in the order they reached the backend. */
  sessionCalls: string[];
}

let backend: FakeBackend;

function txs(...hashes: string[]): Response {
  return Response.json({ data: hashes.map((hash) => ({ hash })), hasMore: false });
}

function installFetch() {
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url = new URL(String(input), window.location.href);
    const method = init?.method ?? 'GET';
    if (url.pathname === '/api/auth/status') {
      return Response.json(backend.sessionDID
        ? { enabled: true, authenticated: true, did: backend.sessionDID }
        : { enabled: true, authenticated: false });
    }
    if (url.pathname === '/api/auth/logout') {
      backend.sessionCalls.push(`logout as ${backend.sessionDID}`);
      backend.sessionDID = null;
      return Response.json({});
    }
    if (url.pathname === '/api/impersonation/start') {
      return Response.json({
        token: VIEW_AS_TOKEN,
        target_did: 'did:test:bob',
        org_id: 'org-1',
        expires_at: new Date(Date.now() + 3_600_000).toISOString(),
      });
    }
    if (url.pathname === `/api/impersonation/${VIEW_AS_TOKEN}`) {
      if (method === 'DELETE') {
        // The BFF only revokes for the signed-in admin who started View-as.
        backend.sessionCalls.push(`stop as ${backend.sessionDID}`);
        return backend.stopReply();
      }
      return Response.json({
        target_did: 'did:test:bob',
        org_id: 'org-1',
        expires_at: new Date(Date.now() + 3_600_000).toISOString(),
      });
    }
    const token = new Headers(init?.headers).get('X-Impersonate-Token');
    if (url.pathname === `/api/addresses/${ADDR}/transactions`) {
      backend.addressTokens.push(token);
      return backend.addressTxs(token);
    }
    if (url.pathname === '/api/stats') {
      backend.statsTokens.push(token);
      return Response.json({ totalTransactions: token ? 3 : 7 });
    }
    if (url.pathname === '/api/transactions') {
      backend.txListTokens.push(token);
      return Response.json({ data: [], total: token ? 30 : 70, page: 1, pageSize: 25, totalPages: 1 });
    }
    if (url.pathname === `/api/addresses/${CONTRACT}/contract`) {
      // Only Alice, signed in as herself, can see this contract.
      if (backend.sessionDID === ALICE && !token) {
        return Response.json({ isVerified: true, contractName: 'AliceVault' });
      }
      return new Response(null, { status: 404 });
    }
    return new Response(null, { status: 404 });
  });
}

/** Identity the address-page request was made under, read when its query function runs. */
const requestIdentity: Array<{ header: string | null; urlToken: string | null }> = [];

// The Address page's transactions query: its key does not include the viewer.
function AddressTxsProbe() {
  const { data, status } = useQuery({
    queryKey: ['addressTxs', ADDR, undefined, undefined],
    queryFn: () => {
      requestIdentity.push({
        header: getImpersonationTokenHeader(),
        urlToken: new URLSearchParams(window.location.search).get('as'),
      });
      return api.getAddressTransactions(ADDR, 25);
    },
    retry: false,
  });
  const shown = data?.data.map((tx) => tx.hash).join(',') ?? '';
  return <div data-testid="address-txs" data-status={status}>{shown}</div>;
}

// Like useChainStats: the key includes the View-as token and the query
// function passes it explicitly instead of reading the module-level header.
function ViewerKeyedStatsProbe() {
  const { token } = useImpersonation();
  const { data } = useQuery({
    queryKey: ['stats', token],
    queryFn: () => api.getStats(token),
    retry: false,
  });
  return <div data-testid="stats">{data?.totalTransactions ?? ''}</div>;
}

// Like the Transactions page: the key includes the View-as token and the
// request takes the header from the module-level mirror.
function ViewerKeyedTxsProbe() {
  const { token } = useImpersonation();
  const { data } = useQuery({
    queryKey: ['transactions', 1, 25, token],
    queryFn: ({ signal }) => api.getTransactionsPaginated(1, 25, signal),
    retry: false,
  });
  return <div data-testid="tx-list">{data?.total ?? ''}</div>;
}

// AddressLink's contract-name lookup, which keeps names in a module-level cache.
function ContractNameProbe() {
  const name = useContractName(CONTRACT);
  return <div data-testid="contract-name">{name ?? ''}</div>;
}

function Controls() {
  const { auth, isLoading, logout } = useAuth();
  const { start, stop, isActive } = useImpersonation();
  return (
    <div>
      <span data-testid="viewer">{isLoading ? 'loading' : auth.did ?? 'anonymous'}</span>
      <span data-testid="view-as">{isActive ? 'on' : 'off'}</span>
      <button onClick={() => void logout()}>logout</button>
      <button onClick={() => void start('did:test:bob', 'org-1')}>start</button>
      <button onClick={() => void stop()}>stop</button>
    </div>
  );
}

function renderApp(client: QueryClient) {
  return render(
    <QueryClientProvider client={client}>
      <AuthProvider>
        <ImpersonationProvider>
          <ViewerIdentitySync>
            <Controls />
            <AddressTxsProbe />
            <ViewerKeyedStatsProbe />
            <ViewerKeyedTxsProbe />
            <ContractNameProbe />
          </ViewerIdentitySync>
        </ImpersonationProvider>
      </AuthProvider>
    </QueryClientProvider>,
  );
}

function newClient() {
  return new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 1000 } } });
}

function cachedData(client: QueryClient): string {
  return JSON.stringify(client.getQueryCache().getAll().map((q) => q.state.data ?? null));
}

const probe = () => screen.getByTestId('address-txs');

beforeEach(() => {
  window.history.replaceState({}, '', '/');
  requestIdentity.length = 0;
  backend = {
    sessionDID: ALICE,
    addressTxs: (token) => (token ? txs('bob-tx') : txs('alice-tx')),
    addressTokens: [],
    statsTokens: [],
    txListTokens: [],
    stopReply: () => new Response(null, { status: 204 }),
    sessionCalls: [],
  };
  clearContractNameCache();
  installFetch();
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe('ViewerIdentitySync', () => {
  it('drops the previous user\'s data on logout, even when the refetch is refused', async () => {
    const client = newClient();
    renderApp(client);
    await waitFor(() => expect(probe()).toHaveTextContent('alice-tx'));
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent(ALICE));
    // A query nothing is showing right now still holds Alice's data.
    client.setQueryData(['addressTransfers', ADDR, undefined, undefined], { data: [{ hash: 'alice-transfer' }] });

    // Signed out, the address is no longer visible.
    backend.addressTxs = () => new Response(null, { status: 403 });
    await act(async () => {
      screen.getByText('logout').click();
    });

    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent('anonymous'));
    expect(probe()).not.toHaveTextContent('alice-tx');
    await waitFor(() => expect(probe()).toHaveAttribute('data-status', 'error'));
    expect(probe()).not.toHaveTextContent('alice-tx');
    expect(backend.addressTokens).toHaveLength(2);
    expect(cachedData(client)).not.toContain('alice');
  });

  it('drops cached data when View-as starts and again when it stops', async () => {
    const client = newClient();
    renderApp(client);
    await waitFor(() => expect(probe()).toHaveTextContent('alice-tx'));
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent(ALICE));

    const bobReply = deferred<Response>();
    backend.addressTxs = (token) => (token ? bobReply.promise : txs('alice-tx'));
    await act(async () => {
      screen.getByText('start').click();
    });
    await waitFor(() => expect(screen.getByTestId('view-as')).toHaveTextContent('on'));
    // While the target's data loads, the admin's own data is gone.
    await waitFor(() => expect(probe()).toHaveAttribute('data-status', 'pending'));
    expect(probe()).not.toHaveTextContent('alice-tx');
    expect(cachedData(client)).not.toContain('alice');
    expect(requestIdentity.at(-1)).toEqual({ header: VIEW_AS_TOKEN, urlToken: VIEW_AS_TOKEN });
    await act(async () => bobReply.resolve(txs('bob-tx')));
    await waitFor(() => expect(probe()).toHaveTextContent('bob-tx'));

    const aliceReply = deferred<Response>();
    backend.addressTxs = (token) => (token ? txs('bob-tx') : aliceReply.promise);
    await act(async () => {
      screen.getByText('stop').click();
    });
    await waitFor(() => expect(screen.getByTestId('view-as')).toHaveTextContent('off'));
    await waitFor(() => expect(probe()).toHaveAttribute('data-status', 'pending'));
    expect(probe()).not.toHaveTextContent('bob-tx');
    expect(cachedData(client)).not.toContain('bob');
    expect(requestIdentity.at(-1)).toEqual({ header: null, urlToken: null });
    await act(async () => aliceReply.resolve(txs('alice-tx')));
    await waitFor(() => expect(probe()).toHaveTextContent('alice-tx'));

    expect(backend.addressTokens).toEqual([null, VIEW_AS_TOKEN, null]);
  });

  it.each([
    ['signed in', ALICE],
    ['signed out', null],
  ])('does not reset on first load (%s)', async (_label, sessionDID) => {
    backend.sessionDID = sessionDID;
    const client = newClient();
    const reset = vi.spyOn(client, 'resetQueries');
    renderApp(client);
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent(sessionDID ?? 'anonymous'));
    await waitFor(() => expect(probe()).toHaveTextContent('alice-tx'));
    // Let any effect triggered by the auth status settle.
    await act(async () => {});
    expect(reset).not.toHaveBeenCalled();
    expect(backend.addressTokens).toEqual([null]);
    expect(backend.statsTokens).toEqual([null]);
  });

  it('never refetches a viewer-keyed query under its old key and old viewer', async () => {
    const client = newClient();
    renderApp(client);
    await waitFor(() => expect(screen.getByTestId('stats')).toHaveTextContent('7'));
    await waitFor(() => expect(screen.getByTestId('tx-list')).toHaveTextContent('70'));
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent(ALICE));

    const statsBeforeStart = backend.statsTokens.length;
    const txsBeforeStart = backend.txListTokens.length;
    await act(async () => {
      screen.getByText('start').click();
    });
    await waitFor(() => expect(screen.getByTestId('stats')).toHaveTextContent('3'));
    await waitFor(() => expect(screen.getByTestId('tx-list')).toHaveTextContent('30'));
    await act(async () => { await new Promise((done) => setTimeout(done, 0)); });
    // Every request after the switch carries the target's token: no old key
    // refetched with an old closure, and no new key sent with a stale header.
    expect(backend.statsTokens.slice(statsBeforeStart)).not.toContain(null);
    expect(backend.txListTokens.slice(txsBeforeStart)).not.toContain(null);
    expect(cachedData(client)).not.toContain('"totalTransactions":7');
    expect(cachedData(client)).not.toContain('"total":70');

    const statsBeforeStop = backend.statsTokens.length;
    const txsBeforeStop = backend.txListTokens.length;
    await act(async () => {
      screen.getByText('stop').click();
    });
    await waitFor(() => expect(screen.getByTestId('stats')).toHaveTextContent('7'));
    await waitFor(() => expect(screen.getByTestId('tx-list')).toHaveTextContent('70'));
    await act(async () => { await new Promise((done) => setTimeout(done, 0)); });
    expect(backend.statsTokens.slice(statsBeforeStop)).not.toContain(VIEW_AS_TOKEN);
    expect(backend.txListTokens.slice(txsBeforeStop)).not.toContain(VIEW_AS_TOKEN);
    expect(cachedData(client)).not.toContain('"totalTransactions":3');
    expect(cachedData(client)).not.toContain('"total":30');
  });

  it('forgets contract names when the viewer changes', async () => {
    const client = newClient();
    renderApp(client);
    await waitFor(() => expect(screen.getByTestId('contract-name')).toHaveTextContent('AliceVault'));
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent(ALICE));

    await act(async () => {
      screen.getByText('start').click();
    });
    await waitFor(() => expect(screen.getByTestId('view-as')).toHaveTextContent('on'));
    await waitFor(() => expect(screen.getByTestId('contract-name')).toBeEmptyDOMElement());
    await act(async () => { await new Promise((done) => setTimeout(done, 0)); });
    expect(screen.getByTestId('contract-name')).toBeEmptyDOMElement();
  });

  it('refetches under the View-as token when the page is opened with ?as=', async () => {
    window.history.replaceState({}, '', `/?as=${VIEW_AS_TOKEN}`);
    const client = newClient();
    renderApp(client);
    await waitFor(() => expect(screen.getByTestId('view-as')).toHaveTextContent('on'));
    await waitFor(() => expect(probe()).toHaveTextContent('bob-tx'));
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent(ALICE));
    await act(async () => {});
    expect(probe()).toHaveTextContent('bob-tx');
    expect(backend.addressTokens.at(-1)).toBe(VIEW_AS_TOKEN);
    expect(cachedData(client)).not.toContain('alice');
  });

  it.each<[string, () => Reply]>([
    ['revoked', () => new Response(null, { status: 204 })],
    ['stop refused', () => new Response(null, { status: 500 })],
    ['stop request fails', () => Promise.reject(new TypeError('network down'))],
  ])('logging out during View-as ends it first (%s)', async (_label, stopReply) => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    backend.stopReply = stopReply;
    const client = newClient();
    renderApp(client);
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent(ALICE));
    await act(async () => {
      screen.getByText('start').click();
    });
    await waitFor(() => expect(probe()).toHaveTextContent('bob-tx'));
    await waitFor(() => expect(screen.getByTestId('stats')).toHaveTextContent('3'));

    const reset = vi.spyOn(client, 'resetQueries');
    const after = {
      address: backend.addressTokens.length,
      stats: backend.statsTokens.length,
      txList: backend.txListTokens.length,
    };
    await act(async () => {
      screen.getByText('logout').click();
    });
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent('anonymous'));
    await waitFor(() => expect(screen.getByTestId('stats')).toHaveTextContent('7'));
    await act(async () => { await new Promise((done) => setTimeout(done, 0)); });

    // The session is revoked while the admin is still signed in (the BFF
    // only revokes for its owner), then the admin signs out.
    expect(backend.sessionCalls).toEqual([`stop as ${ALICE}`, `logout as ${ALICE}`]);
    expect(screen.getByTestId('view-as')).toHaveTextContent('off');
    expect(new URLSearchParams(window.location.search).get('as')).toBeNull();
    expect(getImpersonationTokenHeader()).toBeNull();
    // No request carries the old token after the logout, and the viewer flips
    // once: one reset, not one for View-as and another for logout.
    expect(backend.addressTokens.slice(after.address)).not.toContain(VIEW_AS_TOKEN);
    expect(backend.statsTokens.slice(after.stats)).not.toContain(VIEW_AS_TOKEN);
    expect(backend.txListTokens.slice(after.txList)).not.toContain(VIEW_AS_TOKEN);
    expect(reset).toHaveBeenCalledTimes(1);
    expect(cachedData(client)).not.toContain('bob');
    expect(cachedData(client)).not.toContain('"totalTransactions":3');
  });
});
