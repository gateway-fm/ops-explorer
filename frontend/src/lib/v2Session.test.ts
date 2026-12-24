import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AppSession, parseStatus } from './v2Session';
import { clearNativeNavigation, firstPosition, savePosition } from './nativeNavigation';

const first = { protocol: 'ops-v2', authenticated: true, did: 'ops:p1:' + 'A'.repeat(43), source_profile: 'azure', session_id: '11111111-1111-1111-1111-111111111111', expires_at: 1300 };
const second = { ...first, did: 'ops:p1:' + 'B'.repeat(43), session_id: '22222222-2222-2222-2222-222222222222' };
const response = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { 'Content-Type': 'application/json' } });
const deferred = <T,>() => { let resolve!: (v: T) => void; const promise = new Promise<T>(r => { resolve = r; }); return { promise, resolve }; };
const noticeKey = 'ops-v2-app-activation';
const intentKey = 'ops-v2-app-renewal';
const notice = (activation: string | null, revision = '33333333-3333-3333-3333-333333333333') => JSON.stringify({ v: 1, revision, activation });
const event = (newValue: string | null, key: string | null = noticeKey, area: Storage = localStorage, url = window.location.href) => new StorageEvent('storage', { key, newValue, storageArea: area, url });
const freshStatus = (value = first) => vi.fn(async () => response(value));
beforeEach(() => { localStorage.clear(); sessionStorage.clear(); });
afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); document.body.replaceChildren(); });

