import { useQuery } from '@tanstack/react-query';
import { api } from '../lib/api';

// The backend's privacy flag: undefined until the backend has answered (or if
// it could not be read). Callers that must fail closed, such as anything that
// sends data to an outside service, treat undefined as "privacy on".
export function usePrivacyStatus(): boolean | undefined {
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
