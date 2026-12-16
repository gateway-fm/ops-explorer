import { useQuery } from '@tanstack/react-query';
import { api } from '../lib/api';

export function useContractName(address: string | undefined | null) {
  const normalizedAddress = address?.toLowerCase();

  const { data: name } = useQuery({
    queryKey: ['contractName', normalizedAddress],
    queryFn: async ({ signal }) => {
      if (!normalizedAddress) return null;
      const contract = await api.getContract(normalizedAddress, signal);
      return contract?.isVerified ? contract.contractName || null : null;
    },
    enabled: !!normalizedAddress,
    staleTime: 5 * 60 * 1000, // 5 minutes
    retry: false,
  });

  return name ?? null;
}
