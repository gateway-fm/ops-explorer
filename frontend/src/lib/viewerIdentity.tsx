import { createContext, useContext, useEffect, useRef, type ReactNode } from 'react';
import { useQueryClient, type QueryKey } from '@tanstack/react-query';
import { useAuth } from './auth';
import { ImpersonationTokenMirror, useImpersonation } from '../hooks/useImpersonation';

const ViewerKeyContext = createContext('');

// For viewer-dependent state outside React Query, such as search suggestions.
// eslint-disable-next-line react-refresh/only-export-components
export function useViewerKey() {
  return useContext(ViewerKeyContext);
}

export interface ViewerScope {
  viewerScope: string;
}

/**
 * Query key segment naming the effective viewer, for queries whose answer
 * depends on who is asking: `['transactions', page, useViewerScope()]`.
 *
 * Optional, and only about request count: when the viewer changes, such a
 * query moves to its new key and fetches under the new viewer by itself, so
 * the reset leaves it alone instead of cancelling that fetch and sending it
 * again. Queries without it are reset and refetched, which is always safe.
 */
// eslint-disable-next-line react-refresh/only-export-components
export function useViewerScope(): ViewerScope {
  // Derived here rather than read from context, so the key names the viewer
  // even where ViewerIdentitySync is not mounted (unit tests). Being skipped by
  // the reset is only safe below ViewerIdentitySync, where the token mirror runs
  // first; every page is.
  const { isAuthenticated, isLoading, auth } = useAuth();
  const { token } = useImpersonation();
  return { viewerScope: viewerScopeKey(isLoading, effectiveViewer(isAuthenticated, auth.did), token) };
}

function effectiveViewer(isAuthenticated: boolean, did: string | null | undefined): string {
  return isAuthenticated ? `did:${did ?? ''}` : 'anonymous';
}

function viewerKeyOf(viewer: string, token: string | null): string {
  return JSON.stringify([viewer, token]);
}

// Before the first auth status, requests already carry the session cookie but
// the viewer is not known. Their own scope keeps what they fetched from ever
// counting as a later viewer's.
function viewerScopeKey(authLoading: boolean, viewer: string, token: string | null): string {
  return viewerKeyOf(authLoading ? 'pending' : viewer, token);
}

function viewerScopeOf(key: QueryKey): string | undefined {
  for (const part of key) {
    if (typeof part === 'object' && part !== null && typeof (part as Partial<ViewerScope>).viewerScope === 'string') {
      return (part as ViewerScope).viewerScope;
    }
  }
  return undefined;
}

/**
 * Resets the cached queries when the effective viewer changes and refetches
 * the mounted ones under the new viewer.
 *
 * The effective viewer is the signed-in DID plus the View-as token. Most query
 * keys do not include either, so without this a page could show the previous
 * viewer's data (or the admin's own data under "View as") until its refetch
 * lands, and keep showing it if that refetch is refused. This runs once,
 * centrally, so pages do not need viewer-scoped keys.
 *
 * Not a reset:
 *   - the first auth status: requests made before it already carried the
 *     session cookie, so the viewer has not changed;
 *   - login: it is a full-page redirect, which starts from an empty cache.
 *
 * A View-as token installed from the opening URL (?as=) does reset: requests
 * made while it was being restored went out without it.
 *
 * Queries keyed with the new viewer's scope (useViewerScope) are left alone.
 * A scope names one viewer and its queries only ever fetch as that viewer:
 * before the first auth status the scope is 'pending', the View-as token is
 * part of it, and signing in is a full page load. So their data is the new
 * viewer's, and an active one that just moved to the scope is already fetching
 * with the new header, because the token mirror ran first. Everything else is
 * reset, including queries under an earlier scope, whose data is dropped.
 */
function ViewerCacheReset({ viewer, token, scope, isLoading }: {
  viewer: string;
  token: string | null;
  /** useViewerScope() of the current viewer. */
  scope: string;
  isLoading: boolean;
}) {
  const queryClient = useQueryClient();
  // The token requests have been sent with so far.
  const lastToken = useRef(token);
  // undefined until the first auth status arrives.
  const lastViewer = useRef<string | undefined>(undefined);

  useEffect(() => {
    let changed = token !== lastToken.current;
    lastToken.current = token;
    if (!isLoading) {
      if (lastViewer.current !== undefined && lastViewer.current !== viewer) changed = true;
      lastViewer.current = viewer;
    }
    if (!changed) return;
    void queryClient.resetQueries({ predicate: (query) => viewerScopeOf(query.queryKey) !== scope });
  }, [queryClient, isLoading, viewer, token, scope]);

  return null;
}

/**
 * Logging out also ends View-as. The session is revoked while the admin is
 * still signed in (the BFF only revokes it for its owner; best effort), then
 * cleared in the same update that signs the admin out, so the viewer changes
 * once and nothing is sent with the old token afterwards.
 */
export function EndViewAsOnLogout() {
  const { registerLogoutStep } = useAuth();
  const { revokeForSignOut, clearForSignOut } = useImpersonation();
  useEffect(
    () => registerLogoutStep({ beforeSignOut: revokeForSignOut, onSignOut: clearForSignOut }),
    [registerLogoutStep, revokeForSignOut, clearForSignOut],
  );
  return null;
}

/**
 * Keeps request identity and cached data in step with the viewer. Mount once,
 * inside AuthProvider and ImpersonationProvider, around the whole page tree.
 *
 * Order matters. React runs effects child-first and siblings in order, so in
 * the commit where the viewer changes:
 *   1. the token mirror installs the new View-as header, before any page
 *      fetches;
 *   2. the pages' queries switch to their new options (a key that includes
 *      the viewer moves to its new key);
 *   3. the reset runs last: queries left on an old key are no longer active,
 *      so they are dropped and not refetched under the old viewer, and the
 *      active ones refetch with the new header. Queries already on the new
 *      viewer's scope are fetching under it and are not sent twice.
 */
export function ViewerIdentitySync({ children }: { children: ReactNode }) {
  const { isAuthenticated, auth, isLoading } = useAuth();
  const { token } = useImpersonation();
  const viewer = effectiveViewer(isAuthenticated, auth.did);
  const scope = viewerScopeKey(isLoading, viewer, token);
  return (
    <ViewerKeyContext.Provider value={viewerKeyOf(viewer, token)}>
      <ImpersonationTokenMirror />
      <EndViewAsOnLogout />
      {children}
      <ViewerCacheReset viewer={viewer} token={token} scope={scope} isLoading={isLoading} />
    </ViewerKeyContext.Provider>
  );
}
