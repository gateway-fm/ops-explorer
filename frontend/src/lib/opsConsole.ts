import { useEffect, useState } from 'react';
import { networkSetup, type NetworkSetup } from '../pages/NetworkSetupV2';

// The Explorer holds a read-only OPS token. Account changes (wallet links)
// and disclosure case management happen in the OPS console, at the OPS
// origin from the approved network setup.
export interface OPSLinks { account?: string; disclosures?: string }

export function opsLinks(origin: string): OPSLinks {
  try {
    const url = new URL(origin);
    if (url.protocol !== 'https:') return {};
    return { account: new URL('/login', url.origin).href, disclosures: new URL('/admin/disclosure', url.origin).href };
  } catch {
    return {};
  }
}

let pending: Promise<string> | undefined;
export function opsOrigin(load: () => Promise<Pick<NetworkSetup, 'privacyProxyPublicUrl'>> = networkSetup): Promise<string> {
  if (!pending) {
    const current = load().then(setup => new URL(setup.privacyProxyPublicUrl).origin);
    pending = current;
    current.catch(() => { if (pending === current) pending = undefined; });
  }
  return pending;
}

export function useOPSLinks(): OPSLinks {
  const [links, setLinks] = useState<OPSLinks>({});
  useEffect(() => {
    let live = true;
    opsOrigin().then(origin => { if (live) setLinks(opsLinks(origin)); }).catch(() => {});
    return () => { live = false; };
  }, []);
  return links;
}
