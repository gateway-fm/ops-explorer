import { useEffect, useState, useSyncExternalStore } from 'react';
import { flushSync } from 'react-dom';
import { appSession } from '../lib/v2Session';
import { WalletController } from '../lib/v2Wallet';
import { useOPSLinks } from '../lib/opsConsole';
import { PageHeader } from '../components/PageHeader';
import { DisclosurePanelPresentation } from '../components/DisclosurePanelPresentation';
import { LinkedWalletAddress } from '../components/LinkedWalletPresentation';
import { CheckCircle2, ExternalLink, Wallet } from 'lucide-react';

export function WalletsV2() {
  const session = useSyncExternalStore(appSession.subscribe, appSession.snapshot);
  return session.identity ? <WalletPanel key={session.identity.activation} /> : null;
}
// Explorer shows the current links. Linking and unlinking change the OPS
// account, so they happen in the OPS account page.
function WalletPanel() {
  const [wallet] = useState(() => new WalletController({ flush: work => flushSync(work) }));
  const state = useSyncExternalStore(wallet.subscribe, wallet.snapshot);
  const ops = useOPSLinks();
  useEffect(() => {
    void wallet.load();
    const hide = () => { flushSync(wallet.cancel); };
    window.addEventListener('pagehide', hide);
    return () => { window.removeEventListener('pagehide', hide); wallet.cancel(); };
  }, [wallet]);
  return <section className="space-y-5" aria-label="Your wallet links">
    <PageHeader title="Wallets" subtitle="Addresses linked to your current OPS identity" />
    <p className="text-sm text-neutral-500">Link or unlink addresses in your OPS account. Linking does not grant group membership or authorize a transaction.</p>
    {state.error && <p role="alert" className="rounded-lg border border-error-200 bg-error-50 p-3 text-sm text-error-700">{state.error}</p>}
    <div className="flex flex-wrap gap-2">
      <button className="btn-secondary" disabled={state.busy} onClick={() => void wallet.load()}>Refresh links</button>
      {ops.account && <a className="btn-primary inline-flex items-center gap-1.5" href={ops.account} rel="noopener">Manage wallet links in OPS<ExternalLink className="h-3.5 w-3.5" aria-hidden="true" /></a>}
    </div>
    {state.busy && <p role="status" className="text-sm text-neutral-500">Loading wallet links…</p>}
    <DisclosurePanelPresentation title="Linked addresses">
      {state.links.length ? <ul className="divide-y divide-neutral-100">{state.links.map(link => <li key={link.address} className="p-4"><div className="min-w-0"><div className="flex items-center gap-1.5"><Wallet className="h-4 w-4 shrink-0 text-primary"/><LinkedWalletAddress address={link.address}/></div><p className="mt-1 flex items-center gap-1 text-xs text-neutral-500"><CheckCircle2 className="h-3.5 w-3.5 text-success-600"/>Verified <time dateTime={link.verifiedAt}>{new Date(link.verifiedAt).toLocaleString()}</time></p></div></li>)}</ul> : <p className="p-4 text-sm text-neutral-500">No wallet links are currently displayed. Refresh links to check the current state.</p>}
    </DisclosurePanelPresentation>
  </section>;
}
