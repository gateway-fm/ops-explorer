import { createContext, useContext, useEffect, useRef, type ReactNode } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { useAuth } from './auth';
import { ImpersonationTokenMirror, useImpersonation } from '../hooks/useImpersonation';

const ViewerKeyContext = createContext('');

// For viewer-dependent state outside React Query, such as search suggestions.
// eslint-disable-next-line react-refresh/only-export-components
export function useViewerKey() {
  return useContext(ViewerKeyContext);
}

/**
 * Drops every cached query when the effective viewer changes, then refetches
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
 */
function ViewerCacheReset({ viewer, token, isLoading }: {
  viewer: string;
  token: string | null;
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
    void queryClient.resetQueries();
  }, [queryClient, isLoading, viewer, token]);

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
 *      active ones refetch with the new header.
 */
export function ViewerIdentitySync({ children }: { children: ReactNode }) {
  const { auth, isLoading } = useAuth();
  const { token } = useImpersonation();
  const viewer = auth.authenticated ? `did:${auth.did ?? ''}` : 'anonymous';
  return (
    <ViewerKeyContext.Provider value={JSON.stringify([viewer, token])}>
      <ImpersonationTokenMirror />
      <EndViewAsOnLogout />
      {children}
      <ViewerCacheReset viewer={viewer} token={token} isLoading={isLoading} />
    </ViewerKeyContext.Provider>
  );
}