describe('one original app activation owns private requests', () => {
  it('does not cancel a private response that was read to its end', async () => {
    const body = response({ items: [] }), source = body.body!, cancel = vi.fn(), getReader = source.getReader.bind(source);
    vi.spyOn(source, 'getReader').mockImplementation((() => { const reader = getReader(), original = reader.cancel.bind(reader); reader.cancel = (reason?: unknown) => { cancel(); return original(reason); }; return reader; }) as typeof source.getReader);
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce(body);
    const session = new AppSession('/api', () => 1000, transport as typeof fetch); await session.check();
    await expect(session.read('/v2/explorer/blocks')).resolves.toEqual({ items: [] });
    expect(cancel).not.toHaveBeenCalled();
  });
  it('lets the browser drain a copy of a private response it reads to the end', async () => {
    const body = response({ items: [] }), clone = vi.spyOn(body, 'clone');
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce(body);
    const session = new AppSession('/api', () => 1000, transport as typeof fetch); await session.check();
    await expect(session.read('/v2/explorer/blocks')).resolves.toEqual({ items: [] });
    expect(clone).toHaveBeenCalledOnce();
  });
  it('aborts a private request whose response exceeds its bound', async () => {
    let request: AbortSignal | undefined;
    const oversized = () => new Response(new ReadableStream<Uint8Array>({ start(controller) { controller.enqueue(new Uint8Array((8 << 20) + 1)); } }), { headers: { 'Content-Type': 'application/json' } });
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockImplementationOnce(async (_: string, init: RequestInit) => { request = init.signal ?? undefined; return oversized(); });
    const session = new AppSession('/api', () => 1000, transport as typeof fetch); await session.check();
    await expect(session.read('/v2/explorer/blocks')).rejects.toThrow('Private response is too large');
    expect(request?.aborted).toBe(true);
  });
  it('aborts a sign-out request whose confirmation exceeds its bound', async () => {
    let request: AbortSignal | undefined;
    const oversized = new Response(new ReadableStream<Uint8Array>({ start(controller) { controller.enqueue(new Uint8Array(1025)); } }), { headers: { 'Content-Type': 'application/json' } });
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockImplementationOnce(async (_: string, init: RequestInit) => { request = init.signal ?? undefined; return oversized; });
    const session = new AppSession('/api', () => 1000, transport as typeof fetch); await session.check();
    await expect(session.logout()).rejects.toThrow('Private response is too large');
    expect(request?.aborted).toBe(true);
  });
  it('rejects stale query results after an awaited body and explicit account adoption', async () => {
    const body = deferred<unknown>();
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce({ ok: true, status: 200, json: () => body.promise }).mockResolvedValueOnce(response({ error: 'session_changed' }, 409)).mockResolvedValueOnce(response(second));
    const session = new AppSession('/api', () => 1000, transport as typeof fetch), clear = vi.fn(); session.onClear(clear);
    await session.check(); const result = session.request('/transactions');
    await Promise.resolve(); await session.check();
    expect(session.snapshot().changed).toBe(true); expect(session.snapshot().identity).toBeNull();
    await session.check(true); expect(session.snapshot().identity?.actor).toBe(second.did);
    body.resolve({ private: 'old actor' }); await expect(result).rejects.toThrow('App context changed');
    expect(session.snapshot().identity?.actor).toBe(second.did); expect(clear).toHaveBeenCalled();
    expect((transport.mock.calls[1][1].headers as Headers).get('X-OPS-App-Session')).toBe(first.session_id);
  });
  it('does not let an older logout finally clear a newly accepted context', async () => {
    const pending = deferred<Response>();
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockReturnValueOnce(pending.promise).mockResolvedValueOnce(response(second));
    const session = new AppSession('/api', () => 1000, transport as typeof fetch); await session.check();
    const logout = session.logout();
    const newer = notice(second.session_id);
    localStorage.setItem(noticeKey, newer);
    session.notice(event(newer));
    await session.check(true);
    pending.resolve(response({ logged_out: true })); await expect(logout).rejects.toThrow('App context changed');
    expect(session.snapshot().identity?.activation).toBe(second.session_id);
  });
  it('keeps the explicit account confirmation after a failed status refresh', async () => {
    const transport = vi.fn().mockResolvedValueOnce(response(first))
      .mockResolvedValueOnce(response({}, 409)).mockRejectedValueOnce(Error('offline'))
      .mockResolvedValueOnce(response(second)).mockResolvedValueOnce(response(second));
    const session = new AppSession('/api', () => 1000, transport as typeof fetch);
    await session.check();
    await session.check();
    await session.check();
    await session.check();
    expect(session.snapshot().identity).toBeNull();
    expect(session.snapshot().changed).toBe(true);
    await session.check(true);
    expect(session.snapshot().identity?.actor).toBe(second.did);
  });
  it('starts an accepted different account on the home page in a new document', async () => {
    window.history.replaceState(null, '', '/transactions/0xabc');
    try {
      const navigate = vi.fn();
      const transport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce(response({}, 409)).mockResolvedValueOnce(response(second));
      const session = new AppSession('/api', () => 1000, transport as typeof fetch, navigate);
      await session.check(); await session.check();
      expect(session.snapshot().changed).toBe(true);
      const published: (string | undefined)[] = [];
      session.subscribe(() => { published.push(session.snapshot().identity?.actor); });
      await session.check(true);
      expect(published).not.toContain(second.did);
      expect(session.snapshot()).toMatchObject({ identity: null, loading: true, error: null });
      expect(navigate).toHaveBeenCalledExactlyOnceWith('/');
      expect(JSON.parse(localStorage.getItem(noticeKey)!).activation).toBe(second.session_id);
      await session.check(true);
      await expect(session.request('/blocks')).rejects.toThrow('Sign in required');
      expect(transport).toHaveBeenCalledTimes(3);
    } finally { window.history.replaceState(null, '', '/'); }
  });
  it('keeps a different account off the previous page after the tab fails to update its storage', async () => {
    window.history.replaceState(null, '', '/transactions/0xabc');
    const tab = sessionStorage;
    try {
      const navigate = vi.fn();
      const transport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce(response({}, 409))
        .mockResolvedValueOnce(response(second)).mockResolvedValueOnce(response(second));
      const session = new AppSession('/api', () => 1000, transport as typeof fetch, navigate);
      await session.check(); await session.check();
      vi.stubGlobal('sessionStorage', {
        getItem: (key: string) => tab.getItem(key),
        setItem: (key: string, value: string) => tab.setItem(key, value),
        removeItem: (key: string) => { if (key === intentKey) throw new DOMException('Storage is unavailable', 'SecurityError'); tab.removeItem(key); },
        clear: () => tab.clear(),
      });
      await session.check(true);
      expect(session.snapshot()).toMatchObject({ identity: null, changed: true });
      vi.stubGlobal('sessionStorage', tab);
      const published: (string | undefined)[] = [];
      session.subscribe(() => { published.push(session.snapshot().identity?.actor); });
      await session.check(true);
      expect(published).not.toContain(second.did);
      expect(navigate).toHaveBeenCalledExactlyOnceWith('/');
    } finally { vi.stubGlobal('sessionStorage', tab); window.history.replaceState(null, '', '/'); }
  });
  it('publishes an accepted different account directly on the home page', async () => {
    const navigate = vi.fn();
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce(response({}, 409)).mockResolvedValueOnce(response(second));
    const session = new AppSession('/api', () => 1000, transport as typeof fetch, navigate);
    await session.check(); await session.check(); await session.check(true);
    expect(session.snapshot().identity?.actor).toBe(second.did);
    expect(navigate).not.toHaveBeenCalled();
  });
  it('keeps sign-out in control while a passive check runs', async () => {
    const pending = deferred<Response>();
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockReturnValueOnce(pending.promise);
    const session = new AppSession('/api', () => 1000, transport as typeof fetch);
    await session.check();
    session.onClear(() => { void session.check(); });
    const logout = session.logout();
    expect(session.snapshot().identity).toBeNull();
    await session.check();
    expect(transport).toHaveBeenCalledTimes(2);
    pending.resolve(response({ logged_out: true }));
    await logout;
    expect(JSON.parse(localStorage.getItem(noticeKey)!).activation).toBeNull();
  });
  it('clears every original token activation, including same-actor renewal, and suspends permanently', async () => {
    const next = { ...first, session_id: second.session_id };
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce(response({}, 409)).mockResolvedValueOnce(response(next));
    const session = new AppSession('/api', () => 1000, transport as typeof fetch), clear = vi.fn(); session.onClear(clear);
    await session.check(); await session.check(); await session.check(true); expect(clear).toHaveBeenCalledTimes(3);
    session.suspend(); expect(session.snapshot().identity).toBeNull(); await session.check(true);
    expect(transport).toHaveBeenCalledTimes(3); await expect(session.request('/blocks')).rejects.toThrow('Sign in required');
  });
  it('rejects wrong protocols, expired values, extra identity on false and malformed session IDs', () => {
    for (const bad of [{ ...first, protocol: 'v1' }, { ...first, expires_at: 1000 }, { ...first, expires_at: 1601 }, { protocol: 'ops-v2', authenticated: false, did: first.did }, { ...first, session_id: 'not-a-session' }]) expect(() => parseStatus(bad, 1000)).toThrow();
    expect(parseStatus(first, 1000)?.actor).toBe(first.did);
    expect(parseStatus({ ...first, expires_at: 1600 }, 1000)?.expires).toBe(1600);
  });
});

