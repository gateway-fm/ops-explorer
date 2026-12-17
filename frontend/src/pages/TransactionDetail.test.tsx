import { describe, it, expect, beforeEach, vi } from 'vitest';
import { act, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useNavigate } from 'react-router-dom';
import { renderWithProviders } from '../test/render';
import { server, http, HttpResponse, API, makeTx } from '../test/msw';
import { TransactionDetail } from './TransactionDetail';

// Focus: the tab-VISIBILITY logic (Flow always; Logs/Trace only when data exists),
// plus restricted + not-found states (PLAN §6).

// The signed-in viewer and the View as session, switchable mid-test.
const viewer = vi.hoisted(() => ({
  did: null as string | null,
  viewAs: null as string | null,
  authLoading: false,
  listeners: new Set<() => void>(),
}));

vi.mock('../lib/auth', async (importOriginal) => {
  const React = await import('react');
  return {
    ...(await importOriginal<typeof import('../lib/auth')>()),
    useAuth: () => {
      const subscribe = (cb: () => void) => { viewer.listeners.add(cb); return () => { viewer.listeners.delete(cb); }; };
      const did = React.useSyncExternalStore(subscribe, () => viewer.did);
      const isLoading = React.useSyncExternalStore(subscribe, () => viewer.authLoading);
      return { auth: { did, expiresAt: null }, isAuthenticated: did !== null, isLoading };
    },
  };
});

vi.mock('../hooks/useImpersonation', async (importOriginal) => {
  const React = await import('react');
  return {
    ...(await importOriginal<typeof import('../hooks/useImpersonation')>()),
    // The API client sends the View as token with every read.
    getImpersonationTokenHeader: () => viewer.viewAs,
    useImpersonation: () => {
      const token = React.useSyncExternalStore(
        (cb) => { viewer.listeners.add(cb); return () => { viewer.listeners.delete(cb); }; },
        () => viewer.viewAs,
      );
      return { session: null, token, isActive: token !== null };
    },
  };
});

// The image's VITE_PRIVACY_MODE, switchable per test; every other key is read as usual.
const runtime = vi.hoisted(() => ({ privacyMode: false }));
vi.mock('../lib/runtimeConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/runtimeConfig')>();
  return {
    ...actual,
    getConfig: (key: string, fallback?: string) =>
      key === 'VITE_PRIVACY_MODE' ? (runtime.privacyMode ? 'true' : '') : actual.getConfig(key, fallback),
  };
});

function switchViewer(next: { did?: string | null; viewAs?: string | null; authLoading?: boolean }) {
  act(() => {
    if (next.did !== undefined) viewer.did = next.did;
    if (next.viewAs !== undefined) viewer.viewAs = next.viewAs;
    if (next.authLoading !== undefined) viewer.authLoading = next.authLoading;
    viewer.listeners.forEach((l) => l());
  });
}

