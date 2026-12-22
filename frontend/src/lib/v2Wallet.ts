import { appSession, WalletHTTPError, type AppOperation, type AppSession } from './v2Session';

export interface OwnWallet { address: string; verifiedAt: string; proofVersion: 2 }
export interface WalletProvider {
  request(args: { method: string; params?: unknown[] }): Promise<unknown>;
  on?(event: string, listener: () => void): void;
  removeListener?(event: string, listener: () => void): void;
}
export interface WalletState { links: OwnWallet[]; busy: boolean; error: string | null }
interface Owner { scope: AppOperation; clean: () => void }
const address = (v: unknown): v is string => typeof v === 'string' && /^0x[0-9a-f]{40}$/.test(v);
function object(value: unknown, keys: string[]): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value) || Object.keys(value).length !== keys.length || !Object.keys(value).every(k => keys.includes(k))) throw Error('Invalid wallet response');
  return value as Record<string, unknown>;
}
function utc(value: unknown): number {
  if (typeof value !== 'string' || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/.test(value)) throw Error('Invalid wallet time');
  const ms = Date.parse(value);
  if (!Number.isFinite(ms) || ms < 0 || new Date(ms).toISOString().replace('.000Z', 'Z') !== value) throw Error('Invalid wallet time');
  return ms / 1000;
}
export function ownWallets(value: unknown): OwnWallet[] {
  if (!Array.isArray(value) || value.length > 4096) throw Error('Invalid wallet list');
  const seen = new Set<string>();
  return value.map(raw => {
    const v = object(raw, ['address', 'verifiedAt', 'proofVersion']);
    if (!address(v.address) || seen.has(v.address) || v.proofVersion !== 2) throw Error('Invalid wallet list');
    utc(v.verifiedAt); seen.add(v.address);
    return v as unknown as OwnWallet;
  });
}
const empty = (): WalletState => ({ links: [], busy: false, error: null });
export function injectedWallet(): WalletProvider | null {
  const value = (window as unknown as { ethereum?: WalletProvider }).ethereum;
  return value && typeof value.request === 'function' ? value : null;
}

// Own wallet links, read with one immutable app activation per load. Linking
// and unlinking are account changes made in the OPS account page; the
// Explorer's read-only token cannot make them.
export class WalletController {
  private state = empty();
  private listeners = new Set<() => void>();
  private owner: Owner | null = null;
  private live = true;
  private session: Pick<AppSession, 'captureOperation'>;
  private flush: (work: () => void) => void;
  constructor(options: { session?: Pick<AppSession, 'captureOperation'>; flush?: (work: () => void) => void } = {}) {
    this.session = options.session ?? appSession;
    this.flush = options.flush ?? (work => work());
  }
  snapshot = () => this.state;
  subscribe = (f: () => void) => { this.listeners.add(f); return () => { this.listeners.delete(f); }; };
  private set(value: Partial<WalletState>) { this.state = { ...this.state, ...value }; this.listeners.forEach(f => f()); }
  cancel = () => {
    const old = this.owner; this.owner = null;
    if (old) { old.clean(); old.scope.dispose(); }
    this.set(empty());
  };
  stop = () => { this.live = false; this.cancel(); };
  private begin(): Owner {
    this.cancel();
    if (!this.live) throw Error('Wallet panel is closed');
    const scope = this.session.captureOperation();
    const owner: Owner = { scope, clean: () => {} };
    this.owner = owner;
    const cancel = () => { if (this.owner === owner) this.flush(this.cancel); };
    scope.signal.addEventListener('abort', cancel, { once: true });
    owner.clean = () => { scope.signal.removeEventListener('abort', cancel); };
    try { this.check(owner); return owner; }
    catch (error) { this.cancel(); throw error; }
  }
  private check(owner: Owner) {
    if (!this.live || this.owner !== owner) throw Error('Wallet operation changed');
    owner.scope.check();
  }
  load = async () => {
    let owner: Owner | null = null;
    try {
      owner = this.begin(); this.set({ busy: true });
      const value = await owner.scope.request('/eth/addresses'); this.check(owner);
      const links = ownWallets(value); this.check(owner);
      this.set({ links, busy: false, error: null });
    } catch (error) {
      if (!owner || this.owner !== owner || !this.live) return;
      try { this.check(owner); } catch { this.cancel(); return; }
      this.set({ links: [], busy: false, error: error instanceof WalletHTTPError ? error.message : 'The wallet list did not load. Refresh links to try again.' });
    }
  };
}
