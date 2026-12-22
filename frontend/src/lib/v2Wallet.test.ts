import { beforeEach, describe, expect, it, vi } from 'vitest';
import { AppSession } from './v2Session';
import { ownWallets, WalletController } from './v2Wallet';

const address = '0x' + '17'.repeat(20);
const first = { protocol: 'ops-v2', authenticated: true, did: 'ops:p1:' + 'A'.repeat(43), source_profile: 'azure', session_id: '11111111-1111-1111-1111-111111111111', expires_at: 1300 };
const second = { ...first, did: 'ops:p1:' + 'B'.repeat(43), session_id: '22222222-2222-2222-2222-222222222222' };
const iso = (n: number) => new Date(n * 1000).toISOString().replace('.000Z', 'Z');
const reply = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { 'Content-Type': 'application/json' } });
const deferred = <T,>() => { let resolve!: (value: T) => void; const promise = new Promise<T>(r => { resolve = r; }); return { promise, resolve }; };
beforeEach(() => { localStorage.clear(); sessionStorage.clear(); });
async function fixture(list: () => Promise<Response> = async () => reply([{ address, verifiedAt: iso(1000), proofVersion: 2 }])) {
  let status = first;
  const calls: { path: string; method: string }[] = [];
  const transport = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = String(input);
    if (path.endsWith('/auth/status')) return reply(status);
    calls.push({ path, method: init?.method ?? 'GET' });
    if (path.endsWith('/eth/addresses') && (init?.method ?? 'GET') === 'GET') return list();
    throw Error('unexpected fixture route');
  });
  const session = new AppSession('/api', () => 1000, transport as typeof fetch); await session.check();
  const controller = new WalletController({ session });
  return { controller, session, calls, transport, switch: async () => { status = second; await session.check(true); } };
}

// Linking and unlinking are made in the OPS account page. The Explorer
// controller only reads the user's own links.
describe('native wallet list', () => {
  it('reads only the own wallet list through the captured app session', async () => {
    const f = await fixture(); await f.controller.load();
    expect(f.controller.snapshot().links[0].address).toBe(address);
    await f.controller.load();
    expect(f.calls).toEqual([{ path: '/api/eth/addresses', method: 'GET' }, { path: '/api/eth/addresses', method: 'GET' }]);
    expect(f.transport.mock.calls.filter(call => String(call[0]).includes('/eth/')).every(call => (call[1]?.headers as Headers).get('X-OPS-App-Session') === first.session_id)).toBe(true);
    for (const name of ['connect', 'select', 'sign', 'confirm', 'prepareUnlink', 'unlink']) expect(name in f.controller).toBe(false);
  });
  it('rejects V1 wrappers, inferred system proof and duplicate addresses', () => {
    const link = { address, verifiedAt: iso(1000), proofVersion: 2 };
    for (const v of [{ addresses: [link] }, [{ ...link, proofVersion: 1 }], [link, link], [{ ...link, link_type: 'user' }]]) expect(() => ownWallets(v)).toThrow();
    expect(ownWallets([link])).toEqual([link]);
  });
  it('a held list cannot publish after the account changes', async () => {
    const held = deferred<Response>(), f = await fixture(() => held.promise);
    const pending = f.controller.load(); await vi.waitFor(() => expect(f.calls).toHaveLength(1));
    await f.switch();
    held.resolve(reply([{ address, verifiedAt: iso(1000), proofVersion: 2 }])); await pending;
    expect(f.controller.snapshot().links).toEqual([]);
  });
  it('a failed read shows an error and keeps no stale list', async () => {
    let fail = false;
    const f = await fixture(async () => fail ? reply({ error: 'wallet service unavailable' }, 503) : reply([{ address, verifiedAt: iso(1000), proofVersion: 2 }]));
    await f.controller.load(); expect(f.controller.snapshot().links).toHaveLength(1);
    fail = true; await f.controller.load();
    expect(f.controller.snapshot().links).toEqual([]); expect(f.controller.snapshot().error).toBeTruthy();
  });
});

describe('one immutable AppSession wallet scope', () => {
  it('keeps exact wallet business409 and clears app409', async () => {
    let conflict = 'wallet state conflict';
    const transport = vi.fn(async (path: RequestInfo | URL) => String(path).endsWith('/auth/status') ? reply(first) : reply({ error: conflict }, 409));
    const session = new AppSession('/api', () => 1000, transport as typeof fetch); await session.check();
    const scope = session.captureOperation(); await expect(scope.request('/eth/addresses')).rejects.toMatchObject({ status: 409 }); expect(session.snapshot().identity?.activation).toBe(first.session_id);
    conflict = 'session_changed'; await expect(scope.request('/eth/addresses')).rejects.toThrow('App context changed'); expect(session.snapshot().identity).toBeNull();
    await expect(scope.request('/eth/addresses')).rejects.toThrow('App context changed'); expect(transport).toHaveBeenCalledTimes(3);
  });
  it('bounds response bytes, fails malformed409 closed and fences held body chunks', async () => {
    const held = deferred<void>(); let count = 0;
    const transport = vi.fn(async (path: RequestInfo | URL) => {
      if (String(path).endsWith('/auth/status')) return reply(first);
      count++;
      if (count === 1) return new Response(' '.repeat((1 << 20) + 1), { headers: { 'Content-Type': 'application/json' } });
      if (count === 2) return new Response(new ReadableStream({ async start(c) { c.enqueue(new TextEncoder().encode('[')); await held.promise; c.enqueue(new TextEncoder().encode(']')); c.close(); } }), { headers: { 'Content-Type': 'application/json' } });
      return new Response('broken', { status: 409 });
    });
    const session = new AppSession('/api', () => 1000, transport as typeof fetch); await session.check(); const scope = session.captureOperation();
    await expect(scope.request('/eth/addresses')).rejects.toThrow('too large');
    const pending = scope.request('/eth/addresses'); await Promise.resolve(); session.suspend(); held.resolve(); await expect(pending).rejects.toThrow('App context changed');
    const fresh = new AppSession('/api', () => 1000, transport as typeof fetch); await fresh.check(); await expect(fresh.captureOperation().request('/eth/addresses')).rejects.toThrow('App context changed'); expect(fresh.snapshot().identity).toBeNull();
  });
});
