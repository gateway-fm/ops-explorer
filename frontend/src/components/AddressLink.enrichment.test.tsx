import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactElement } from 'react';
import { TooltipProvider } from './ui/tooltip';
import { AddressLink } from './AddressLink';
import type { Contract } from '../lib/api';

// Row enrichment and the per-link fallback lookup. The server's row info
// (addressInfo) settles an address, including {unknown: true} after a failed
// lookup; only links without row info look the contract up themselves, and a
// failed lookup there must not be cached as "no name".

const getContract = vi.fn<(address: string) => Promise<Contract | null>>();
vi.mock('../lib/api', async (importOriginal) => {
  const orig = await importOriginal<typeof import('../lib/api')>();
  return { ...orig, api: { ...orig.api, getContract: (a: string) => getContract(a) } };
});

// A fresh QueryClient per render, as after a navigation that remounts the
// page: only the module-level name cache in useContractName survives.
function r(ui: ReactElement) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <TooltipProvider>
        <MemoryRouter>{ui}</MemoryRouter>
      </TooltipProvider>
    </QueryClientProvider>,
  );
}

const verified = (name: string) => ({ isVerified: true, contractName: name }) as Contract;

describe('AddressLink with row enrichment', () => {
  beforeEach(() => {
    getContract.mockReset();
  });

  it('does not look the address up again when the server lookup failed (unknown)', async () => {
    const addr = '0x' + '1'.repeat(40);
    r(<AddressLink address={addr} full info={{ isContract: false, unknown: true }} />);
    expect(screen.getByRole('link')).toHaveTextContent(addr);
    // Let any effect-driven query run before asserting it never fired.
    await new Promise((res) => setTimeout(res, 0));
    expect(getContract).not.toHaveBeenCalled();
  });

  it('shows the server-provided name without a lookup', () => {
    const addr = '0x' + '2'.repeat(40);
    r(<AddressLink address={addr} full info={{ isContract: true, name: 'Vault' }} />);
    expect(screen.getByRole('link')).toHaveTextContent('(Vault)');
    expect(getContract).not.toHaveBeenCalled();
  });
});

describe('AddressLink fallback lookup (no row info)', () => {
  beforeEach(() => {
    getContract.mockReset();
  });

  it('does not cache a failed lookup as "no name"', async () => {
    const addr = '0x' + '3'.repeat(40);
    getContract.mockRejectedValueOnce(new Error('API error: 500'));
    const first = r(<AddressLink address={addr} full />);
    await waitFor(() => expect(getContract).toHaveBeenCalledTimes(1));
    first.unmount();

    // The outage is over: the next mount asks again and shows the name.
    getContract.mockResolvedValueOnce(verified('Registry'));
    r(<AddressLink address={addr} full />);
    expect(await screen.findByText('(Registry)')).toBeInTheDocument();
    expect(getContract).toHaveBeenCalledTimes(2);
  });

  it('caches "no contract record" (404 resolves null) and does not ask again', async () => {
    const addr = '0x' + '4'.repeat(40);
    getContract.mockResolvedValueOnce(null);
    const first = r(<AddressLink address={addr} full />);
    await waitFor(() => expect(getContract).toHaveBeenCalledTimes(1));
    // Let the query settle and write the cache before unmounting.
    await new Promise((res) => setTimeout(res, 0));
    first.unmount();

    r(<AddressLink address={addr} full />);
    await new Promise((res) => setTimeout(res, 0));
    expect(getContract).toHaveBeenCalledTimes(1);
    expect(screen.getByRole('link')).toHaveTextContent(addr);
  });
});