describe('TransactionDetail', () => {
  const hash = '0x' + 'a'.repeat(64);
  beforeEach(() => {
    server.resetHandlers();
    viewer.did = null;
    viewer.viewAs = null;
    viewer.authLoading = false;
    runtime.privacyMode = false;
  });

  function mount(h = hash) {
    return renderWithProviders(<TransactionDetail />, { path: '/tx/:hash', initialEntries: [`/tx/${h}`] });
  }

  // Serves rows 50 at a time, the way the API pages a transaction's lists, and
  // records the cursor of each request.
  function paged(rows: unknown[], cursors?: (string | null)[]) {
    return ({ request }: { request: Request }) => {
      const cursor = new URL(request.url).searchParams.get('cursor');
      cursors?.push(cursor);
      const start = cursor ? Number(cursor) : 0;
      const end = Math.min(start + 50, rows.length);
      const more = end < rows.length;
      return HttpResponse.json({ data: rows.slice(start, end), hasMore: more, ...(more ? { nextCursor: String(end) } : {}) });
    };
  }

  type Cursors = { transfers: (string | null)[]; logs: (string | null)[]; internal: (string | null)[] };

  function txEndpoints(over: { logs?: unknown[]; internal?: unknown[]; transfers?: unknown[]; onFlow?: () => void; cursors?: Cursors } = {}) {
    return [
      http.get(`${API}/transactions/${hash}`, () => HttpResponse.json(makeTx(1, { hash }))),
      http.get(`${API}/transactions/${hash}/transfers`, paged(over.transfers ?? [], over.cursors?.transfers)),
      http.get(`${API}/transactions/${hash}/logs`, paged(over.logs ?? [], over.cursors?.logs)),
      http.get(`${API}/transactions/${hash}/internal`, paged(over.internal ?? [], over.cursors?.internal)),
      http.get(`${API}/transactions/${hash}/flow`, () => {
        over.onFlow?.();
        return HttpResponse.json({
          txHash: hash, status: 'success', currency: 'ETH', hasCallData: false, totalSteps: 1, truncated: false,
          summary: 'The sender sent 1 ETH to 0x2222…2222.',
          participants: [
            { address: '0x' + '1'.repeat(40), label: '0x1111…1111', kind: 'account' },
            { address: '0x' + '2'.repeat(40), label: '0x2222…2222', kind: 'account' },
          ],
          steps: [{ index: 0, kind: 'value_transfer', depth: 0, from: '0x' + '1'.repeat(40), to: '0x' + '2'.repeat(40), value: '1', amount: '1', text: 'The sender sent 1 ETH to 0x2222…2222' }],
        });
      }),
    ];
  }

  it('shows only Overview and Flow when there are neither logs nor internal txns', async () => {
    server.use(...txEndpoints());
    mount();
    await waitFor(() => expect(screen.getByTestId('tx-status')).toBeInTheDocument());
    expect(screen.getByTestId('tab-flow')).toBeInTheDocument();
    expect(screen.queryByTestId('tab-logs')).not.toBeInTheDocument();
    expect(screen.queryByTestId('tab-trace')).not.toBeInTheDocument();
  });

  it('loads the flow only when the Flow tab opens', async () => {
    let flowCalls = 0;
    server.use(...txEndpoints({ onFlow: () => { flowCalls++; } }));
    mount();
    await waitFor(() => expect(screen.getByTestId('tx-status')).toBeInTheDocument());
    expect(flowCalls).toBe(0);
    await userEvent.click(screen.getByTestId('tab-flow'));
    await waitFor(() => expect(screen.getByTestId('flow-step-text')).toHaveTextContent('The sender sent 1 ETH'));
    expect(flowCalls).toBe(1);
  });

  // Each viewer gets their own redaction of the transaction: starting View as, or
  // signing in as someone else, reads the page again instead of showing what the
  // previous viewer was allowed to see.
  it('reads the transaction again for another viewer or View as session', async () => {
    const seen: string[] = [];
    let flowCalls = 0;
    let txCalls = 0;
    let transferCalls = 0;
    let tokenCalls = 0;
    const token = '0x' + '3'.repeat(40);
    server.use(
      http.get(`${API}/transactions/${hash}/transfers`, () => {
        transferCalls++;
        return HttpResponse.json({ data: [{ txHash: hash, logIndex: 0, blockNumber: 1, tokenAddress: token, from: '0x' + '1'.repeat(40), to: '0x' + '2'.repeat(40), value: '1', tokenType: 'ERC20' }], hasMore: false });
      }),
      http.get(`${API}/tokens/:addr`, ({ params }) => {
        tokenCalls++;
        return HttpResponse.json({ address: params.addr, symbol: 'T', decimals: 0 });
      }),
      http.get(`${API}/addresses/:addr/contract`, () => new HttpResponse(null, { status: 404 })),
      http.get(`${API}/transactions/${hash}`, ({ request }) => {
        txCalls++;
        seen.push(request.headers.get('X-Impersonate-Token') ?? '');
        return HttpResponse.json(makeTx(1, { hash }));
      }),
      http.get(`${API}/transactions/${hash}/flow`, () => {
        flowCalls++;
        const text = flowCalls === 1 ? 'Seen by the first viewer' : `Seen by viewer ${flowCalls}`;
        return HttpResponse.json({
          txHash: hash, status: 'success', currency: 'ETH', hasCallData: false, totalSteps: 1, truncated: false,
          summary: text, participants: [],
          steps: [{ index: 0, kind: 'value_transfer', depth: 0, from: '0x' + '1'.repeat(40), to: '0x' + '2'.repeat(40), value: '1', amount: '1', text }],
        });
      }),
      ...txEndpoints(),
    );
    viewer.did = 'did:test:admin';
    renderWithProviders(<TransactionDetail />, { path: '/tx/:hash', initialEntries: [`/tx/${hash}?tab=flow`] });
    await waitFor(() => expect(screen.getByTestId('flow-step-text')).toHaveTextContent('Seen by the first viewer'));
    await waitFor(() => expect(tokenCalls).toBe(1));
    expect(txCalls).toBe(1);
    expect(transferCalls).toBe(1);

    switchViewer({ viewAs: 'view-as-token' });
    await waitFor(() => expect(screen.getByTestId('flow-step-text')).toHaveTextContent('Seen by viewer 2'));
    expect(screen.queryByText('Seen by the first viewer')).not.toBeInTheDocument();
    expect(txCalls).toBe(2);
    expect(seen).toEqual(['', 'view-as-token']);
    // The lists and the token lookups are this viewer's too.
    await waitFor(() => expect(tokenCalls).toBe(2));
    expect(transferCalls).toBe(2);

    switchViewer({ viewAs: null, did: 'did:test:other' });
    await waitFor(() => expect(screen.getByTestId('flow-step-text')).toHaveTextContent('Seen by viewer 3'));
    expect(txCalls).toBe(3);
    await waitFor(() => expect(tokenCalls).toBe(3));
    expect(transferCalls).toBe(3);
  });

  // Until the session is known nothing is read, so a signed-in page load reads
  // each part once, as that viewer, instead of first as an anonymous one.
  it('waits for the session before reading the transaction', async () => {
    let txCalls = 0;
    let transferCalls = 0;
    server.use(
      http.get(`${API}/transactions/${hash}`, () => { txCalls++; return HttpResponse.json(makeTx(1, { hash })); }),
      http.get(`${API}/transactions/${hash}/transfers`, () => { transferCalls++; return HttpResponse.json({ data: [], hasMore: false }); }),
      ...txEndpoints(),
    );
    viewer.authLoading = true;
    mount();
    await new Promise((r) => setTimeout(r, 50));
    expect(txCalls).toBe(0);
    expect(transferCalls).toBe(0);
    expect(screen.queryByText('Transaction not found')).not.toBeInTheDocument();

    switchViewer({ authLoading: false, did: 'did:test:admin' });
    await waitFor(() => expect(screen.getByTestId('tx-status')).toBeInTheDocument());
    expect(txCalls).toBe(1);
    expect(transferCalls).toBe(1);
  });

  it('shows an error state when the flow cannot be loaded', async () => {
    // The first matching handler wins, so the failing flow goes before the defaults.
    server.use(http.get(`${API}/transactions/${hash}/flow`, () => HttpResponse.json({}, { status: 500 })), ...txEndpoints());
    mount();
    await waitFor(() => expect(screen.getByTestId('tx-status')).toBeInTheDocument());
    await userEvent.click(screen.getByTestId('tab-flow'));
    await waitFor(() => expect(screen.getByText('The flow for this transaction is not available')).toBeInTheDocument());
  });

  it('renders Logs + Trace tabs only when their data is present, and switches', async () => {
    server.use(
      ...txEndpoints({
        logs: [{ id: 1, txHash: hash, logIndex: 0, address: '0x' + '3'.repeat(40), topic0: '0x' + 'd'.repeat(64), topic1: null, topic2: null, topic3: null, data: '0x', blockNumber: 1 }],
        internal: [{ id: 1, txHash: hash, blockNumber: 1, traceAddress: '0', from: '0x' + '1'.repeat(40), to: '0x' + '2'.repeat(40), value: '0', callType: 'call' }],
      }),
    );
    mount();
    await waitFor(() => expect(screen.getByTestId('tab-logs')).toBeInTheDocument());
    expect(screen.getByTestId('tab-trace')).toBeInTheDocument();

    await userEvent.click(screen.getByTestId('tab-trace'));
    expect(screen.getByTestId('tab-trace')).toHaveAttribute('aria-selected', 'true');
    await waitFor(() => expect(screen.getAllByTestId('trace-row').length).toBeGreaterThan(0));
  });

  it('reads one page of each list on load, however long the lists are', async () => {
    const cursors: Cursors = { transfers: [], logs: [], internal: [] };
    const rows = (n: number) => Array.from({ length: n }, (_, i) => ({
      id: i, txHash: hash, logIndex: i, blockNumber: 1, traceAddress: String(i), tokenAddress: '0x' + '3'.repeat(40),
      address: '0x' + '3'.repeat(40), topic0: null, topic1: null, topic2: null, topic3: null, data: '0x',
      from: '0x' + '1'.repeat(40), to: '0x' + '2'.repeat(40), value: '0', callType: 'call', tokenType: 'ERC20',
    }));
    server.use(
      ...txEndpoints({ transfers: rows(500), logs: rows(500), internal: rows(500), cursors }),
      http.get(`${API}/tokens/:addr`, ({ params }) => HttpResponse.json({ address: params.addr, symbol: 'T', decimals: 0 })),
      http.get(`${API}/addresses/:addr/contract`, () => new HttpResponse(null, { status: 404 })),
    );
    mount();
    await waitFor(() => expect(screen.getAllByTestId('transfer-row')).toHaveLength(50));
    await waitFor(() => expect(screen.getByTestId('tab-trace')).toHaveTextContent('Internal Txns (50+)'));
    expect(screen.getByTestId('tab-logs')).toHaveTextContent('Logs (50+)');
    expect(cursors).toEqual({ transfers: [null], logs: [null], internal: [null] });
  });

  it('draws transfers a page at a time and looks up only the tokens on screen', async () => {
    const tokenOf = (i: number) => '0x' + i.toString(16).padStart(40, '0');
    const transfers = Array.from({ length: 120 }, (_, i) => ({
      txHash: hash, logIndex: i, blockNumber: 1, tokenAddress: tokenOf(i + 1),
      from: '0x' + '1'.repeat(40), to: '0x' + '2'.repeat(40), value: '1', tokenType: 'ERC20',
    }));
    const looked = new Set<string>();
    const cursors: Cursors = { transfers: [], logs: [], internal: [] };
    server.use(
      ...txEndpoints({ transfers, cursors }),
      http.get(`${API}/tokens/:addr`, ({ params }) => {
        looked.add(String(params.addr).toLowerCase());
        return HttpResponse.json({ address: params.addr, symbol: 'T', decimals: 0 });
      }),
      http.get(`${API}/addresses/:addr/contract`, () => new HttpResponse(null, { status: 404 })),
    );
    mount();
    await waitFor(() => expect(screen.getAllByTestId('transfer-row')).toHaveLength(50));
    expect(screen.getByText('(50+)')).toBeInTheDocument();
    await waitFor(() => expect(looked.size).toBe(50));
    expect(looked.has(tokenOf(51))).toBe(false);

    await userEvent.click(screen.getByTestId('transfers-show-more'));
    await waitFor(() => expect(screen.getAllByTestId('transfer-row')).toHaveLength(100));
    await userEvent.click(screen.getByTestId('transfers-show-more'));
    await waitFor(() => expect(screen.getAllByTestId('transfer-row')).toHaveLength(120));
    expect(screen.queryByTestId('transfers-show-more')).not.toBeInTheDocument();
    expect(screen.getByText('(120)')).toBeInTheDocument();
    expect(cursors.transfers).toEqual([null, '50', '100']);
  });

  const TRANSFER_TOPIC = '0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef';
  const manyLogs = (n: number, h = hash) => Array.from({ length: n }, (_, i) => ({
    id: i, txHash: h, logIndex: i, address: '0x' + '3'.repeat(40), topic0: TRANSFER_TOPIC,
    topic1: '0x' + '0'.repeat(24) + '1'.repeat(40), topic2: '0x' + '0'.repeat(24) + '2'.repeat(40), topic3: null,
    data: '0x' + '0'.repeat(63) + '1', blockNumber: 1,
  }));
  const noContract = () => http.get(`${API}/addresses/:addr/contract`, () => new HttpResponse(null, { status: 404 }));

  it('draws logs a page at a time', async () => {
    server.use(...txEndpoints({ logs: manyLogs(70) }), noContract());
    mount();
    await userEvent.click(await screen.findByTestId('tab-logs'));
    await waitFor(() => expect(screen.getAllByTestId('log-card')).toHaveLength(50));
    expect(screen.getByTestId('tab-logs')).toHaveTextContent('Logs (50+)');
    await userEvent.click(screen.getByTestId('logs-show-more'));
    await waitFor(() => expect(screen.getAllByTestId('log-card')).toHaveLength(70));
    expect(screen.queryByTestId('logs-show-more')).not.toBeInTheDocument();
    expect(screen.getByTestId('tab-logs')).toHaveTextContent('Logs (70)');
  });

  it('draws internal calls a page at a time', async () => {
    const internal = Array.from({ length: 120 }, (_, i) => ({
      id: i, txHash: hash, blockNumber: 1, traceAddress: String(i), from: '0x' + '1'.repeat(40), to: '0x' + '2'.repeat(40), value: '0', callType: 'call',
    }));
    server.use(...txEndpoints({ internal }), noContract());
    mount();
    await userEvent.click(await screen.findByTestId('tab-trace'));
    // The top-level call plus the first 50 internal calls.
    await waitFor(() => expect(screen.getAllByTestId('trace-row')).toHaveLength(51));
    expect(screen.getByText('(50+ internal calls)')).toBeInTheDocument();
    await userEvent.click(screen.getByTestId('trace-show-more'));
    await waitFor(() => expect(screen.getAllByTestId('trace-row')).toHaveLength(101));
    await userEvent.click(screen.getByTestId('trace-show-more'));
    await waitFor(() => expect(screen.getAllByTestId('trace-row')).toHaveLength(121));
    expect(screen.queryByTestId('trace-show-more')).not.toBeInTheDocument();
  });

  it('says so when the next page fails, and retries', async () => {
    let fail = true;
    const page = paged(manyLogs(70));
    server.use(
      http.get(`${API}/transactions/${hash}/logs`, (info) => {
        if (new URL(info.request.url).searchParams.get('cursor') && fail) return HttpResponse.json({}, { status: 500 });
        return page(info);
      }),
      ...txEndpoints(),
      noContract(),
    );
    mount();
    await userEvent.click(await screen.findByTestId('tab-logs'));
    await waitFor(() => expect(screen.getAllByTestId('log-card')).toHaveLength(50));
    await userEvent.click(screen.getByTestId('logs-show-more'));
    await waitFor(() => expect(screen.getByTestId('logs-show-more-error')).toBeInTheDocument());
    expect(screen.getAllByTestId('log-card')).toHaveLength(50);
    fail = false;
    await userEvent.click(screen.getByTestId('logs-show-more'));
    await waitFor(() => expect(screen.getAllByTestId('log-card')).toHaveLength(70));
    expect(screen.queryByTestId('logs-show-more-error')).not.toBeInTheDocument();
  });

  it('ends a list where the index pruned its history, and says so', async () => {
    const page = paged(manyLogs(70));
    server.use(
      http.get(`${API}/transactions/${hash}/logs`, (info) => {
        if (new URL(info.request.url).searchParams.get('cursor')) {
          return HttpResponse.json({ data: [], hasMore: false, historyPruned: true });
        }
        return page(info);
      }),
      ...txEndpoints(),
      noContract(),
    );
    mount();
    await userEvent.click(await screen.findByTestId('tab-logs'));
    await waitFor(() => expect(screen.getAllByTestId('log-card')).toHaveLength(50));
    expect(screen.queryByTestId('logs-show-more-pruned')).not.toBeInTheDocument();
    await userEvent.click(screen.getByTestId('logs-show-more'));
    await waitFor(() => expect(screen.getByTestId('logs-show-more-pruned')).toBeInTheDocument());
    expect(screen.queryByTestId('logs-show-more')).not.toBeInTheDocument();
    expect(screen.getAllByTestId('log-card')).toHaveLength(50);
  });

  it('says history was pruned when the first page of a list is empty and pruned', async () => {
    const pruned = () => HttpResponse.json({ data: [], hasMore: false, historyPruned: true });
    server.use(
      http.get(`${API}/transactions/${hash}/transfers`, pruned),
      http.get(`${API}/transactions/${hash}/logs`, pruned),
      http.get(`${API}/transactions/${hash}/internal`, pruned),
      ...txEndpoints(),
      noContract(),
    );
    mount();
    // Transfers: the row shows with the notice and no transfers.
    expect(await screen.findByTestId('transfers-show-more-pruned')).toBeInTheDocument();
    // Logs and Internal Txns: the tabs show, each with the notice and no rows.
    await userEvent.click(await screen.findByTestId('tab-logs'));
    expect(await screen.findByTestId('logs-show-more-pruned')).toBeInTheDocument();
    expect(screen.queryAllByTestId('log-card')).toHaveLength(0);
    await userEvent.click(screen.getByTestId('tab-trace'));
    expect(await screen.findByTestId('trace-show-more-pruned')).toBeInTheDocument();
  });

  it('keeps the Logs and Internal Txns tabs hidden for an empty list that was not pruned', async () => {
    server.use(...txEndpoints(), noContract());
    mount();
    await screen.findByTestId('tab-flow');
    await waitFor(() => expect(screen.getByTestId('tab-overview')).toBeInTheDocument());
    expect(screen.queryByTestId('tab-logs')).not.toBeInTheDocument();
    expect(screen.queryByTestId('tab-trace')).not.toBeInTheDocument();
    expect(screen.queryByTestId('transfers-show-more-pruned')).not.toBeInTheDocument();
  });

  describe('event-signature lookups on 4byte.directory', () => {
    // A topic0 the bundled table doesn't know, unique per test (the lookup caches by topic).
    let seq = 0;
    const unknownLog = () => {
      seq += 1;
      return { ...manyLogs(1)[0], topic0: '0x' + seq.toString(16).padStart(64, 'e') };
    };
    function fourByte(seen: string[]) {
      return http.get('https://www.4byte.directory/api/v1/event-signatures/', ({ request }) => {
        seen.push(new URL(request.url).searchParams.get('hex_signature') ?? '');
        return HttpResponse.json({ results: [] });
      });
    }

    it('looks up an unknown event in standalone mode', async () => {
      const seen: string[] = [];
      const log = unknownLog();
      server.use(fourByte(seen), ...txEndpoints({ logs: [log] }), noContract());
      mount();
      await userEvent.click(await screen.findByTestId('tab-logs'));
      await waitFor(() => expect(seen).toEqual([log.topic0]));
    });

    it('sends nothing when the image is in privacy mode', async () => {
      runtime.privacyMode = true;
      const seen: string[] = [];
      server.use(fourByte(seen), ...txEndpoints({ logs: [unknownLog()] }), noContract());
      mount();
      await userEvent.click(await screen.findByTestId('tab-logs'));
      await screen.findByTestId('log-card');
      await new Promise((r) => setTimeout(r, 50));
      expect(seen).toEqual([]);
    });

    it.each([
      ['privacy mode', { enabled: true }],
      ['no mode', {}],
    ])('sends nothing when the backend reports %s', async (_label, status) => {
      const seen: string[] = [];
      server.use(
        http.get(`${API}/auth/status`, () => HttpResponse.json({ authenticated: false, ...status })),
        http.get(`${API}/stats`, () => HttpResponse.json({})),
        fourByte(seen), ...txEndpoints({ logs: [unknownLog()] }), noContract(),
      );
      mount();
      await userEvent.click(await screen.findByTestId('tab-logs'));
      await screen.findByTestId('log-card');
      await new Promise((r) => setTimeout(r, 50));
      expect(seen).toEqual([]);
    });
  });

  it('starts the next transaction on one page again', async () => {
    const other = '0x' + 'b'.repeat(64);
    function GoToOther() {
      const navigate = useNavigate();
      return <button type="button" onClick={() => navigate(`/tx/${other}`)}>other</button>;
    }
    server.use(
      ...txEndpoints({ logs: manyLogs(120) }),
      http.get(`${API}/transactions/${other}`, () => HttpResponse.json(makeTx(2, { hash: other }))),
      http.get(`${API}/transactions/${other}/transfers`, paged([])),
      http.get(`${API}/transactions/${other}/logs`, paged(manyLogs(120, other))),
      http.get(`${API}/transactions/${other}/internal`, paged([])),
      noContract(),
    );
    renderWithProviders(<><TransactionDetail /><GoToOther /></>, { path: '/tx/:hash', initialEntries: [`/tx/${hash}`] });
    await userEvent.click(await screen.findByTestId('tab-logs'));
    await userEvent.click(await screen.findByTestId('logs-show-more'));
    await waitFor(() => expect(screen.getAllByTestId('log-card')).toHaveLength(100));

    await userEvent.click(screen.getByRole('button', { name: 'other' }));
    await waitFor(() => expect(screen.getByTestId('tab-overview')).toHaveAttribute('aria-selected', 'true'));
    await userEvent.click(await screen.findByTestId('tab-logs'));
    await waitFor(() => expect(screen.getAllByTestId('log-card')).toHaveLength(50));
  });

  it('renders the restricted interstitial on a 403', async () => {
    server.use(http.get(`${API}/transactions/${hash}`, () => HttpResponse.json({ error: 'forbidden' }, { status: 403 })));
    mount();
    await waitFor(() => expect(screen.getByTestId('restricted-state')).toBeInTheDocument());
    expect(screen.getByText('Transaction Restricted')).toBeInTheDocument();
  });

  it('renders the not-found error on a generic failure', async () => {
    server.use(http.get(`${API}/transactions/${hash}`, () => HttpResponse.json({ error: 'nope' }, { status: 404 })));
    mount();
    await waitFor(() => expect(screen.getByTestId('app-error')).toBeInTheDocument());
    expect(screen.getByText('Transaction not found')).toBeInTheDocument();
  });
});
