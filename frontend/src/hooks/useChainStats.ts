import { useQuery } from '@tanstack/react-query';
import { api } from '../lib/api';
import type { ChainStatField, ChainStats } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useImpersonation } from './useImpersonation';
import { viewAsTokenFromParams } from '../lib/viewAs';

export function useChainStats(enabled = true, refetchInterval?: number) {
  const { auth, isLoading } = useAuth();
  const { session } = useImpersonation();
  const urlToken = viewAsTokenFromParams(new URLSearchParams(window.location.search));
  const pendingViewAs = urlToken !== null && urlToken !== session?.token;

  return useQuery({
    queryKey: pendingViewAs
      ? ['stats', 'pending-view-as']
      : ['stats', auth.did, auth.expiresAt, session?.targetDID, session?.orgID, session?.expiresAt.getTime()],
    queryFn: ({ signal }) => api.getStats(session?.token ?? null, signal),
    enabled: enabled && !isLoading && !pendingViewAs,
    staleTime: 30_000,
    refetchInterval,
  });
}

export function formatChainStat(stats: ChainStats | undefined, field: ChainStatField): string {
  if (stats?.unavailable?.includes(field)) return 'Unavailable';
  const value = stats?.[field];
  if (value == null) return '-';
  if (field === 'avgBlockTime') return value ? `${value.toFixed(2)}s` : '-';
  return value.toLocaleString();
}
