import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, act, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import type { ReactNode } from 'react';
import { deferred } from '../test/deferred';
import { Transactions } from '../pages/Transactions';
import { api } from './api';
import { AuthProvider, useAuth } from './auth';
import { ImpersonationProvider, getImpersonationTokenHeader, useImpersonation } from '../hooks/useImpersonation';
import { useContractName } from '../hooks/useContractName';
import { useSearchSuggestions } from '../hooks/useSearchSuggestions';
import { ViewerIdentitySync, useViewerScope } from './viewerIdentity';
import { useChainStats } from '../hooks/useChainStats';

// Contract: page data cached for one viewer is never shown to, or kept for,
// another. The effective viewer is the signed-in DID plus the View-as token;
// when either changes, cached queries are reset and the mounted ones refetch
// under the new identity, each once.

const ADDR = '0x' + '1'.repeat(40);
const CONTRACT = '0x' + 'c'.repeat(40);
const ALICE = 'did:test:alice';
const VIEW_AS_TOKEN = 'TOK-1';

type Reply = Response | Promise<Response>;

interface FakeBackend {
  /** DID the session cookie belongs to; null once logged out. */
  sessionDID: string | null;
  /** Holds back the auth status answer until it resolves. */
  statusGate: Promise<void> | null;
  /** Answer for the address-page transactions request, per View-as token. */
  addressTxs: (token: string | null) => Reply;
  /** View-as token header seen on each address-page request. */
  addressTokens: Array<string | null>;
  /** View-as token header seen on each stats request. */
  statsTokens: Array<string | null>;
  /** View-as token header seen on each transactions-list request. */
  txListTokens: Array<string | null>;
  contractReply: (token: string | null) => Reply;
  searchReply: (query: string) => Reply;
  startReply: () => Reply;
  /** Answer for DELETE /api/impersonation/:token (stopping View-as). */
  stopReply: () => Reply;
  /** Session-changing calls in the order they reached the backend. */
  sessionCalls: string[];
}

let backend: FakeBackend;

function txs(...hashes: string[]): Response {
  return Response.json({ data: hashes.map((hash) => ({ hash })), hasMore: false });
}

function viewAsStartReply(): Response {
  return Response.json({
    token: VIEW_AS_TOKEN,
    target_did: 'did:test:bob',
    org_id: 'org-1',
    expires_at: new Date(Date.now() + 3_600_000).toISOString(),
  });
}

function contract(name: string): Response {
  return Response.json({ isVerified: true, contractName: name });
}