describe('single opaque cross-document activation notice', () => {
  it('clears displayed A/cache/request epoch when B is accepted without focus, and never adopts B', async () => {
    const held = deferred<unknown>(), node = document.createElement('p'); document.body.append(node);
    const aTransport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce({ ok: true, status: 200, json: () => held.promise });
    const a = new AppSession('/api', () => 1000, aTransport as typeof fetch), b = new AppSession('/api', () => 1000, freshStatus(second) as typeof fetch);
    const cache = new Map([['private-A', 'value']]); a.onClear(() => cache.clear()); a.subscribe(() => { node.textContent = a.snapshot().identity?.actor ?? ''; });
    await a.check(); cache.set('private-A', 'value'); const pending = a.request('/private'); await Promise.resolve();
    await b.check(); const bNotice = localStorage.getItem(noticeKey)!;
    a.notice(event(bNotice)); expect(node.textContent).toBe(''); expect(cache.size).toBe(0); expect(a.snapshot().changed).toBe(true);
    expect((aTransport.mock.calls[1][1] as RequestInit).signal?.aborted).toBe(true);
    held.resolve({ private: 'A' }); await expect(pending).rejects.toThrow('App context changed'); expect(a.snapshot().identity).toBeNull();
    expect(b.snapshot().identity?.actor).toBe(second.did); expect(localStorage.getItem(noticeKey)).toBe(bNotice);
  });
  it.each(['response', 'body'])('fences held status %s before it can overwrite B notice or publish A', async where => {
    const heldResponse = deferred<Response>(), heldBody = deferred<unknown>();
    const transport = vi.fn().mockResolvedValueOnce(response(first));
    if (where === 'response') transport.mockReturnValueOnce(heldResponse.promise);
    else transport.mockResolvedValueOnce({ ok: true, status: 200, json: () => heldBody.promise });
    const a = new AppSession('/api', () => 1000, transport as typeof fetch); await a.check(); const pending = a.check(); await Promise.resolve();
    const b = new AppSession('/api', () => 1000, freshStatus(second) as typeof fetch); await b.check(); const current = localStorage.getItem(noticeKey);
    if (where === 'response') heldResponse.resolve(response(first)); else heldBody.resolve(first);
    await pending; expect(a.snapshot().identity).toBeNull(); expect(a.snapshot().changed).toBe(true); expect(localStorage.getItem(noticeKey)).toBe(current);
  });
  it.each(['response', 'body'])('fences a held private %s even before its queued storage event arrives', async where => {
    const heldResponse = deferred<Response>(), heldBody = deferred<unknown>(), transport = vi.fn().mockResolvedValueOnce(response(first));
    if (where === 'response') transport.mockReturnValueOnce(heldResponse.promise); else transport.mockResolvedValueOnce({ ok: true, status: 200, json: () => heldBody.promise });
    const a = new AppSession('/api', () => 1000, transport as typeof fetch); await a.check(); const pending = a.request('/private'); await Promise.resolve();
    const b = new AppSession('/api', () => 1000, freshStatus(second) as typeof fetch); await b.check(); const current = localStorage.getItem(noticeKey);
    if (where === 'response') heldResponse.resolve(response({ private: 'A' })); else heldBody.resolve({ private: 'A' });
    await expect(pending).rejects.toThrow('App context changed'); expect(a.snapshot().identity).toBeNull(); expect(localStorage.getItem(noticeKey)).toBe(current);
  });
  it('completes a logout while a status check of the same activation runs', async () => {
    const pending = deferred<Response>();
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockReturnValueOnce(pending.promise).mockResolvedValueOnce(response(first));
    const session = new AppSession('/api', () => 1000, transport as typeof fetch), clear = vi.fn(); session.onClear(clear);
    await session.check();
    const logout = session.logout(); await session.check();
    pending.resolve(response({ logged_out: true })); await logout;
    expect(session.snapshot().identity).toBeNull(); expect(clear).toHaveBeenCalled();
    expect(JSON.parse(localStorage.getItem(noticeKey) ?? 'null')?.activation).toBeNull();
  });
  it('does not let held successful logout remove B notice or a newer tab intent', async () => {
    const held = deferred<Response>(), transport = vi.fn().mockResolvedValueOnce(response(first)).mockReturnValueOnce(held.promise);
    const a = new AppSession('/api', () => 1000, transport as typeof fetch); await a.check(); const pending = a.logout(); await Promise.resolve();
    const b = new AppSession('/api', () => 1000, freshStatus(second) as typeof fetch); await b.check(); const current = localStorage.getItem(noticeKey);
    sessionStorage.setItem(intentKey, 'newer-tab-intent'); held.resolve(response({ logged_out: true })); await expect(pending).rejects.toThrow('App context changed');
    expect(localStorage.getItem(noticeKey)).toBe(current); expect(sessionStorage.getItem(intentKey)).toBe('newer-tab-intent'); expect(b.snapshot().identity?.actor).toBe(second.did);
  });
  it('fences held login JSON before an old renewal intent or navigation can publish', async () => {
    const held = deferred<unknown>(), transport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce({ ok: true, status: 200, json: () => held.promise });
    const a = new AppSession('/api', () => 1000, transport as typeof fetch); await a.check(); const pending = a.login('/', true); await Promise.resolve();
    const b = new AppSession('/api', () => 1000, freshStatus(second) as typeof fetch); await b.check(); const current = localStorage.getItem(noticeKey);
    sessionStorage.setItem(intentKey, 'newer-tab-intent'); held.resolve({ authorizationUrl: 'https://ops.test/api/v2/sso/authorize' }); await pending;
    expect(localStorage.getItem(noticeKey)).toBe(current); expect(sessionStorage.getItem(intentKey)).toBe('newer-tab-intent'); expect(a.snapshot().identity).toBeNull();
  });
  it('checks synchronous clear callbacks before a notice write or identity publication', async () => {
    const current = notice(second.session_id); let once = false;
    const a = new AppSession('/api', () => 1000, freshStatus() as typeof fetch);
    a.onClear(() => { if (!once) { once = true; localStorage.setItem(noticeKey, current); } });
    await a.check(); expect(a.snapshot().identity).toBeNull(); expect(a.snapshot().changed).toBe(true); expect(localStorage.getItem(noticeKey)).toBe(current);
  });
  it('rereads current storage but conservatively invalidates on queued foreign events', async () => {
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce(response(second)), a = new AppSession('/api', () => 1000, transport as typeof fetch);
    const clear = vi.fn(); a.onClear(clear); await a.check(); const old = localStorage.getItem(noticeKey);
    const b = new AppSession('/api', () => 1000, freshStatus(second) as typeof fetch); await b.check(); const current = localStorage.getItem(noticeKey);
    a.notice(event(old)); expect(a.snapshot().identity).toBeNull(); await a.check(true); expect(a.snapshot().identity?.actor).toBe(second.did);
    const count = clear.mock.calls.length; a.notice(event(old)); expect(clear).toHaveBeenCalledTimes(count + 1); expect(a.snapshot().identity).toBeNull(); expect(a.snapshot().changed).toBe(true); expect(localStorage.getItem(noticeKey)).toBe(current);
    expect(transport).toHaveBeenCalledTimes(2);
  });
  it('does not lose a queued competing event when its own final write overwrites that change', async () => {
    const original = localStorage, rawB = notice(second.session_id); let interleaved = false;
    const boundary = { getItem: original.getItem.bind(original), setItem: (key: string, value: string) => { if (key === noticeKey && !interleaved) { original.setItem(key, rawB); interleaved = true; } original.setItem(key, value); } };
    vi.stubGlobal('localStorage', boundary);
    const transport = freshStatus(), a = new AppSession('/api', () => 1000, transport as typeof fetch); await a.check();
    expect(interleaved).toBe(true); expect(a.snapshot().identity?.actor).toBe(first.did); const own = original.getItem(noticeKey); expect(JSON.parse(own!).activation).toBe(first.session_id);
    // Deliver the complete foreign native-event shape after both atomic writes.
    // The current key is A, but the queued B change must still invalidate A.
    a.notice({ key: noticeKey, storageArea: boundary, url: window.location.href, oldValue: null, newValue: rawB } as unknown as StorageEvent);
    expect(a.snapshot().identity).toBeNull(); expect(a.snapshot().changed).toBe(true); expect(original.getItem(noticeKey)).toBe(own); expect(transport).toHaveBeenCalledTimes(1);
  });
  it('emits no loop for same-activation status and only a known logout emits null', async () => {
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce(response(first)).mockResolvedValueOnce(response({ logged_out: true })), a = new AppSession('/api', () => 1000, transport as typeof fetch);
    await a.check(); const original = localStorage.getItem(noticeKey); await a.check(); expect(localStorage.getItem(noticeKey)).toBe(original);
    await a.logout(); const raw = localStorage.getItem(noticeKey)!; const marker = JSON.parse(raw); expect(marker.activation).toBeNull(); expect(marker.revision).not.toBe(JSON.parse(original!).revision);
    expect(Object.keys(marker)).toEqual(['v', 'revision', 'activation']); expect(new TextEncoder().encode(raw).length).toBeLessThanOrEqual(256); expect(raw).not.toContain('ops:p1:'); expect(a.snapshot().identity).toBeNull();
  });
  it.each(['unknown', 'malformed'])('does not broadcast a %s logout result', async kind => {
    const transport = vi.fn().mockResolvedValueOnce(response(first)); if (kind === 'unknown') transport.mockRejectedValueOnce(Error('network result unknown')); else transport.mockResolvedValueOnce(response({ logged_out: false }));
    const a = new AppSession('/api', () => 1000, transport as typeof fetch); await a.check(); const original = localStorage.getItem(noticeKey); await expect(a.logout()).rejects.toThrow();
    expect(localStorage.getItem(noticeKey)).toBe(original); expect(a.snapshot().identity).toBeNull();
  });
  it.each(['expiry', 'pagehide', 'dispose'])('does not broadcast local %s', async kind => {
    let now = 1000; const a = new AppSession('/api', () => now, freshStatus() as typeof fetch); await a.check(); const original = localStorage.getItem(noticeKey);
    if (kind === 'expiry') { now = 1300; a.expire(); } else if (kind === 'pagehide') a.suspend(); else a.discard();
    expect(a.snapshot().identity).toBeNull(); expect(localStorage.getItem(noticeKey)).toBe(original);
  });
  it('ignores foreign origin/key/storage area and only invalidates on actual change/removal', async () => {
    const a = new AppSession('/api', () => 1000, freshStatus() as typeof fetch); await a.check(); const newer = notice(second.session_id); localStorage.setItem(noticeKey, newer);
    a.notice(event(newer, noticeKey, sessionStorage)); a.notice(event(newer, 'another-key')); a.notice(event(newer, noticeKey, localStorage, 'https://other.test/'));
    expect(a.snapshot().identity?.actor).toBe(first.did); a.notice(event(newer)); expect(a.snapshot().identity).toBeNull();
    localStorage.removeItem(noticeKey); a.notice(event(null)); expect(a.snapshot().changed).toBe(true);
  });
  it('does not authenticate from a forged opaque notice', async () => {
    localStorage.setItem(noticeKey, notice(second.session_id)); const transport = vi.fn(async () => response({ protocol: 'ops-v2', authenticated: false }));
    const a = new AppSession('/api', () => 1000, transport as typeof fetch); await a.check(); expect(a.snapshot().identity).toBeNull(); await expect(a.request('/private')).rejects.toThrow('Sign in required'); expect(transport).toHaveBeenCalledTimes(1);
  });
  it.each(['duplicate', 'extra', 'oversized', 'zero', 'bad-json'])('fails closed for %s marker', async kind => {
    let raw = notice(first.session_id); if (kind === 'duplicate') raw = raw.replace('"v":1', '"v":1,"v":1'); if (kind === 'extra') raw = raw.replace('"v":1', '"v":1,"actor":"forbidden"'); if (kind === 'oversized') raw = 'x'.repeat(257); if (kind === 'zero') raw = notice('00000000-0000-0000-0000-000000000000'); if (kind === 'bad-json') raw = '{';
    localStorage.setItem(noticeKey, raw); const transport = freshStatus(), a = new AppSession('/api', () => 1000, transport as typeof fetch); await a.check(); expect(transport).not.toHaveBeenCalled(); expect(a.snapshot().identity).toBeNull(); expect(a.snapshot().error).toContain('Shared app state'); expect(localStorage.getItem(noticeKey)).toBe(raw);
  });
  it('fails locally for unavailable reads and quota-failed writes, then requires verified recovery', async () => {
    const transport = freshStatus(), a = new AppSession('/api', () => 1000, transport as typeof fetch), original = localStorage;
    // Happy DOM binds methods onto its Storage instance; prototype spies do
    // not exercise the actual caller. Replace only this browser API boundary.
    vi.stubGlobal('localStorage', { getItem: () => { throw Error('blocked'); } });
    await a.check(); expect(a.snapshot().identity).toBeNull(); expect(transport).not.toHaveBeenCalled();
    vi.stubGlobal('localStorage', { getItem: original.getItem.bind(original), setItem: () => { throw Error('quota'); } }); await a.check(true); expect(a.snapshot().identity).toBeNull(); expect(a.snapshot().error).toContain('Shared app state'); vi.stubGlobal('localStorage', original);
    await a.check(true); expect(a.snapshot().identity?.actor).toBe(first.did);
  });
});


