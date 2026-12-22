import { getConfig } from './runtimeConfig';
import { forgetNativeNavigation, retainNativeNavigation } from './nativeNavigation';

export const isV2 = () => import.meta.env.VITE_AUTH_PROTOCOL === 'ops-v2' || getConfig('VITE_AUTH_PROTOCOL') === 'ops-v2';
export interface AppIdentity { actor: string; profile: string; activation: string; expires: number }
export interface OwnGroup { id:string; name:string; slug:string }
export interface OwnOrganization { id:string; slug:string; name:string; isOrgAdmin:boolean; isOrgReadonlyAdmin:boolean; groups?:OwnGroup[]; groupCount?:number; groupsTruncated?:boolean }
export interface OwnSelf { actorId:string; principalKind:string; sourceProfile:string; sourceProfileDigest:string; expiresAt:number; organizations:OwnOrganization[] }
export interface NativeRPCRequest { jsonrpc:'2.0'; id:string|number; method:string; params:unknown[] }
export interface NativeRPCResponse { jsonrpc:'2.0'; id:string|number; result?:unknown; error?:{code:number;message:string;data?:unknown} }
export interface SessionState { identity: AppIdentity | null; loading: boolean; changed: boolean; error: string | null; reason?: 'expired' }
export interface AppOperation {
  readonly identity: Readonly<AppIdentity>;
  readonly signal: AbortSignal;
  check(): void;
  request<T>(endpoint: string, options?: RequestInit): Promise<T>;
  self(): Promise<OwnSelf>;
  rpc(organization: string, request: NativeRPCRequest): Promise<NativeRPCResponse>;
  dispose(): void;
}
export class WalletHTTPError extends Error {
  readonly status: number;
  constructor(status: number) { super(status === 409 ? 'Wallet state conflict. The challenge may be expired or used, or this link may be revoked.' : `Wallet request failed (${status}). Refresh links before trying another action.`); this.status = status; }
}
export class ReadHTTPError extends Error {
  readonly status: number;
  readonly code: string;
  constructor(status: number, code: string) { super(code === 'invalid_request' ? 'Check the request filters and values, then try again.' : code === 'history_pruned' ? 'Older history has been pruned. Start from the first page or choose a newer range.' : code === 'cursor_stale' ? 'The page belongs to an older session or data revision. Start again from the first page.' : code === 'too_broad' ? 'This request is too broad. Narrow the filters and try again.' : code === 'denied' ? 'Your current permissions do not allow this read.' : code === 'not_found' ? 'This record is unavailable.' : 'Private data is temporarily unavailable.'); this.status = status; this.code = code; }
}
export class DisclosureHTTPError extends Error {
  readonly status: number;
  readonly conflict: boolean;
  constructor(status: number) { super(status === 409 ? 'The case or its data source changed. Reload the case before reading again.' : status === 404 ? 'The disclosure case is unavailable.' : status === 422 ? 'This protected data scope is unavailable. Narrow the request.' : status === 400 ? 'The disclosure request is invalid.' : 'The disclosure service is temporarily unavailable.'); this.status = status; this.conflict = status === 409; }
}
function disclosureEndpoint(endpoint: string, method: string): boolean {
  // eslint-disable-next-line no-control-regex -- rejects control characters in untrusted input
  if (method !== 'GET' && method !== 'POST' || !endpoint.startsWith('/') || endpoint.startsWith('//') || endpoint.length > 17000 || /[\\#\u0000-\u0020\u007f]/.test(endpoint)) return false;
  const [path, raw = '', extra] = endpoint.split('?'); if (extra !== undefined || path.includes('%') || /%(?![0-9a-fA-F]{2})/.test(raw)) return false;
  const parts = path.slice(1).split('/'), query = new URLSearchParams(raw);
  let allowed: string[] = [], maxCursor = 8192, valid = false;
  const alias = (v: string) => /^da1\.[A-Za-z0-9_-]{1,64}\.[A-Za-z0-9_-]{21}[AQgw]$/.test(v);
  if (parts[0] === 'disclosure' && parts[1] === 'cases') {
    // The Explorer lists, opens and reads cases. Creating and revoking them
    // are OPS actions the Explorer's read token cannot make.
    if (parts.length === 2) { valid = method === 'GET'; allowed = ['role', 'organizationId', 'limit', 'cursor']; }
    else if (validUUID(parts[2])) {
      if (parts.length === 3) valid = method === 'GET';
      if (parts.length === 4 && parts[3] === 'audit') { valid = method === 'GET'; allowed = ['limit', 'cursor']; }
      if (parts.length === 4 && parts[3] === 'read') valid = method === 'POST';
    }
  } else if (parts.length === 1 && parts[0] === 'viewable-addresses') { valid = method === 'GET'; allowed = ['limit', 'cursor']; }
  else if (parts[0] === 'grant' && validUUID(parts[1]) && method === 'GET') {
    maxCursor = 2048;
    if (parts.length === 3 && parts[2] === 'activity') { valid = true; allowed = ['limit', 'cursor']; }
    if (parts.length === 4 && parts[2] === 'resolve' && alias(parts[3])) valid = true;
    if (parts.length >= 4 && alias(parts[2]) && parts[3] === 'transactions') {
      if (parts.length === 4) { valid = true; allowed = ['limit', 'cursor']; }
      if (parts.length === 5 && /^0x[0-9a-f]{64}$/.test(parts[4])) valid = true;
    }
  }
  if (!valid || method === 'POST' && raw !== '') return false;
  for (const [key, value] of query) {
    if (!allowed.includes(key) || query.getAll(key).length !== 1 || !value) return false;
    if (key === 'limit' && (!/^[1-9][0-9]{0,2}$/.test(value) || Number(value) > 100)) return false;
    if (key === 'cursor' && (value.length > maxCursor || /[^\x21-\x7e]/.test(value))) return false;
    if (key === 'role' && value !== 'recipient' && value !== 'data-org-admin') return false;
    if (key === 'organizationId' && !validUUID(value)) return false;
  }
  if (query.has('organizationId') && query.get('role') !== 'data-org-admin' || query.get('role') === 'data-org-admin' && !query.has('organizationId')) return false;
  return true;
}
function readFailure(raw: string): string | null {
  try { const v: unknown = JSON.parse(raw); if (!v || typeof v !== 'object' || Array.isArray(v) || Object.keys(v).join() !== 'error') return null; const e = (v as { error: unknown }).error; if (!e || typeof e !== 'object' || Array.isArray(e) || Object.keys(e).join() !== 'code') return null; const code = (e as { code: unknown }).code; return typeof code === 'string' && ['invalid_request', 'unauthenticated', 'denied', 'not_found', 'cursor_stale', 'history_pruned', 'too_broad', 'unavailable'].includes(code) ? code : null; } catch { return null; }
}
// The Explorer only lists the user's own wallets. Linking and unlinking are
// account changes made in the OPS account page.
const walletEndpoint = (path: string, method = 'GET') => path === '/eth/addresses' && method === 'GET';
async function boundedBody(response: Response, max: number, check: () => void): Promise<string> {
  if (!response.body || response.redirected || !/^application\/json(?:;\s*charset=utf-8)?$/i.test(response.headers.get('Content-Type') ?? '')) throw Error('Invalid private response');
  const reader = response.body.getReader(), decoder = new TextDecoder('utf-8', { fatal: true });
  let raw = '', size = 0, ended = false;
  try {
    for (;;) {
      const next = await reader.read(); ended = next.done; check();
      if (next.done) break;
      size += next.value.byteLength; if (size > max) throw Error('Private response is too large');
      raw += decoder.decode(next.value, { stream: true });
    }
    raw += decoder.decode(); check(); return raw;
  } finally {
    // Cancel only a body left unread. A body read to its end completes on its
    // own; cancelling it races the browser's completion and the request is
    // then reported as aborted.
    if (!ended) void reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}
interface Status { protocol: 'ops-v2'; authenticated: boolean; did?: string; source_profile?: string; session_id?: string; expires_at?: number }
interface Intent { v: 1; actor: string; profile: string; prior: string; returnPath: string; expiresAt: number }
const intentKey = 'ops-v2-app-renewal';
const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const actor = /^ops:p1:[A-Za-z0-9_-]{43}$/;
const exactKeys = (value: object, allowed: string[]) => Object.keys(value).every(key => allowed.includes(key));
const noticeKey = 'ops-v2-app-activation';
interface ActivationNotice { v: 1; revision: string; activation: string | null }
interface NoticeSnapshot { raw: string | null; value: ActivationNotice | null }
// `operation` orders sign-in and sign-out; `status` orders status checks
// among themselves, so a check never takes ownership from a sign-in or sign-out.
interface Owner { epoch: number; operation: number; status?: number }
const validUUID = (value: unknown): value is string => typeof value === 'string' && uuid.test(value) && value !== '00000000-0000-0000-0000-000000000000';
function readNotice(): NoticeSnapshot {
  const raw = localStorage.getItem(noticeKey);
  if (raw === null) return { raw, value: null };
  if (raw.length > 256) throw Error('Invalid activation notice');
  const value: unknown = JSON.parse(raw);
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw Error('Invalid activation notice');
  const v = value as ActivationNotice;
  if (!exactKeys(v, ['v', 'revision', 'activation']) || Object.keys(v).length !== 3 || v.v !== 1 || !validUUID(v.revision) || v.activation !== null && !validUUID(v.activation) || JSON.stringify({ v: 1, revision: v.revision, activation: v.activation }) !== raw) throw Error('Invalid activation notice');
  return { raw, value: v };
}
export function parseStatus(value: unknown, now: number): AppIdentity | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw Error('Invalid app status');
  const v = value as Status;
  if (v.protocol !== 'ops-v2' || typeof v.authenticated !== 'boolean') throw Error('Wrong app protocol');
  if (!v.authenticated) {
    if (!exactKeys(v, ['protocol', 'authenticated'])) throw Error('Invalid app status');
    return null;
  }
  if (!exactKeys(v, ['protocol', 'authenticated', 'did', 'source_profile', 'session_id', 'expires_at']) || typeof v.did !== 'string' || !actor.test(v.did) || typeof v.source_profile !== 'string' || !/^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(v.source_profile) || typeof v.session_id !== 'string' || !uuid.test(v.session_id) || v.session_id === '00000000-0000-0000-0000-000000000000' || !Number.isSafeInteger(v.expires_at) || v.expires_at! <= now || v.expires_at! > now + 600) throw Error('Invalid app status');
  return { actor: v.did, profile: v.source_profile, activation: v.session_id, expires: v.expires_at! };
}
export function localReturn(raw: string): boolean {
  // eslint-disable-next-line no-control-regex -- rejects control characters in untrusted input
  if (!raw.startsWith('/') || raw.startsWith('//') || raw.includes('\\') || new TextEncoder().encode(raw).length > 1024 || /[\u0000-\u001f\u007f]/.test(raw)) return false;
  try { const u = new URL(raw, window.location.origin); return u.origin === window.location.origin && !u.hash && u.pathname === raw.split('?')[0]; } catch { return false; }
}

function appHome(): string {
  return getConfig('VITE_BASE_PATH') || '/';
}

function atHome(): boolean {
  return window.location.pathname + window.location.search + window.location.hash === appHome();
}

// Sign-out leaves the private page in this document; no identity is published
// after it. An account change instead loads home as a new document (check).
function leavePrivateRoute(): boolean {
  const home = appHome();
  if (atHome()) return true;
  if (!localReturn(home)) return false;
  try {
    const previous = window.history.state;
    const state = { key: previous?.key, idx: previous?.idx, usr: null };
    window.history.replaceState(state, '', home);
    window.dispatchEvent(new PopStateEvent('popstate', { state }));
    return true;
  } catch { return false; }
}

// The single tab context owns every private request. These are opaque app
// activation identifiers, never access tokens, refresh tokens or OAuth state.
export class AppSession {
  private state: SessionState = { identity: null, loading: true, changed: false, error: null };
  private epoch = 0;
  private operation = 0;
  private status = 0;
  private live = true;
  private loggingOut: Owner | null = null;
  private listeners = new Set<() => void>();
  private requests = new Set<AbortController>();
  private scopes = new Set<AbortController>();
  private clearPrivate = () => {};
  private base: string;
  private now: () => number;
  private transport: typeof fetch;
  private navigate: (path: string) => void;
  private renewalAttempted: string | null = null;
  private observedNotice: string | null | undefined;
  constructor(base = getConfig('VITE_API_URL', '/api'), now = () => Math.floor(Date.now() / 1000), transport: typeof fetch = globalThis.fetch.bind(globalThis), navigate = (path: string) => window.location.replace(path)) { this.base = base; this.now = now; this.transport = transport; this.navigate = navigate; }
  snapshot = () => this.state;
  subscribe = (f: () => void) => { this.listeners.add(f); return () => { this.listeners.delete(f); }; };
  onClear(f: () => void) { this.clearPrivate = f; }
  private publish(next: SessionState) { this.state = next; this.listeners.forEach(f => f()); }
  // `viewer` decides the tab's per-viewer browser state (saved page positions
  // and this context's pending renewal): sign-out, an account change and an
  // ended session forget the cleared viewer's state; hiding or unmounting the
  // page and a transient failure keep it for this tab's next document; a
  // starting document keeps only its own. State of a newer context is never
  // removed here.
  private clear(changed = this.state.changed, error: string | null = null, reason?: 'expired', viewer: 'forget' | 'keep' | AppIdentity = 'forget', logout = false) {
    const previous = this.state.identity;
    ++this.epoch; ++this.operation;
    // Capture before abort/subscription/query callbacks can start another owner.
    const owner = { epoch: this.epoch, operation: this.operation };
    if (logout) this.loggingOut = owner;
    for (const request of this.requests) request.abort(); this.requests.clear();
    this.retireScopes();
    // Unmount first, then clear data/cursors before a new identity is published.
    this.publish({ identity: null, loading: logout, changed, error, ...(reason ? {reason} : {}) });
    this.clearPrivate();
    if (viewer === 'forget') {
      forgetNativeNavigation(previous);
      if (previous) {
        try {
          const raw = sessionStorage.getItem(intentKey), pending: unknown = raw && raw.length <= 4096 ? JSON.parse(raw) : null;
          if (pending && typeof pending === 'object' && (pending as { prior?: unknown }).prior === previous.activation) sessionStorage.removeItem(intentKey);
        } catch { /* unavailable storage or another context's value */ }
      }
    } else if (viewer !== 'keep') retainNativeNavigation(viewer);
    return owner;
  }
  private retireScopes() { for (const scope of this.scopes) scope.abort(); this.scopes.clear(); }
  captureOperation(): AppOperation {
    const identity = this.state.identity, owner = { epoch: this.epoch, operation: this.operation };
    const notice = this.captureNotice();
    const abort = new AbortController();
    const check = () => {
      if (!identity || !notice || abort.signal.aborted || !this.fence(owner, notice, identity.activation, false) || identity.expires <= this.now()) throw Error('App context changed');
    };
    check(); this.scopes.add(abort);
    return Object.freeze({
      identity: Object.freeze({ ...identity! }), signal: abort.signal, check,
      request: async <T,>(endpoint: string, options: RequestInit = {}) => {
        check();
        if (!walletEndpoint(endpoint, (options.method ?? 'GET').toUpperCase())) throw Error('Invalid wallet endpoint');
        return this.scopedRequest<T>(endpoint, { ...options, signal: AbortSignal.any([abort.signal, ...(options.signal ? [options.signal] : [])]) }, check, 1 << 20);
      },
      self: async () => {
        check();
        const raw = await this.scopedRequest<unknown>('/v2/self', {method:'GET',signal:AbortSignal.any([abort.signal,AbortSignal.timeout(25000)])},check,512<<10,'native');
        check();
        if (!raw || typeof raw!=='object' || Array.isArray(raw)) throw Error('Invalid own identity');
        const value=raw as OwnSelf;
        if (!exactKeys(value,['actorId','principalKind','sourceProfile','sourceProfileDigest','expiresAt','organizations']) || value.actorId!==identity!.actor || value.sourceProfile!==identity!.profile || typeof value.principalKind!=='string' || !/^sha256:[0-9a-f]{64}$/.test(value.sourceProfileDigest) || !Number.isSafeInteger(value.expiresAt) || value.expiresAt<=this.now() || !Array.isArray(value.organizations) || value.organizations.length>256) throw Error('Invalid own identity');
        const seen=new Set<string>();let displayedGroups=0;
        for (const org of value.organizations) {
          const fields=['groups','groupCount','groupsTruncated'];const projected=!!org&&fields.some(key=>Object.hasOwn(org,key));
          if (!org || !exactKeys(org,['id','slug','name','isOrgAdmin','isOrgReadonlyAdmin',...(projected?fields:[])]) || !validUUID(org.id) || seen.has(org.id) || typeof org.slug!=='string' || typeof org.name!=='string' || typeof org.isOrgAdmin!=='boolean' || typeof org.isOrgReadonlyAdmin!=='boolean') throw Error('Invalid own organizations');
          if(projected){
            if(!Array.isArray(org.groups)||org.groups.length>256||!Number.isSafeInteger(org.groupCount)||org.groupCount!<org.groups.length||org.groupCount!>0xffffffff||org.groupsTruncated!==(org.groupCount!>org.groups.length))throw Error('Invalid own groups');
            displayedGroups+=org.groups.length;if(displayedGroups>256)throw Error('Invalid own groups');
            let previous='';const names=new Set<string>(),slugs=new Set<string>();
            for(const group of org.groups){
              if(!group||!exactKeys(group,['id','name','slug'])||!validUUID(group.id)||group.id<=previous||typeof group.name!=='string'||/^\p{White_Space}|\p{White_Space}$/u.test(group.name)||new TextEncoder().encode(group.name).length<1||new TextEncoder().encode(group.name).length>256||group.name.includes('\0') || group.name.includes('\r') || group.name.includes('\n') || group.name.includes('\t')||names.has(group.name)||typeof group.slug!=='string'||!/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,99}$/.test(group.slug)||slugs.has(group.slug))throw Error('Invalid own groups');
              previous=group.id;names.add(group.name);slugs.add(group.slug);
            }
          }
          seen.add(org.id);
        }
        return value;
      },
      rpc: async (organization: string, request: NativeRPCRequest) => {
        check();
        const id=request.id;
        // eslint-disable-next-line no-control-regex -- rejects control characters in untrusted input
        if (!validUUID(organization) || !exactKeys(request,['jsonrpc','id','method','params']) || request.jsonrpc!=='2.0' || !(typeof id==='string' && id.length<=128 && !/[\u0000-\u001f\u007f]/.test(id) || typeof id==='number' && Number.isSafeInteger(id)) || !['eth_call','eth_estimateGas','eth_chainId','net_version','eth_getTransactionCount','eth_gasPrice','eth_maxPriorityFeePerGas','eth_feeHistory','eth_getTransactionReceipt','eth_getTransactionByHash','eth_getBlockByNumber','eth_getBalance','eth_getCode'].includes(request.method) || !Array.isArray(request.params) || request.params.length>16) throw Error('Invalid native RPC request');
        const body=JSON.stringify(request);
        if(new TextEncoder().encode(body).length>(256<<10))throw Error('RPC request is too large');
        const value=await this.scopedRequest<NativeRPCResponse>('/v2/rpc/'+organization,{method:'POST',headers:{'Content-Type':'application/json'},body,signal:AbortSignal.any([abort.signal,AbortSignal.timeout(25000)])},check,2<<20,'native');
        check();
        if(!value || !exactKeys(value,['jsonrpc','id','result','error']) || value.jsonrpc!=='2.0' || value.id!==id || Object.hasOwn(value,'result')===Object.hasOwn(value,'error') || value.error && (!Number.isSafeInteger(value.error.code) || typeof value.error.message!=='string'))throw Error('Invalid native RPC response');
        return value;
      },
      dispose: () => { abort.abort(); this.scopes.delete(abort); },
    });
  }
  private current(epoch: number, activation?: string) { return this.live && this.epoch === epoch && (activation === undefined || this.state.identity?.activation === activation); }
  private noticeUnavailable() {
    this.observedNotice = undefined;
    this.clear(true, 'Shared app state is unavailable. Allow local storage, then verify the session again.');
  }
  private captureNotice(): NoticeSnapshot | null {
    try {
      const notice = readNotice();
      if (this.observedNotice !== undefined && this.observedNotice !== notice.raw) {
        this.observedNotice = notice.raw; this.clear(true); return null;
      }
      this.observedNotice = notice.raw; return notice;
    } catch { this.noticeUnavailable(); return null; }
  }
  private fence(owner: Owner, notice: NoticeSnapshot, activation?: string, operation = true): boolean {
    if (!this.current(owner.epoch, activation) || operation && owner.operation !== this.operation || owner.status !== undefined && owner.status !== this.status) return false;
    try {
      const current = readNotice();
      if (current.raw !== notice.raw || this.observedNotice !== notice.raw) {
        this.observedNotice = current.raw; this.clear(true); return false;
      }
      return true;
    } catch { this.noticeUnavailable(); return false; }
  }
  private writeNotice(owner: Owner, captured: NoticeSnapshot, activation: string | null): NoticeSnapshot | null {
    if (!this.fence(owner, captured)) return null;
    if (captured.value?.activation === activation) return captured;
    try {
      const revision = crypto.randomUUID();
      if (!validUUID(revision)) throw Error('Invalid activation revision');
      const value: ActivationNotice = { v: 1, revision, activation };
      const raw = JSON.stringify(value);
      if (raw.length > 256 || !this.fence(owner, captured)) return null;
      // Compare immediately before writing, but do not assume an atomic
      // cross-document read/write. Native competing events still invalidate.
      localStorage.setItem(noticeKey, raw);
      this.observedNotice = raw; // Writers receive no native storage event.
      const next = { raw, value };
      return this.fence(owner, next) ? next : null;
    } catch { this.noticeUnavailable(); return null; }
  }
  notice = (event: StorageEvent) => {
    if (!this.live || event.key !== noticeKey && event.key !== null) return;
    try {
      if (event.storageArea !== localStorage || new URL(event.url).origin !== window.location.origin) return;
      // The event is a foreign invalidation hint, even when our write has
      // overwritten its change. Read current storage for the next fence;
      // neither the event payload nor that current value authenticates anyone.
      const notice = readNotice();
      this.observedNotice = notice.raw; this.clear(true);
    } catch { this.noticeUnavailable(); }
  };
  private intent(): Intent | null {
    try { const raw = sessionStorage.getItem(intentKey); if (!raw || raw.length > 4096) return null; const v = JSON.parse(raw) as Intent; if (!v || typeof v !== 'object' || !exactKeys(v, ['v', 'actor', 'profile', 'prior', 'returnPath', 'expiresAt']) || v.v !== 1 || !actor.test(v.actor) || !/^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(v.profile) || !uuid.test(v.prior) || !localReturn(v.returnPath) || !Number.isSafeInteger(v.expiresAt) || v.expiresAt <= this.now() || v.expiresAt > this.now() + 300) return null; return v; } catch { return null; }
  }
  async check(explicit = false) {
    if (!this.live || this.loggingOut?.epoch === this.epoch) return;
    let notice = this.captureNotice(); if (!notice) return;
    // A check started before a sign-in or sign-out loses to it; one started
    // during it neither discards its result nor publishes after it clears.
    let owner: Owner = { epoch: this.epoch, operation: this.operation, status: ++this.status };
    const selected = this.state.identity;
    try {
      const headers: Record<string, string> = {};
      if (selected && !explicit) headers['X-OPS-App-Session'] = selected.activation;
      if (!this.fence(owner, notice)) return;
      const res = await this.transport(this.base + '/auth/status', { credentials: 'include', cache: 'no-store', headers, redirect: 'error' });
      if (!this.fence(owner, notice)) return;
      if (res.status === 409) { this.clear(true); return; }
      if (!res.ok) throw Error('Cannot verify app session');
      const value: unknown = await res.json();
      if (!this.fence(owner, notice)) return;
      const identity = parseStatus(value, this.now());
      if (!identity) { this.clear(); return; }
      const intent = this.intent();
      const ownedRenewal = !!intent && identity.actor === intent.actor && identity.profile === intent.profile;
      if (!explicit && selected && identity.activation !== selected.activation || !explicit && this.state.changed && !ownedRenewal) { this.clear(true); return; }
      // A fresh document bootstraps its own verified cookie context. A running
      // document may only switch through explicit acceptance or owned renewal.
      let loadHome = false;
      if (!selected || identity.activation !== selected.activation) {
        const replacingViewer = !ownedRenewal && (this.state.changed || selected !== null);
        if (intent && !ownedRenewal) { this.clear(true, 'The renewed account does not match.'); return; }
        // A different account stays a pending change until it is published
        // here or home loads, so a failure before then keeps it off this page.
        owner = { ...this.clear(replacingViewer, null, undefined, selected ? 'forget' : identity), status: owner.status };
        if (!this.fence(owner, notice)) return;
        if (replacingViewer && !atHome()) {
          if (!localReturn(appHome())) {
            this.clear(true, 'Unable to clear the previous page. Open Explorer again to continue.');
            return;
          }
          loadHome = true;
        }
      }
      if (!this.fence(owner, notice)) return;
      sessionStorage.removeItem(intentKey);
      if (!this.fence(owner, notice)) return;
      const accepted = this.writeNotice(owner, notice, identity.activation); if (!accepted) return;
      notice = accepted;
      if (!this.fence(owner, notice)) return;
      if (loadHome) {
        // A different account starts on the home page in a new document. The
        // router applies a history change as a transition, after a session
        // change, so publishing the account here would first render the
        // previous page under it. This document makes no further requests.
        this.publish({ identity: null, loading: true, changed: false, error: null });
        this.navigate(appHome());
        this.live = false;
        return;
      }
      this.publish({ identity, loading: false, changed: false, error: null });
    } catch { if (this.fence(owner, notice)) this.clear(this.state.changed || !!selected, 'Cannot verify app session. Try again.', undefined, 'keep'); }
  }
  async request<T>(endpoint: string, options: RequestInit = {}): Promise<T> {
    return this.scopedRequest<T>(endpoint, options);
  }
  async read<T>(endpoint: string, signal?: AbortSignal): Promise<T> {
    // eslint-disable-next-line no-control-regex -- rejects control characters in untrusted input
    if (!endpoint.startsWith('/v2/explorer/') || endpoint.includes('#') || endpoint.includes('\\') || /[\u0000-\u001f\u007f]/.test(endpoint)) throw Error('Invalid read endpoint');
    return this.scopedRequest<T>(endpoint, { method: 'GET', signal }, undefined, 8 << 20, 'read');
  }
  async disclosure<T>(endpoint: string, options: RequestInit = {}): Promise<T> {
    const method = options.method ?? 'GET';
    if (!disclosureEndpoint(endpoint, method) || method === 'GET' && options.body !== undefined || method === 'POST' && (typeof options.body !== 'string' || new TextEncoder().encode(options.body).length > (128 << 10))) throw Error('Invalid disclosure endpoint or request');
    const headers = new Headers(options.headers); if (method === 'POST') headers.set('Content-Type', 'application/json');
    return this.scopedRequest<T>(endpoint, { ...options, method, headers }, undefined, 2 << 20, 'disclosure');
  }
  private async scopedRequest<T>(endpoint: string, options: RequestInit, operationCheck?: () => void, maxBytes?: number, mode?: 'read' | 'disclosure' | 'native'): Promise<T> {
    const identity = this.state.identity, epoch = this.epoch;
    if (!this.live || !identity) throw Error('Sign in required');
    if (identity.expires <= this.now()) { this.expire(); throw Error('Sign in required'); }
    const notice = this.captureNotice();
    if (!notice || !this.current(epoch, identity.activation)) throw Error('App context changed');
    const owner = { epoch, operation: this.operation };
    const check = () => {
      operationCheck?.();
      if (!this.fence(owner, notice, identity.activation, false) || identity.expires <= this.now()) throw Error('App context changed');
    };
    const abort = new AbortController(); this.requests.add(abort);
    const onAbort = () => abort.abort(); options.signal?.addEventListener('abort', onAbort, { once: true }); if (options.signal?.aborted) abort.abort();
    try {
      const headers = new Headers(options.headers); headers.set('X-OPS-App-Session', identity.activation); headers.delete('Authorization'); headers.delete('X-Impersonate-Token');
      check();
      const res = await this.transport(this.base + endpoint, { ...options, credentials: 'include', cache: 'no-store', redirect: 'error', headers, signal: abort.signal });
      check();
      if (mode === 'read' && res.status === 409) {
        const raw = await boundedBody(res, 1024, check); check();
        if (readFailure(raw) === 'cursor_stale') throw new ReadHTTPError(409, 'cursor_stale');
        this.clear(true); throw Error('App context changed');
      }
      if (mode === 'disclosure' && res.status === 409) {
        const raw = await boundedBody(res, 1024, check); check();
        if (/^\s*\{\s*"error"\s*:\s*"disclosure context changed"\s*\}\s*$/.test(raw)) throw new DisclosureHTTPError(409);
        this.clear(true); throw Error('App context changed');
      }
      if (res.status === 409 && maxBytes && walletEndpoint(endpoint)) {
        let raw: string;
        try { raw = await boundedBody(res, 1024, check); }
        catch { check(); this.clear(true); throw Error('App context changed'); }
        check();
        if (/^\s*\{\s*"error"\s*:\s*"wallet state conflict"\s*\}\s*$/.test(raw)) throw new WalletHTTPError(409);
      }
      if (res.status === 409 || res.status === 401) { this.clear(res.status === 409); throw Error('App context changed'); }
      if (!res.ok && maxBytes) { const raw = await boundedBody(res, 1024, check); check(); if (mode === 'read') throw new ReadHTTPError(res.status, readFailure(raw) ?? 'unavailable'); if (mode === 'native') throw Error(res.status===403?'Your current permissions do not allow this request.':'The contract request could not be completed.'); if (mode === 'disclosure') throw new DisclosureHTTPError(res.status); throw new WalletHTTPError(res.status); }
      if (!res.ok) throw Error(`API error: ${res.status}`);
      const value: unknown = maxBytes ? JSON.parse(await boundedBody(res, maxBytes, check)) : await res.json();
      check();
      return value as T;
    } catch (error) { this.fence(owner, notice, identity.activation, false); throw error;
    } finally { options.signal?.removeEventListener('abort', onAbort); this.requests.delete(abort); }
  }
  async logout() {
    const identity = this.state.identity;
    if (!identity || !this.live || this.loggingOut?.epoch === this.epoch) return;
    const notice = this.captureNotice();
    if (!notice) return;
    const owner = this.clear(true, null, undefined, 'forget', true);
    try {
      if (!this.fence(owner, notice)) throw Error('App context changed');
      leavePrivateRoute();
      if (!this.fence(owner, notice)) throw Error('App context changed');
      const res = await this.transport(this.base + '/auth/logout', {
        method: 'POST', credentials: 'include', cache: 'no-store', redirect: 'error',
        headers: new Headers({ 'Content-Type': 'application/json', 'X-OPS-App-Session': identity.activation }),
        body: '{}', signal: AbortSignal.timeout(30_000),
      });
      const check = () => {
        if (!this.fence(owner, notice)) throw Error('App context changed');
      };
      check();
      if (!res.ok) throw Error('Unverified logout');
      const value: unknown = JSON.parse(await boundedBody(res, 1024, check));
      check();
      if (!value || typeof value !== 'object' || !exactKeys(value, ['logged_out']) || Object.keys(value).length !== 1 || (value as { logged_out?: unknown }).logged_out !== true) throw Error('Unverified logout');
      const accepted = this.writeNotice(owner, notice, null);
      if (!accepted) throw Error('App context changed');
      if (this.fence(owner, accepted)) this.publish({ identity: null, loading: false, changed: false, error: null });
    } catch (error) {
      if (this.fence(owner, notice)) this.publish({ identity: null, loading: false, changed: true, error: 'Could not confirm sign-out. Verify the app session to continue.' });
      throw error;
    } finally {
      if (this.loggingOut === owner) this.loggingOut = null;
    }
  }
  async login(returnPath?: string, renew = false) {
    if (!this.live || this.loggingOut?.epoch === this.epoch) throw Error('App context changed');
    returnPath ??= renew ? window.location.pathname + window.location.search : appHome();
    if (!localReturn(returnPath)) throw Error('Invalid return path');
    this.retireScopes();
    const notice = this.captureNotice(); if (!notice) return;
    const selected = this.state.identity, owner = { epoch: this.epoch, operation: ++this.operation };
    if (renew && !selected) throw Error('No owned app context');
    const headers: Record<string, string> = { 'Content-Type': 'application/json' };
    if (renew && selected) headers['X-OPS-App-Session'] = selected.activation;
    const body = renew && selected ? { mode: 'renew', returnPath, expectedActorId: selected.actor, expectedProfile: selected.profile } : { mode: 'login', returnPath };
    try {
      if (!this.fence(owner, notice)) return;
      const res = await this.transport(this.base + '/auth/login', { method: 'POST', credentials: 'include', cache: 'no-store', redirect: 'error', headers, body: JSON.stringify(body) });
      if (!this.fence(owner, notice)) return;
      if (res.status === 409) { this.clear(true); return; }
      if (!res.ok) throw Error('Cannot start sign in');
      const value: unknown = await res.json();
      if (!this.fence(owner, notice)) return;
      if (!value || typeof value !== 'object' || !exactKeys(value, ['authorizationUrl']) || typeof (value as { authorizationUrl?: unknown }).authorizationUrl !== 'string') throw Error('Invalid sign-in destination');
      const destination = new URL((value as { authorizationUrl: string }).authorizationUrl);
      if (destination.protocol !== 'https:' || destination.username || destination.password || destination.hash || destination.pathname !== '/api/v2/sso/authorize') throw Error('Invalid sign-in destination');
      if (!this.fence(owner, notice)) return;
      if (renew && selected) sessionStorage.setItem(intentKey, JSON.stringify({ v: 1, actor: selected.actor, profile: selected.profile, prior: selected.activation, returnPath, expiresAt: this.now() + 300 } satisfies Intent));
      else sessionStorage.removeItem(intentKey);
      if (!this.fence(owner, notice)) return;
      window.location.assign(destination.href);
    } finally { this.fence(owner, notice); }
  }
  expire() { if (this.state.identity && this.state.identity.expires <= this.now()) this.clear(false, null, 'expired'); }
  tick() {
    const identity = this.state.identity;
    if (this.live && identity && identity.expires > this.now() && identity.expires <= this.now() + 5 && this.renewalAttempted !== identity.activation && document.visibilityState === 'visible') {
      // A single original-activation attempt. An uncertain POST is never
      // automatically retried by a timer or another status observer.
      this.renewalAttempted = identity.activation;
      void this.login(undefined, true).catch(() => {});
    }
    this.expire();
  }
  suspend() { if (!this.live) return; this.clear(false, null, undefined, 'keep'); this.live = false; }
  discard() { if (this.live) this.clear(false, null, undefined, 'keep'); }
}
export const appSession = new AppSession();