function installFetch() {
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url = new URL(String(input), window.location.href);
    const method = init?.method ?? 'GET';
    if (url.pathname === '/api/auth/status') {
      if (backend.statusGate) await backend.statusGate;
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
      return backend.startReply();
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
      return Response.json({ totalTransactions: token ? 3 : backend.sessionDID ? 7 : 1 });
    }
    if (url.pathname === '/api/transactions') {
      backend.txListTokens.push(token);
      return Response.json({ data: [], total: token ? 30 : backend.sessionDID ? 70 : 10, page: 1, pageSize: 25, totalPages: 1 });
    }
    if (url.pathname === `/api/addresses/${CONTRACT}/contract`) {
      return backend.contractReply(token);
    }
    if (url.pathname === '/api/search/suggestions') {
      return backend.searchReply(url.searchParams.get('q') ?? '');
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

// The real chain-stats hook: its key names the viewer, and its query function
// passes the View-as token explicitly instead of reading the module-level header.
function ViewerKeyedStatsProbe() {
  const { data } = useChainStats();
  return <div data-testid="stats">{data?.totalTransactions ?? ''}</div>;
}

// Like the Transactions page: the key names the viewer and the request takes
// the header from the module-level mirror.
function ViewerKeyedTxsProbe() {
  const scope = useViewerScope();
  const { data } = useQuery({
    queryKey: ['transactions', 1, 25, scope],
    queryFn: ({ signal }) => api.getTransactionsPaginated(1, 25, signal),
    retry: false,
  });
  return <div data-testid="tx-list">{data?.total ?? ''}</div>;
}

// AddressLink's fallback lookup for addresses without enriched row data.
function ContractNameProbe() {
  const name = useContractName(CONTRACT);
  return <div data-testid="contract-name">{name ?? ''}</div>;
}

function SearchProbe({ search }: { search: string }) {
  const { suggestions } = useSearchSuggestions(search);
  return <div data-testid="suggestions">{suggestions.map((s) => s.label).join(',')}</div>;
}

function Controls() {
  const { auth, isLoading, logout } = useAuth();
  const { start, stop, isActive } = useImpersonation();
  return (
    <div>
      <span data-testid="viewer">{isLoading ? 'loading' : auth.did ?? 'anonymous'}</span>
      <span data-testid="view-as">{isActive ? 'on' : 'off'}</span>
      <button onClick={() => void logout()}>logout</button>
      <button onClick={() => void start('did:test:bob', 'org-1').catch(() => {})}>start</button>
      <button onClick={() => void stop()}>stop</button>
    </div>
  );
}

function TestApp({ client, search = '', children = <ViewerKeyedTxsProbe /> }: {
  client: QueryClient;
  search?: string;
  children?: ReactNode;
}) {
  return (
    <QueryClientProvider client={client}>
      <AuthProvider>
        <ImpersonationProvider>
          <ViewerIdentitySync>
            <Controls />
            <AddressTxsProbe />
            <ViewerKeyedStatsProbe />
            {children}
            <ContractNameProbe />
            <SearchProbe search={search} />
          </ViewerIdentitySync>
        </ImpersonationProvider>
      </AuthProvider>
    </QueryClientProvider>
  );
}

function renderApp(client: QueryClient) {
  return render(<TestApp client={client} />);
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
    statusGate: null,
    addressTxs: (token) => (token ? txs('bob-tx') : txs('alice-tx')),
    addressTokens: [],
    statsTokens: [],
    txListTokens: [],
    contractReply: (token) => backend.sessionDID === ALICE && !token
      ? contract('AliceVault')
      : new Response(null, { status: 404 }),
    searchReply: () => Response.json({ suggestions: [] }),
    startReply: viewAsStartReply,
    stopReply: () => new Response(null, { status: 204 }),
    sessionCalls: [],
  };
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

  it('sends each viewer-keyed request once per viewer change', async () => {
    const client = newClient();
    renderApp(client);
    await waitFor(() => expect(screen.getByTestId('stats')).toHaveTextContent('7'));
    await waitFor(() => expect(screen.getByTestId('tx-list')).toHaveTextContent('70'));
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent(ALICE));
    const settle = () => act(async () => { await new Promise((done) => setTimeout(done, 0)); });

    // Counts the requests that reached fetch, aborted ones included: the server
    // may already have done the work for a request the client then dropped.
    const step = async (click: string, stats: string, txList: string) => {
      const before = {
        stats: backend.statsTokens.length,
        txList: backend.txListTokens.length,
        address: backend.addressTokens.length,
      };
      await act(async () => {
        screen.getByText(click).click();
      });
      await waitFor(() => {
        expect(backend.statsTokens.length).toBeGreaterThan(before.stats);
        expect(backend.txListTokens.length).toBeGreaterThan(before.txList);
      });
      await waitFor(() => expect(screen.getByTestId('stats')).toHaveTextContent(stats));
      await waitFor(() => expect(screen.getByTestId('tx-list')).toHaveTextContent(txList));
      await settle();
      await settle();
      return {
        stats: backend.statsTokens.slice(before.stats),
        txList: backend.txListTokens.slice(before.txList),
        address: backend.addressTokens.slice(before.address),
      };
    };

    // The address-page query has no viewer in its key, so the reset refetches it: also once.
    expect(await step('start', '3', '30')).toEqual({
      stats: [VIEW_AS_TOKEN], txList: [VIEW_AS_TOKEN], address: [VIEW_AS_TOKEN],
    });
    expect(await step('stop', '7', '70')).toEqual({ stats: [null], txList: [null], address: [null] });
    expect(await step('logout', '1', '10')).toEqual({ stats: [null], txList: [null], address: [null] });
    expect(screen.getByTestId('viewer')).toHaveTextContent('anonymous');
  });

  it('fetches page one only once after each Transactions viewer change', async () => {
    const client = newClient();
    render(
      <TestApp client={client}>
        <MemoryRouter><Transactions /></MemoryRouter>
      </TestApp>,
    );
    await waitFor(() => expect(screen.getByTestId('tx-total-count')).toHaveTextContent('70'));
    expect(backend.txListTokens).toEqual([null]);

    await act(async () => screen.getByText('start').click());
    await waitFor(() => expect(screen.getByTestId('tx-total-count')).toHaveTextContent('30'));
    expect(backend.txListTokens).toEqual([null, VIEW_AS_TOKEN]);

    await act(async () => screen.getByText('stop').click());
    await waitFor(() => expect(screen.getByTestId('tx-total-count')).toHaveTextContent('70'));
    expect(backend.txListTokens).toEqual([null, VIEW_AS_TOKEN, null]);

    await act(async () => screen.getByText('logout').click());
    await waitFor(() => expect(screen.getByTestId('tx-total-count')).toHaveTextContent('10'));
    expect(backend.txListTokens).toEqual([null, VIEW_AS_TOKEN, null, null]);
    expect(cachedData(client)).not.toContain('"total":70');
    expect(cachedData(client)).not.toContain('"total":30');
  });

  it('waits for auth status before loading signed-out Transactions', async () => {
    const status = deferred<void>();
    backend.statusGate = status.promise;
    backend.sessionDID = null;
    render(
      <TestApp client={newClient()}>
        <MemoryRouter><Transactions /></MemoryRouter>
      </TestApp>,
    );
    expect(screen.getByTestId('viewer')).toHaveTextContent('loading');
    expect(backend.txListTokens).toEqual([]);

    await act(async () => status.resolve());
    await waitFor(() => expect(screen.getByTestId('tx-total-count')).toHaveTextContent('10'));
    expect(backend.txListTokens).toEqual([null]);
  });

  it('never shows the next viewer data fetched before the first auth status', async () => {
    // A page can fetch before the auth status arrives. Its request carries
    // the session cookie, so the answer is Alice's although the viewer is not
    // known yet. It must not count as the signed-out viewer's data later.
    const status = deferred<void>();
    backend.statusGate = status.promise;
    const client = newClient();
    renderApp(client);
    await waitFor(() => expect(screen.getByTestId('tx-list')).toHaveTextContent('70'));
    expect(screen.getByTestId('viewer')).toHaveTextContent('loading');

    await act(async () => status.resolve());
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent(ALICE));
    await act(async () => { await new Promise((done) => setTimeout(done, 0)); });

    // Refuse the signed-out refetch, so only data already cached could be shown.
    const fetchMock = vi.mocked(globalThis.fetch);
    const real = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation(async (input, init) => {
      const url = new URL(String(input), window.location.href);
      if (url.pathname === '/api/transactions' && backend.sessionDID === null) {
        return new Response(null, { status: 403 });
      }
      return real(input, init);
    });

    await act(async () => {
      screen.getByText('logout').click();
    });
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent('anonymous'));
    await act(async () => { await new Promise((done) => setTimeout(done, 20)); });
    expect(screen.getByTestId('tx-list')).not.toHaveTextContent('70');
    expect(cachedData(client)).not.toContain('"total":70');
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

  it.each(['logout', 'opening a View-as link'])('ignores a late contract name after %s', async (transition) => {
    const oldReply = deferred<Response>();
    backend.contractReply = vi.fn((token) => (
      backend.sessionDID === ALICE && !token ? oldReply.promise : contract('CurrentVault')
    ));
    if (transition === 'opening a View-as link') {
      window.history.replaceState({}, '', `/?as=${VIEW_AS_TOKEN}`);
    }
    const client = newClient();
    const { rerender } = renderApp(client);
    await waitFor(() => expect(backend.contractReply).toHaveBeenCalledWith(null));
    if (transition === 'logout') {
      await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent(ALICE));
      await act(async () => screen.getByText('logout').click());
    }
    await waitFor(() => expect(screen.getByTestId('contract-name')).toHaveTextContent('CurrentVault'));
    // Let the old response arrive even if the request was cancelled.
    await act(async () => oldReply.resolve(contract('AliceVault')));
    rerender(<TestApp client={client} />);
    expect(screen.getByTestId('contract-name')).toHaveTextContent('CurrentVault');
    expect(cachedData(client)).not.toContain('AliceVault');
  });

  it.each(['displayed', 'in flight'])('discards %s search results when logging out', async (status) => {
    const lateReply = deferred<Response>();
    const results = (label: string) => Response.json({
      suggestions: [{ type: 'token', value: CONTRACT, label }],
    });
    backend.searchReply = vi.fn(() => {
      if (!backend.sessionDID) return results('Public match');
      return status === 'displayed' ? results('Private match') : lateReply.promise;
    });
    render(<TestApp client={newClient()} search="vault" />);
    await waitFor(() => expect(backend.searchReply).toHaveBeenCalledWith('vault'));
    if (status === 'displayed') {
      await waitFor(() => expect(screen.getByTestId('suggestions')).toHaveTextContent('Private match'));
    }

    await act(async () => screen.getByText('logout').click());
    expect(screen.getByTestId('suggestions')).not.toHaveTextContent('Private match');
    await act(async () => lateReply.resolve(results('Late private match')));
    expect(screen.getByTestId('suggestions')).not.toHaveTextContent('Late private match');
    await waitFor(() => expect(screen.getByTestId('suggestions')).toHaveTextContent('Public match'));
  });

  it('does not install a View-as session whose start finishes after logout', async () => {
    const lateReply = deferred<Response>();
    backend.startReply = vi.fn(() => lateReply.promise);
    renderApp(newClient());
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent(ALICE));
    await act(async () => screen.getByText('start').click());
    expect(backend.startReply).toHaveBeenCalledOnce();
    await act(async () => screen.getByText('logout').click());
    await waitFor(() => expect(screen.getByTestId('viewer')).toHaveTextContent('anonymous'));

    await act(async () => lateReply.resolve(viewAsStartReply()));
    expect(screen.getByTestId('view-as')).toHaveTextContent('off');
    expect(new URLSearchParams(window.location.search).has('as')).toBe(false);
    expect(getImpersonationTokenHeader()).toBeNull();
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
    await waitFor(() => expect(screen.getByTestId('stats')).toHaveTextContent('1'));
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
