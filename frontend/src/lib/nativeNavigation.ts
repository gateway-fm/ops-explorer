import type { AppIdentity } from './v2Session';
import { getConfig } from './runtimeConfig';

// Coordinates only. No rows, credentials or response bodies enter this record.
export interface NativePosition { v: 1; id: string; owner: string; created: number; expires: number; cursors: string[]; index: number; offset: number }
const storageKey = 'native-explorer-navigation-v1';
const maxRecords = 12, maxBytes = 64 * 1024, maxCursors = 24;
export function navigationOwner(identity: AppIdentity | null, path: string | null, limit: number, filters: string): string | null {
  if (!identity || !path || !Number.isSafeInteger(identity.expires) || identity.expires * 1000 <= Date.now()) return null;
  const query = new URLSearchParams(filters); query.sort();
  return JSON.stringify([identity.actor, identity.profile, identity.activation, window.location.origin, getConfig('VITE_API_URL', '/api'), getConfig('VITE_BASE_PATH'), path, limit, query.toString()]);
}
function valid(value: unknown, now: number): value is NativePosition {
  const v = value as NativePosition;
  return !!v && typeof v === 'object' && Object.keys(v).sort().join() === 'created,cursors,expires,id,index,offset,owner,v' && v.v === 1 && typeof v.id === 'string' && /^[a-f0-9-]{36}$/.test(v.id) && typeof v.owner === 'string' && v.owner.length <= 4096 && Number.isSafeInteger(v.created) && Number.isSafeInteger(v.expires) && v.created <= now && v.expires > now && v.expires <= v.created + 600000 && Array.isArray(v.cursors) && v.cursors.length > 0 && v.cursors.length <= maxCursors && v.cursors.every(c => typeof c === 'string' && c.length <= 8192 && !/[^\x21-\x7e]/.test(c)) && Number.isSafeInteger(v.index) && v.index >= 0 && v.index < v.cursors.length && Number.isSafeInteger(v.offset) && v.offset >= 0 && v.offset < 1000000;
}
let memory: NativePosition[] = [];
function records(): NativePosition[] {
  let raw: string | null;
  try { raw = sessionStorage.getItem(storageKey); }
  catch { return memory.filter(v => valid(v, Date.now())); }
  if (!raw) return memory.filter(v => valid(v, Date.now()));
  try {
    if (raw.length > maxBytes) throw Error();
    const values: unknown = JSON.parse(raw);
    if (!Array.isArray(values) || values.length > maxRecords || values.some(v => !valid(v, Date.now()) && (v as NativePosition)?.expires > Date.now())) throw Error();
    return values.filter(v => valid(v, Date.now()));
  } catch { memory = []; try { sessionStorage.removeItem(storageKey); } catch { /* unavailable storage */ } return []; }
}
export function restorePosition(owner: string, pointer?: unknown): NativePosition | undefined {
  const list = records();
  if (pointer === undefined) return [...list].reverse().find(value => value.owner === owner);
  if (typeof pointer === 'string') return list.find(value => value.owner === owner && value.id === pointer);
  // History holds its own coordinates so an earlier entry is not changed by
  // later visits to this resource. A matching original tab record is required.
  if (!valid(pointer, Date.now()) || pointer.owner !== owner) return;
  const original = list.find(value => value.owner === owner && value.id === pointer.id);
  return original && original.created === pointer.created && original.expires === pointer.expires ? pointer : undefined;
}
export function firstPosition(owner: string, expires: number): NativePosition {
  const created = Date.now();
  return { v: 1, id: crypto.randomUUID(), owner, created, expires: Math.min(expires * 1000, created + 600000), cursors: [''], index: 0, offset: 0 };
}
export function savePosition(position: NativePosition): void {
  const values = [...records().filter(v => v.id !== position.id), position].slice(-maxRecords);
  while (JSON.stringify(values).length > maxBytes && values.length > 1) values.shift();
  memory = values;
  try { if (JSON.stringify(values).length <= maxBytes) sessionStorage.setItem(storageKey, JSON.stringify(values)); } catch { /* mounted state still works */ }
}
// Positions belong to one signed-in viewer: the owner starts with its actor,
// profile and app activation (navigationOwner).
function ownedBy(identity: AppIdentity, owner: string): boolean {
  try { const v: unknown = JSON.parse(owner); return Array.isArray(v) && v[0] === identity.actor && v[1] === identity.profile && v[2] === identity.activation; }
  catch { return false; }
}
// React Router keeps navigation state under history.state.usr. Earlier
// entries cannot be rewritten; without a matching tab record they restore
// nothing (restorePosition).
function scrubHistory(keep: (owner: string) => boolean): void {
  try {
    const state: unknown = window.history.state;
    if (!state || typeof state !== 'object') return;
    const usr = (state as { usr?: unknown }).usr;
    if (!usr || typeof usr !== 'object' || Array.isArray(usr) || !('nativePages' in usr)) return;
    const { nativePages, ...rest } = usr as Record<string, unknown>;
    const kept = nativePages && typeof nativePages === 'object' && !Array.isArray(nativePages) ? Object.fromEntries(Object.entries(nativePages).filter(([owner]) => keep(owner))) : {};
    window.history.replaceState({ ...state, usr: Object.keys(kept).length ? { ...rest, nativePages: kept } : rest }, '');
  } catch { /* history unavailable */ }
}
function keepOnly(keep: (owner: string) => boolean): void {
  const kept = records().filter(v => keep(v.owner));
  memory = kept;
  try { if (kept.length) sessionStorage.setItem(storageKey, JSON.stringify(kept)); else sessionStorage.removeItem(storageKey); } catch { /* unavailable storage */ }
  scrubHistory(keep);
}
// Removes every saved position: the tab records and the current history entry.
export function clearNativeNavigation(): void {
  memory = [];
  try { sessionStorage.removeItem(storageKey); } catch { /* unavailable storage */ }
  scrubHistory(() => false);
}
// Sign-out, an account change and an ended session remove the viewer's
// positions. With no known viewer, every position is removed.
export function forgetNativeNavigation(identity: AppIdentity | null): void {
  if (!identity) clearNativeNavigation();
  else keepOnly(owner => !ownedBy(identity, owner));
}
// A starting document keeps only the verified viewer's positions, so a reload
// still restores its pages while another viewer's positions are removed.
export function retainNativeNavigation(identity: AppIdentity): void {
  keepOnly(owner => ownedBy(identity, owner));
}
export function advancePosition(position: NativePosition, cursor: string): NativePosition {
  if (!cursor || cursor.length > 8192 || /[^\x21-\x7e]/.test(cursor)) return position;
  let cursors = [...position.cursors.slice(0, position.index + 1), cursor], offset = position.offset;
  while (cursors.length > maxCursors || JSON.stringify(cursors).length > maxBytes / 2) { cursors = cursors.slice(1); offset++; }
  return { ...position, cursors, offset, index: cursors.length - 1 };
}

// Share the same validated, bounded history coordinates across pagination
// and filter changes. Rows and response bodies never enter this map.
export function boundedHistoryPositions(pointers: unknown, next: NativePosition): Record<string, NativePosition | string> {
  const source = pointers && typeof pointers === 'object' && !Array.isArray(pointers) ? pointers : {};
  const entries = [...Object.entries(source).filter(([key,value]) => key !== next.owner && restorePosition(key,value)), [next.owner,next] as const].slice(-maxRecords);
  while (entries.length > 1 && JSON.stringify(entries).length > maxBytes) entries.shift();
  return Object.fromEntries(entries);
}
