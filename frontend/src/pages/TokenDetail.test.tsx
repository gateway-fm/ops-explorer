import { describe, it, expect, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../test/render';
import { server, http, HttpResponse, API } from '../test/msw';
import TokenDetail from './TokenDetail';

describe('TokenDetail', () => {
  const addr = '0x' + 'a'.repeat(40);
  beforeEach(() => server.resetHandlers());

  function mount() {
    return renderWithProviders(<TokenDetail />, { path: '/token/:address', initialEntries: [`/token/${addr}`] });
  }

  it('renders hero + StatBar (4 tiles) + tab badges == mocked counts', async () => {
    server.use(
      http.get(`${API}/tokens/${addr}`, () =>
        HttpResponse.json({ address: addr, symbol: 'MK', name: 'Mock', decimals: 18, tokenType: 'ERC20', totalSupply: '1000000000000000000000000', holderCount: 88, transferCount: 99, blockNumber: 1, createdAt: '2024-01-01T00:00:00Z' }),
      ),
      http.get(`${API}/tokens/${addr}/transfers`, () => HttpResponse.json({ data: [], total: 0, page: 1, pageSize: 25, totalPages: 1 })),
    );
    mount();
    await waitFor(() => expect(screen.getAllByTestId('stat-tile')).toHaveLength(4));
    expect(screen.getByTestId('tab-count-transfers')).toHaveTextContent('99');
    expect(screen.getByTestId('tab-count-holders')).toHaveTextContent('88');
  });

  it('renders the restricted interstitial on a 403', async () => {
    server.use(http.get(`${API}/tokens/${addr}`, () => HttpResponse.json({ error: 'forbidden' }, { status: 403 })));
    mount();
    await waitFor(() => expect(screen.getByTestId('restricted-state')).toBeInTheDocument());
    expect(screen.getByText('Token Restricted')).toBeInTheDocument();
  });

  describe('contract tab', () => {
    const token = { address: addr, symbol: 'MK', name: 'Mock', decimals: 18, tokenType: 'ERC20', totalSupply: '1', holderCount: 0, transferCount: 0, blockNumber: 1, createdAt: '2024-01-01T00:00:00Z' };
    function mountContractTab() {
      return renderWithProviders(<TokenDetail />, { path: '/token/:address', initialEntries: [`/token/${addr}?tab=contract`] });
    }

    it('says the details are unavailable when the contract request fails', async () => {
      server.use(
        http.get(`${API}/tokens/${addr}`, () => HttpResponse.json(token)),
        http.get(`${API}/addresses/${addr}/contract`, () => HttpResponse.text('contract verification status is unavailable', { status: 500 })),
      );
      mountContractTab();
      expect(await screen.findByText('Contract details are unavailable right now. Try again later.')).toBeInTheDocument();
      expect(screen.queryByText(/No contract metadata/)).not.toBeInTheDocument();
    });

    it('says there is no contract metadata on a 404', async () => {
      server.use(
        http.get(`${API}/tokens/${addr}`, () => HttpResponse.json(token)),
        http.get(`${API}/addresses/${addr}/contract`, () => HttpResponse.text('contract not found', { status: 404 })),
      );
      mountContractTab();
      expect(await screen.findByText('No contract metadata available for this address.')).toBeInTheDocument();
    });
  });

  it('renders not-found on a 404', async () => {
    server.use(http.get(`${API}/tokens/${addr}`, () => HttpResponse.json({ error: 'nope' }, { status: 404 })));
    mount();
    await waitFor(() => expect(screen.getByTestId('app-error')).toBeInTheDocument());
    expect(screen.getByText('Token not found.')).toBeInTheDocument();
  });
});
