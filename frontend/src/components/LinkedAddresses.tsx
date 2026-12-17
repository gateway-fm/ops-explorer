import { useState } from 'react';
import { Link } from 'react-router-dom';
import {
  ShieldCheck,
  Info,
  Wallet,
  Loader2,
  AlertTriangle,
  Copy,
  Check,
} from 'lucide-react';
import type { LinkedAddress } from '../lib/api';
import { useLinkedAddresses } from '../hooks/useLinkedAddresses';
import { Tooltip, TooltipContent, TooltipTrigger } from './ui/tooltip';

function truncateAddress(address: string): string {
  if (!address) return '';
  return `${address.slice(0, 6)}...${address.slice(-4)}`;
}

function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async (e: React.MouseEvent) => {
    e.preventDefault();
    e.stopPropagation();
    await navigator.clipboard.writeText(text);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          onClick={handleCopy}
          className="p-1 rounded hover:bg-neutral-100 transition-colors"
        >
          {copied ? (
            <Check className="w-3.5 h-3.5 text-success-600" />
          ) : (
            <Copy className="w-3.5 h-3.5 text-neutral-400" />
          )}
        </button>
      </TooltipTrigger>
      <TooltipContent>{copied ? 'Copied!' : 'Copy address'}</TooltipContent>
    </Tooltip>
  );
}

function AddressRow({ addr }: { addr: LinkedAddress }) {
  const isUser = addr.link_type === 'user';

  return (
    <tr>
      <td>
        <div className="flex items-center gap-2">
          {isUser ? (
            <Tooltip>
              <TooltipTrigger asChild>
                <ShieldCheck className="w-4 h-4 text-success-600 shrink-0" />
              </TooltipTrigger>
              <TooltipContent>Verified by wallet signature</TooltipContent>
            </Tooltip>
          ) : (
            <Tooltip>
              <TooltipTrigger asChild>
                <Info className="w-4 h-4 text-neutral-400 shrink-0" />
              </TooltipTrigger>
              <TooltipContent>
                This address was automatically linked when you sent a transaction
                through the network. If you don&apos;t recognise it, contact your
                administrator.
              </TooltipContent>
            </Tooltip>
          )}
          <Link
            to={`/address/${addr.address}`}
            className="font-mono text-primary hover:text-primary-600 transition-colors"
          >
            {/* SECURITY: Address is rendered as text content, not dangerouslySetInnerHTML.
                React auto-escapes text content, preventing XSS. */}
            <span className="hidden sm:inline">{addr.address}</span>
            <span className="sm:hidden">{truncateAddress(addr.address)}</span>
          </Link>
          <CopyButton text={addr.address} />
          {addr.ens_name && (
            // SECURITY: ENS name rendered as text content (auto-escaped by React)
            <span className="text-xs text-neutral-500 bg-neutral-100 px-2 py-0.5 rounded">
              {addr.ens_name}
            </span>
          )}
        </div>
      </td>
      <td className="hidden md:table-cell">
        <span
          className={`badge ${
            isUser
              ? 'badge-primary'
              : 'bg-neutral-100 text-neutral-600 border-neutral-200'
          }`}
        >
          {isUser ? 'Verified' : 'From transactions'}
        </span>
      </td>
      <td className="hidden sm:table-cell">
        <span className="text-sm text-neutral-500">
          {new Date(addr.verified_at).toLocaleDateString()}
        </span>
      </td>
    </tr>
  );
}

export function LinkedAddresses() {
  const { addresses, userAddresses, systemAddresses, isLoading, error, enabled } =
    useLinkedAddresses();
  if (!enabled) return null;

  if (isLoading) {
    return (
      <div className="card p-6 flex items-center justify-center gap-2 text-neutral-400">
        <Loader2 className="w-5 h-5 animate-spin" />
        <span>Loading linked addresses...</span>
      </div>
    );
  }

  if (error) {
    return (
      <div className="card p-6">
        <div className="flex items-center gap-3 text-error-600">
          <AlertTriangle className="w-5 h-5" />
          <span className="text-sm">
            {error instanceof Error ? error.message : 'Failed to load linked addresses.'}
          </span>
        </div>
      </div>
    );
  }

  return (
    <div className="card">
      <div className="px-4 py-3 border-b border-neutral-200 flex items-center justify-between">
        <div className="flex items-center gap-2">
          <Wallet className="w-4 h-4 text-neutral-500" />
          <h3 className="text-sm font-semibold text-neutral-900">
            Linked Addresses ({addresses.length})
          </h3>
        </div>
      </div>

      {addresses.length === 0 ? (
        <div className="empty-state py-8">
          <Wallet className="w-12 h-12 mx-auto mb-4 text-neutral-300" />
          <p className="text-neutral-500 text-sm">No linked addresses.</p>
          <p className="text-neutral-400 text-xs mt-1">
            Manage wallets from the OPS account menu.
          </p>
        </div>
      ) : (
        <div className="overflow-x-auto">
          {userAddresses.length > 0 && (
            <>
              <div className="px-4 py-2 bg-neutral-50 border-b border-neutral-100">
                <span className="text-xs font-medium text-neutral-500 uppercase tracking-wider">
                  Verified addresses
                </span>
              </div>
              <table className="table">
                <thead>
                  <tr>
                    <th>Address</th>
                    <th className="hidden md:table-cell">Type</th>
                    <th className="hidden sm:table-cell">Linked</th>
                  </tr>
                </thead>
                <tbody>
                  {userAddresses.map((addr) => (
                    <AddressRow
                      key={addr.address}
                      addr={addr}
                    />
                  ))}
                </tbody>
              </table>
            </>
          )}

          {systemAddresses.length > 0 && (
            <>
              <div className="px-4 py-2 bg-neutral-50 border-b border-neutral-100 flex items-center gap-2">
                <span className="text-xs font-medium text-neutral-500 uppercase tracking-wider">
                  Inferred from transactions
                </span>
                <Tooltip>
                  <TooltipTrigger asChild>
                    <Info className="w-3.5 h-3.5 text-neutral-400" />
                  </TooltipTrigger>
                  <TooltipContent>
                    These addresses were automatically linked when you sent
                    transactions through the network.
                  </TooltipContent>
                </Tooltip>
              </div>
              <table className="table">
                <thead>
                  <tr>
                    <th>Address</th>
                    <th className="hidden md:table-cell">Type</th>
                    <th className="hidden sm:table-cell">Linked</th>
                  </tr>
                </thead>
                <tbody>
                  {systemAddresses.map((addr) => (
                    <AddressRow
                      key={addr.address}
                      addr={addr}
                    />
                  ))}
                </tbody>
              </table>
            </>
          )}
        </div>
      )}
    </div>
  );
}
