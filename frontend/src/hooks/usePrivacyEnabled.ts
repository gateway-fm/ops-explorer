import { useQuery } from '@tanstack/react-query';
import { api } from '../lib/api';

export function usePrivacyEnabled(): boolean {
  const { data } = useQuery({
    queryKey: ['privacy-enabled'],
    queryFn: api.getPrivacyEnabled,
    staleTime: 30_000,
  });
  return data ?? false;
}
