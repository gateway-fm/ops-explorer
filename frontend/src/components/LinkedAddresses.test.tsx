import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { type ReactNode } from 'react';
import { LinkedAddresses } from './LinkedAddresses';

// Mock hooks and API
const mockLinkedAddresses = vi.fn();

vi.mock('../hooks/useLinkedAddresses', () => ({
  useLinkedAddresses: () => mockLinkedAddresses(),
  LINKED_ADDRESSES_QUERY_KEY: ['linkedAddresses'],
}));

// Tooltip provider mock (Radix requires it)
vi.mock('./ui/tooltip', () => ({
  Tooltip: ({ children }: { children: ReactNode }) => children,
  TooltipTrigger: ({ children }: { children: ReactNode; asChild?: boolean }) => children,
  TooltipContent: ({ children }: { children: ReactNode }) => (
    <span data-testid="tooltip-content">{children}</span>
  ),
}));

function createWrapper() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>{children}</MemoryRouter>
    </QueryClientProvider>
  );
}

describe('LinkedAddresses', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('renders nothing when not enabled', () => {
    mockLinkedAddresses.mockReturnValue({
      addresses: [],
      userAddresses: [],
      systemAddresses: [],
      isLoading: false,
      error: null,
      refetch: vi.fn(),
      enabled: false,
    });

    const { container } = render(<LinkedAddresses />, { wrapper: createWrapper() });
    expect(container.innerHTML).toBe('');
  });

  it('shows loading state', () => {
    mockLinkedAddresses.mockReturnValue({
      addresses: [],
      userAddresses: [],
      systemAddresses: [],
      isLoading: true,
      error: null,
      refetch: vi.fn(),
      enabled: true,
    });

    render(<LinkedAddresses />, { wrapper: createWrapper() });
    expect(screen.getByText('Loading linked addresses...')).toBeInTheDocument();
  });

  it('shows error state', () => {
    mockLinkedAddresses.mockReturnValue({
      addresses: [],
      userAddresses: [],
      systemAddresses: [],
      isLoading: false,
      error: new Error('Connection failed'),
      refetch: vi.fn(),
      enabled: true,
    });

    render(<LinkedAddresses />, { wrapper: createWrapper() });
    expect(screen.getByText('Connection failed')).toBeInTheDocument();
  });

  it('shows empty state', () => {
    mockLinkedAddresses.mockReturnValue({
      addresses: [],
      userAddresses: [],
      systemAddresses: [],
      isLoading: false,
      error: null,
      refetch: vi.fn(),
      enabled: true,
    });

    render(<LinkedAddresses />, { wrapper: createWrapper() });
    expect(screen.getByText('No linked addresses.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Link wallet' })).not.toBeInTheDocument();
    expect(
      screen.getByText('Manage wallets from the OPS account menu.')
    ).toBeInTheDocument();
  });

  it('renders user-linked addresses with verified label', () => {
    mockLinkedAddresses.mockReturnValue({
      addresses: [
        { address: '0x1234567890abcdef1234567890abcdef12345678', verified_at: '2024-01-01T00:00:00Z', link_type: 'user' },
      ],
      userAddresses: [
        { address: '0x1234567890abcdef1234567890abcdef12345678', verified_at: '2024-01-01T00:00:00Z', link_type: 'user' },
      ],
      systemAddresses: [],
      isLoading: false,
      error: null,
      refetch: vi.fn(),
      enabled: true,
    });

    render(<LinkedAddresses />, { wrapper: createWrapper() });
    expect(screen.getByText('Verified addresses')).toBeInTheDocument();
    expect(screen.getByText('Verified')).toBeInTheDocument();
    expect(screen.queryByText('Unlink')).not.toBeInTheDocument();
  });

  it('renders system-linked addresses with correct label', () => {
    mockLinkedAddresses.mockReturnValue({
      addresses: [
        { address: '0xabcdef1234567890abcdef1234567890abcdef12', verified_at: '2024-01-02T00:00:00Z', link_type: 'system' },
      ],
      userAddresses: [],
      systemAddresses: [
        { address: '0xabcdef1234567890abcdef1234567890abcdef12', verified_at: '2024-01-02T00:00:00Z', link_type: 'system' },
      ],
      isLoading: false,
      error: null,
      refetch: vi.fn(),
      enabled: true,
    });

    render(<LinkedAddresses />, { wrapper: createWrapper() });
    expect(screen.getByText('Inferred from transactions')).toBeInTheDocument();
    expect(screen.getByText('From transactions')).toBeInTheDocument();
    // System addresses should not have an unlink button
    expect(screen.queryByText('Unlink')).not.toBeInTheDocument();
  });
});