it('marks the original expired identity for the signed-out presentation without retaining identity data', async () => {
  let now = 1000;
  const session = new AppSession('/api', () => now, freshStatus() as typeof fetch);
  await session.check(); expect(session.snapshot().reason).toBeUndefined();
  now = 1300; session.expire();
  expect(session.snapshot()).toEqual({identity:null,loading:false,changed:false,error:null,reason:'expired'});
});

describe('per-viewer browser state ends with the viewer', () => {
  const navigationKey = 'native-explorer-navigation-v1';
  const ownerOf = (status: typeof first) => JSON.stringify([status.did, status.source_profile, status.session_id, window.location.origin, '/api', '', '/transactions', 25, '']);
  const save = (status: typeof first) => { const p = firstPosition(ownerOf(status), Math.floor(Date.now() / 1000) + 300); savePosition(p); return p; };
  const intent = () => JSON.stringify({ v: 1, actor: first.did, profile: first.source_profile, prior: first.session_id, returnPath: '/', expiresAt: 1200 });
  beforeEach(() => { clearNativeNavigation(); window.history.replaceState(null, ''); });
  it('removes saved positions, the renewal intent and history positions on logout', async () => {
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce(response({ logged_out: true }));
    const session = new AppSession('/api', () => 1000, transport as typeof fetch); await session.check();
    const p = save(first); sessionStorage.setItem(intentKey, intent());
    window.history.replaceState({ usr: { nativePages: [p.id] }, key: 'k', idx: 0 }, '');
    await session.logout();
    expect(sessionStorage.getItem(navigationKey)).toBeNull(); expect(sessionStorage.getItem(intentKey)).toBeNull();
    expect(window.history.state.usr).toEqual({});
  });
  it('removes saved positions when another tab changes the account', async () => {
    const session = new AppSession('/api', () => 1000, freshStatus() as typeof fetch); await session.check();
    save(first); localStorage.setItem(noticeKey, notice(second.session_id, '44444444-4444-4444-4444-444444444444'));
    session.notice(event(localStorage.getItem(noticeKey)));
    expect(session.snapshot().changed).toBe(true); expect(sessionStorage.getItem(navigationKey)).toBeNull();
  });
  it('removes saved positions when the identity expires or OPS reports no session', async () => {
    let now = 1000;
    const transport = vi.fn().mockResolvedValueOnce(response(first)).mockResolvedValueOnce(response(first)).mockResolvedValueOnce(response({ protocol: 'ops-v2', authenticated: false }));
    const session = new AppSession('/api', () => now, transport as typeof fetch); await session.check();
    save(first); now = 1300; session.expire(); expect(sessionStorage.getItem(navigationKey)).toBeNull();
    now = 1000; await session.check(); save(first); await session.check(true); expect(sessionStorage.getItem(navigationKey)).toBeNull();
  });
  it('keeps only the verified viewer positions when a document starts', async () => {
    const own = save(first); save(second);
    const session = new AppSession('/api', () => 1000, freshStatus() as typeof fetch); await session.check();
    expect(session.snapshot().identity?.actor).toBe(first.did);
    expect(JSON.parse(sessionStorage.getItem(navigationKey)!)).toEqual([own]);
  });
  it('keeps positions and a pending renewal when the page is hidden or unmounted', async () => {
    const session = new AppSession('/api', () => 1000, freshStatus() as typeof fetch); await session.check();
    const own = save(first); sessionStorage.setItem(intentKey, intent());
    session.discard(); session.suspend();
    expect(JSON.parse(sessionStorage.getItem(navigationKey)!)).toEqual([own]); expect(sessionStorage.getItem(intentKey)).toBe(intent());
  });
});

describe('browser allowlists match the routes the Explorer serves', () => {
  it('allows only listing own wallets and reading open disclosure cases', async () => {
    const transport = freshStatus();
    const session = new AppSession('/api', () => 1000, transport as typeof fetch); await session.check();
    const scope = session.captureOperation(), id = '55555555-5555-5555-5555-555555555555';
    for (const path of ['/eth/link/challenge', '/eth/link/verify', '/eth/addresses/0x' + 'a'.repeat(40)]) await expect(scope.request(path)).rejects.toThrow('Invalid wallet endpoint');
    await expect(scope.request('/eth/addresses', { method: 'POST', body: '{}' })).rejects.toThrow('Invalid wallet endpoint');
    await expect(session.disclosure('/disclosure/cases', { method: 'POST', body: '{}' })).rejects.toThrow('Invalid disclosure');
    await expect(session.disclosure('/disclosure/cases/' + id + '/revoke', { method: 'POST', body: '{}' })).rejects.toThrow('Invalid disclosure');
    expect(transport).toHaveBeenCalledTimes(1);
  });
});
