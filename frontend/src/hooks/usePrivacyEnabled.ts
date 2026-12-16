import { useQuery } from '@tanstack/react-query';
import { api } from '../lib/api';

// A false result confirms standalone mode. Pending or failed reads are
// undefined, and backends that omit the flag return null.
export function usePrivacyStatus(): boolean | null | undefined {
  const { data } = useQuery({
    queryKey: ['privacy-enabled'],
    queryFn: api.getPrivacyEnabled,
    staleTime: 30_000,
  });
  return data;
}

export function usePrivacyEnabled(): boolean {
  return usePrivacyStatus() ?? false;
}
