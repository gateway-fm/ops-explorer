/* eslint-disable react-hooks/refs -- case and session deadlines live in refs so the display can only move them earlier across renders */
import { DisclosureBanner, DisclosureTransactionRows, DisclosureTransactionDetail } from '../components/DisclosureTransactions';
import { PageHeader } from '../components/PageHeader';
import { InfoRow } from '../components/TransactionDetailPresentation';
import { DisclosurePanelPresentation } from '../components/DisclosurePanelPresentation';
import { DisclosureEventCards } from '../components/DisclosureEventCards';
import { useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from 'react';
import { Link, useParams } from 'react-router-dom';
import { useOPSLinks } from '../lib/opsConsole';
import { appSession } from '../lib/v2Session';
import { ownWallets, type OwnWallet } from '../lib/v2Wallet';
import { displayDisclosureTime, parseCasePage, parseDisclosureCase, parseDisclosureData, type CasePage, type DataActivity, type DataAddress, type DataCompliance, type DataEvent, type DataFinancePage, type DataEnvelope, type DataPage, type DataSanctions, type DataSummary, type DataTransaction, type DisclosureCase, type DisclosureResource } from '../lib/v2Disclosure';

import { NativeReadState } from '../components/NativeReadPanels';
import { readNarrowing } from '../lib/v2DisclosureFinance';

const labels: Record<DisclosureResource, string> = { addresses: 'Addresses', transactions: 'Transactions', activity_logs: 'Activity', activity_summary: 'Activity summary', sanctions_report: 'Sanctions', compliance_report: 'Compliance', events: 'Events' };
function failure(error: unknown): string { return error instanceof Error ? error.message : 'The request did not complete. Refresh before trying again.'; }
function useIdentity() { return useSyncExternalStore(appSession.subscribe, appSession.snapshot).identity; }
function useRemote<T>(endpoint: string, parse: (value: unknown) => T, body?: string, wallet = false) {
  const identity = useIdentity(), parser = useRef(parse); parser.current = parse;
  const [version, setVersion] = useState(0), [state, setState] = useState<{ data?: T; error?: string; loading: boolean }>({ loading: true });
  useEffect(() => {
    const abort = new AbortController(); let live = true;
    setState({ loading: true });
    const options: RequestInit = body === undefined ? { signal: abort.signal } : { method: 'POST', headers: { 'Content-Type': 'application/json' }, body, signal: abort.signal };
    const request = wallet ? appSession.request<unknown>(endpoint, options) : appSession.disclosure<unknown>(endpoint, options);
    void request.then(value => parser.current(value)).then(data => { if (live) setState({ data, loading: false }); }).catch(error => { if (live) setState({ error: failure(error), loading: false }); });
    return () => { live = false; abort.abort(); };
  }, [endpoint, body, wallet, identity?.activation, version]);
  return { ...state, reload: () => setVersion(n => n + 1) };
}
function Status({ loading, error }: { loading: boolean; error?: string }) { return <NativeReadState loading={loading} error={error}/>; }
// A display clock only retires controls; it never renews case/session authority.
function useDisplayClock() {
  const [now, setNow] = useState(() => Date.now() / 1000);
  useEffect(() => { const timer = setInterval(() => setNow(Date.now() / 1000), 250); return () => clearInterval(timer); }, []);
  return now;
}
function displayStatus(record: DisclosureCase, deadline: number, now: number) {
  return record.status === 'open' && deadline <= now ? 'expired' : record.status;
}
function CaseStatus({status}: {status: string}) { return <span className={status === 'open' ? 'badge-success' : 'badge-neutral'}>{status === 'expired' ? 'Expired' : status}</span>; }
function Table({ headings, children }: { headings: string[]; children: ReactNode }) { return <div className="table-container"><table className={headings.length > 4 ? 'table min-w-[48rem]' : 'table'}><thead><tr>{headings.map(h => <th className="px-4 py-3" key={h}>{h}</th>)}</tr></thead><tbody>{children}</tbody></table></div>; }
function Cell({ children }: { children?: ReactNode }) { return <td className="px-4 py-3 align-top break-all text-sm">{children ?? '—'}</td>; }
function query(cursor: string | null) { return cursor ? `?limit=50&cursor=${encodeURIComponent(cursor)}` : '?limit=50'; }

export function DisclosuresV2() { const identity = useIdentity(); return identity ? <Dashboard key={identity.activation} /> : null; }
function Dashboard() {
  const identity = useIdentity(), originalExpiry = useRef(identity?.expires ?? 0), deadlines = useRef(new Map<string, number>()), now = useDisplayClock(), ops = useOPSLinks();
  const [cursor, setCursor] = useState<string | null>(null);
  const cases = useRemote<CasePage>('/viewable-addresses' + query(cursor), parseCasePage);
  const wallets = useRemote<OwnWallet[]>('/eth/addresses', ownWallets, undefined, true);
  for (const record of cases.data?.items ?? []) deadlines.current.set(record.caseId, Math.min(deadlines.current.get(record.caseId) ?? Infinity, originalExpiry.current, record.expiresAt));
  return <section className="space-y-5"><PageHeader title="Auditor" subtitle="Approved disclosure cases available to your current identity"/><p className="text-sm text-neutral-500">Access follows approved rules. Each permitted disclosure is checked and recorded without asking the client to approve it.</p>
    <DisclosurePanelPresentation title="Your wallets"><div className="p-4 space-y-3 text-sm"><Status {...wallets} />{wallets.data && <ul>{wallets.data.map(w => <li key={w.address} className="break-all"><Link className="text-primary hover:underline" to={'/addresses/' + w.address}><code>{w.address}</code></Link></li>)}</ul>}{ops.account && <a className="text-primary" href={ops.account} rel="noopener">Manage wallet links in OPS</a>}</div></DisclosurePanelPresentation>
    <DisclosurePanelPresentation title="Your cases"><div className="p-4 space-y-3 text-sm"><Status {...cases} />{cases.data && <><Table headings={['Reference', 'Purpose', 'Status', 'Expires', '']}>
      {cases.data.items.map(c => <tr key={c.caseId}><Cell>{c.caseReference}</Cell><Cell>{c.purpose}</Cell><Cell><CaseStatus status={displayStatus(c, deadlines.current.get(c.caseId)!, now)}/></Cell><Cell>{displayDisclosureTime(c.expiresAt)}</Cell><Cell><Link className="btn-secondary whitespace-nowrap" to={'/disclosures/cases/' + c.caseId}>Open case</Link></Cell></tr>)}
    </Table>{cases.data.items.length === 0 && <p>No cases on this page.</p>}<div className="flex flex-wrap gap-2"><button className="btn-secondary" disabled={!cases.data.nextCursor} onClick={() => setCursor(cases.data!.nextCursor)}>Next cases</button></div></>}<button className="btn-secondary" disabled={cases.loading} onClick={() => { setCursor(null); cases.reload(); }}>{cases.error ? 'Retry cases' : 'Refresh cases'}</button></div></DisclosurePanelPresentation>
    <p className="text-sm text-neutral-500">Cases are opened and revoked in the OPS console. Explorer shows the cases available to you and their permitted data.{ops.disclosures && <> <a className="text-primary" href={ops.disclosures} rel="noopener">Manage cases in the OPS console</a></>}</p>
  </section>;
}

export function DisclosureCaseV2() { const identity = useIdentity(), { caseId = '' } = useParams(); return identity ? <CasePanel key={identity.actor + identity.profile + identity.activation + caseId} caseId={caseId} /> : null; }
function CasePanel({ caseId }: { caseId: string }) {
  const identity = useIdentity(), originalExpiry = useRef(identity?.expires ?? 0), deadline = useRef(originalExpiry.current), now = useDisplayClock();
  const result = useRemote('/disclosure/cases/' + encodeURIComponent(caseId), parseDisclosureCase), [resource, setResource] = useState<DisclosureResource>();
  useEffect(() => { const refresh = () => { setResource(undefined); result.reload(); }; window.addEventListener('focus', refresh); return () => window.removeEventListener('focus', refresh); }, []);
  if (result.data) deadline.current = Math.min(deadline.current, result.data.expiresAt);
  const status = result.data ? displayStatus(result.data, deadline.current, now) : undefined;
  const available = status === 'open';
  const refresh = () => { setResource(undefined); result.reload(); };
  return <section className="space-y-5">
    <PageHeader title={result.data?.caseReference ?? 'Disclosure case'} subtitle="Access through an approved disclosure case"><Link className="btn-secondary" to="/disclosures">All disclosures</Link></PageHeader>
    <button className="btn-secondary" disabled={result.loading} onClick={refresh}>{result.error ? 'Retry case' : 'Refresh case'}</button>
    <Status {...result} />{result.data && <>
    <DisclosurePanelPresentation title="Case details"><div className="divide-y divide-neutral-100">
      <InfoRow label="Purpose" value={result.data.purpose} />
      <InfoRow label="Legal basis" value={result.data.legalBasis} />
      <InfoRow label="Status" value={<CaseStatus status={status!}/>} />
      <InfoRow label="Expires" value={displayDisclosureTime(result.data.expiresAt)} />
      <InfoRow label="Detail level" value={result.data.scope.level} />
      <InfoRow label="Approved rule" value={<code className="break-all">{result.data.ruleId}</code>} />
      <InfoRow label="Data organization" value={<code className="break-all">{result.data.dataOrganizationId}</code>} />
      <InfoRow label="Target actors" value={<ul className="space-y-1">{result.data.scope.targetActors.map(actor => <li key={actor}><code className="break-all">{actor}</code></li>)}</ul>} />
      <InfoRow label="Wallet limit" value={result.data.scope.addresses.mode === 'all-target-addresses' ? 'All eligible wallets of the target actors' : <ul className="space-y-1">{result.data.scope.addresses.values.map(address => <li key={address}><code className="break-all">{address}</code></li>)}</ul>} />
      <InfoRow label="Data time (inclusive)" value={<>{displayDisclosureTime(result.data.scope.dataTime.start)} – {displayDisclosureTime(result.data.scope.dataTime.end)}</>} />
      <InfoRow label="Permitted data" value={result.data.scope.resources.map(resource => labels[resource]).join(', ')} />
    </div></DisclosurePanelPresentation>
    {status === 'expired' && <p role="status" className="rounded-lg border border-warning-200 bg-warning-50 p-3 text-sm text-warning-700">Expired. The original case or application session deadline has passed. Data access through this case has ended.</p>}
    <div className="flex flex-wrap gap-2" role="group" aria-label="Case data">{result.data.scope.resources.map(r => <button className={resource === r ? 'btn-primary' : 'btn-secondary'} aria-pressed={resource === r} key={r} disabled={!available} onClick={() => setResource(r)}>{labels[r]}</button>)}</div>
    {resource && available && <ResourcePanel key={resource + result.data.version} record={result.data} resource={resource} sessionExpiresAt={deadline.current} />}
    <CaseAudit caseId={caseId} />
  </>}</section>;
}

interface ParsedRead { display: DataEnvelope; raw: unknown }
function ResourcePanel({ record, resource, addressId, sessionExpiresAt }: { record: DisclosureCase; resource: DisclosureResource; addressId?: string; sessionExpiresAt?: number }) {
  const identity = useIdentity(), originalExpiry = useRef(sessionExpiresAt ?? identity?.expires ?? 0), revision = useRef(0), live = useRef(true), pending = useRef<AbortController | null>(null);
  const [readView, setReadView] = useState<'list' | 'report'>(['addresses', 'transactions', 'activity_logs', 'events'].includes(resource) ? 'list' : 'report');
  const [target, setTarget] = useState(''), [from, setFrom] = useState(''), [through, setThrough] = useState('');
  const [state, setState] = useState<{ data?: ParsedRead; history: ParsedRead[]; index: number; trimmed: boolean; loading: boolean; error?: string }>({ history: [], index: 0, trimmed: false, loading: false });
  const clear = () => { ++revision.current; pending.current?.abort(); setState({ history: [], index: 0, trimmed: false, loading: false }); };
  const owned = () => !!identity && record.status === 'open' && record.recipientActorId === identity.actor && record.scope.resources.includes(resource) && appSession.snapshot().identity?.activation === identity.activation && appSession.snapshot().identity?.actor === identity.actor && Math.min(originalExpiry.current, record.expiresAt) > Date.now() / 1000;
  const read = async (cursor = '', view = readView) => {
    if (!owned()) { clear(); return; }
    const current = ++revision.current, abort = new AbortController(); pending.current?.abort(); pending.current = abort;
    setState(old => ({ ...old, data: undefined, loading: true, error: undefined, ...(!cursor ? { history: [], index: 0, trimmed: false } : {}) }));
    try {
      const narrowed = readNarrowing(record.scope, target, from, through);
      const body = JSON.stringify({ v: 1, resource, view, ...(view === 'list' ? { limit: 50, ...(cursor ? { cursor } : {}) } : {}), ...(addressId ? { addressId } : {}), ...narrowed.body });
      const endpoint = addressId && resource === 'transactions' ? `/grant/${record.caseId}/${addressId}/transactions${query(cursor || null)}` : resource === 'activity_logs' ? `/grant/${record.caseId}/activity${query(cursor || null)}` : `/disclosure/cases/${record.caseId}/read`;
      const raw = await appSession.disclosure<unknown>(endpoint, endpoint.includes('/grant/') ? { signal: abort.signal } : { method: 'POST', headers: { 'Content-Type': 'application/json' }, body, signal: abort.signal });
      if (!live.current || current !== revision.current) return;
      if (!owned()) { clear(); return; }
      const display = parseDisclosureData(raw, record.caseId, resource, { record, view, dataTime: narrowed.dataTime, limit: 50, sessionExpiresAt: originalExpiry.current });
      const data = { raw, display }, history = cursor ? [...state.history.slice(0, state.index + 1), data] : [data];
      setState({ data, history: history.slice(-10), index: Math.min(history.length, 10) - 1, trimmed: history.length > 10 || !!cursor && state.trimmed, loading: false });
    } catch (error) {
      if (live.current && current === revision.current) setState({ history: [], index: 0, trimmed: false, loading: false, error: failure(error) });
    }
  };
  useEffect(() => { live.current = true; void read(); return () => { live.current = false; ++revision.current; pending.current?.abort(); }; }, []);
  useEffect(() => {
    if (!state.history.length) return;
    const deadline = Math.min(originalExpiry.current, record.expiresAt, ...state.history.map(page => page.display.effectiveUntil));
    const timer = setTimeout(clear, Math.min(2147483647, Math.max(1, deadline * 1000 - Date.now())));
    return () => clearTimeout(timer);
  }, [state.history, record.expiresAt]);
  const cached = (index: number) => {
    const data = state.history[index];
    if (!owned() || !data || data.display.effectiveUntil <= Date.now() / 1000) { clear(); return; }
    setState(old => ({ ...old, index, data }));
  };
  const data = owned() ? state.data?.display : undefined, page = data?.view === 'list' ? data.result as DataPage<DataAddress | DataTransaction | DataActivity | DataEvent | DataFinancePage['items'][number]> : undefined;
  const download = () => {
    if (!state.data || !owned() || state.data.display.effectiveUntil <= Date.now() / 1000) { clear(); return; }
    const blob = new Blob([JSON.stringify(state.data.raw, null, 2)], { type: 'application/json' }), url = URL.createObjectURL(blob), a = document.createElement('a');
    try {
      if (!owned() || state.data.display.effectiveUntil <= Date.now() / 1000) { clear(); return; }
      a.href = url; a.download = `disclosure-${record.caseId}-${resource}-${data?.view === 'list' ? 'page' : 'summary'}.json`; a.click();
    } finally { URL.revokeObjectURL(url); }
  };
  const narrow = resource === 'events' || resource === 'compliance_report';
  return <section className="card p-5 space-y-3"><h3 className="text-lg font-medium">{resource === 'compliance_report' ? readView === 'list' ? 'Admission decisions' : 'Compliance summary report' : labels[resource]}</h3>
    {resource === 'events' && <p className="text-sm text-neutral-500">Events from transactions covered by this case, emitted by contracts attributed to the data organization. This covers transactions whose sender or recipient is a target wallet; events mentioning a target only in their payload are outside this population. {record.scope.level === 'full' ? 'Full Events reveals the whole event payload and may include other parties’ data.' : 'Topics, raw data and hashes are withheld at this privacy level.'}</p>}
    {resource === 'compliance_report' && <label>Compliance view<select aria-label="Compliance view" className="input mt-1" value={readView} disabled={state.loading} onChange={event => { clear(); const view = event.target.value as 'list' | 'report'; setReadView(view); void read('', view); }}><option value="report">Summary report</option><option value="list">Admission decisions</option></select></label>}
    {narrow && <fieldset className="space-y-3 rounded-lg border border-neutral-200 p-3"><legend>Narrow this read</legend><div className="grid gap-3 sm:grid-cols-3"><label>Target actor<select aria-label="Target actor" className="input mt-1" value={target} onChange={event => { clear(); setTarget(event.target.value); }}><option value="">All targets in this case</option>{record.scope.targetActors.map(actor => <option key={actor} value={actor}>{actor}</option>)}</select></label><label>From (UTC, inclusive)<input aria-label="From (UTC, inclusive)" type="datetime-local" step="1" className="input mt-1" value={from} onChange={event => { clear(); setFrom(event.target.value); }} /></label><label>Through (UTC, inclusive)<input aria-label="Through (UTC, inclusive)" type="datetime-local" step="1" className="input mt-1" value={through} onChange={event => { clear(); setThrough(event.target.value); }} /></label></div><button className="btn-secondary" disabled={state.loading} onClick={() => void read()}>Read permitted data</button></fieldset>}
    <Status {...state} />{!data && state.error && <button className="btn-secondary" disabled={state.loading || !owned()} onClick={() => void read()}>Try again</button>}{data && <><p>{data.coverage.status === 'RETAINED_AT_READ' ? 'These results cover retained records available when the request was prepared.' : 'These results cover recorded activity up to the selected audit snapshot.'} Prepared {displayDisclosureTime(data.coverage.preparedAt)}. Available in this session until {displayDisclosureTime(Math.min(data.effectiveUntil, originalExpiry.current))}.</p>
    {resource === 'addresses' && page && <ul>{(page.items as DataAddress[]).map(a => <li key={a.addressId}><Link className="text-primary hover:underline break-all" to={`/disclosures/cases/${record.caseId}/addresses/${a.addressId}`}>{a.display}</Link>{a.isMine ? ' · Your wallet' : ''}</li>)}</ul>}
    {resource === 'transactions' && page && <><DisclosureBanner record={record} envelope={data} expires={originalExpiry.current}/><DisclosureTransactionRows rows={page.items as DataTransaction[]} record={record} addressId={addressId} /></>}
    {resource === 'events' && page && <DisclosureEventCards rows={page.items as DataEvent[]} level={record.scope.level} />}
    {resource === 'activity_logs' && page && <Table headings={['Time', 'Method', 'Status', 'Actor']}>{(page.items as DataActivity[]).map(a => <tr key={a.recordId}><Cell>{displayDisclosureTime(a.time)}</Cell><Cell>{a.method}</Cell><Cell>{a.statusCode}</Cell><Cell>{a.actorId}</Cell></tr>)}</Table>}
    {resource === 'activity_summary' && <Summary data={data.result as DataSummary} />}
    {resource === 'sanctions_report' && <Sanctions data={data.result as DataSanctions} />}
    {resource === 'compliance_report' && data.view === 'report' && <><Compliance data={data.result as DataCompliance} /><button className="btn-secondary" onClick={() => { clear(); setReadView('list'); void read('', 'list'); }}>View admission decisions</button></>}
    {resource === 'compliance_report' && page && <><p>Matching retained admission decisions: <strong>{(data.result as DataFinancePage).matchingRetainedCount}</strong> as of <time>{(data.result as DataFinancePage).observedAt}</time>. Each page is a live retained read; counts can change.</p><Evidence rows={page.items as DataFinancePage['items']} /></>}
    {page && page.items.length === 0 && <p>{resource === 'events' ? 'No eligible events on this page.' : 'No records on this page.'}</p>}
    {page && <p className="text-xs text-neutral-500">{state.trimmed ? 'Earlier pages were released; the latest 10 pages are kept in this tab.' : 'Up to 10 loaded pages are kept in this tab until expiry.'} Previous shows an already loaded page.</p>}
    <div className="flex flex-wrap gap-2"><button className="btn-secondary" onClick={() => void read()}>Refresh results</button>{page && <><button className="btn-secondary" disabled={state.index === 0} onClick={() => cached(state.index - 1)}>Previous page</button><button className="btn-secondary" disabled={!page.nextCursor && state.index + 1 >= state.history.length} onClick={() => { if (state.index + 1 < state.history.length) cached(state.index + 1); else if (page.nextCursor) void read(page.nextCursor); }}>{resource === 'events' && page.items.length === 0 ? 'Continue' : 'Next page'}</button></>}<button className="btn-secondary" onClick={download}>{page ? 'Download this page' : 'Download summary report'}</button></div>
  </>}</section>;
}
function Evidence({ rows }: { rows: DataFinancePage['items'] }) { return <Table headings={['Time', 'Check', 'Decision', 'Mode', 'Coverage']}>{rows.map(e => <tr key={e.id}><Cell>{displayDisclosureTime(e.time)}</Cell><Cell>{e.kind}</Cell><Cell>{e.decision}</Cell><Cell>{e.monitored ? 'Monitor' : 'Enforce'}</Cell><Cell>{e.coverage}</Cell></tr>)}</Table>; }

function Summary({ data }: { data: DataSummary }) { return <><p>Total {data.total} · Successful {data.successful} · Failed {data.failed}</p><Table headings={['Method', 'Total', 'Successful', 'Failed']}>{data.methodBreakdown.map(m => <tr key={m.method}><Cell>{m.method}</Cell><Cell>{m.total}</Cell><Cell>{m.successful}</Cell><Cell>{m.failed}</Cell></tr>)}</Table></>; }
function Sanctions({ data }: { data: DataSanctions }) { return <><p>{data.status === 'hit' ? 'Approved-list match found' : data.status === 'clear' ? 'No approved-list match in the checked addresses' : 'No eligible addresses to check'} · {data.scopedAddressCount} addresses · Checked {displayDisclosureTime(data.checkedAt)}</p><ul>{data.matches.map(m => <li key={m.sourceId}>{m.address.display}{m.reason ? ` · ${m.reason}` : ''}</li>)}</ul></>; }
function Compliance({ data }: { data: DataCompliance }) { return <div className="space-y-3"><Summary data={data.activity} /><Sanctions data={data.sanctions} /><p>KYC: not evaluated by this report.</p><p>Matching retained admission decisions: <strong>{data.finance.matchingRetainedCount}</strong> as of <time>{data.finance.observedAt}</time>. This summary includes aggregate counts. Open admission decisions to read individual records with these same filters.</p></div>; }
function CaseAudit({ caseId }: { caseId: string }) {
  const [cursor, setCursor] = useState<string | null>(null), result = useRemote(`/disclosure/cases/${caseId}/audit${query(cursor)}`, value => { const v = value as { items: { eventId: string; time: number; action: string; outcome: string }[]; nextCursor: string }; if (!v || !Array.isArray(v.items) || v.items.length > 100 || typeof v.nextCursor !== 'string') throw Error('Invalid case history'); return v; });
  return <details className="card p-5"><summary className="cursor-pointer font-medium text-primary">Case history</summary><Status {...result} />
    <div className="my-3 flex flex-wrap gap-2"><button className="btn-secondary" disabled={result.loading} onClick={result.reload}>{result.error ? 'Retry history' : 'Refresh history'}</button>{cursor && <button className="btn-secondary" disabled={result.loading} onClick={() => setCursor(null)}>Restart history</button>}</div>
    {result.data && <><Table headings={['Time', 'Action', 'Outcome']}>{result.data.items.map(e => <tr key={e.eventId}><Cell>{displayDisclosureTime(e.time)}</Cell><Cell>{e.action}</Cell><Cell>{e.outcome}</Cell></tr>)}</Table><button className="btn-secondary mt-3" disabled={!result.data.nextCursor} onClick={() => setCursor(result.data!.nextCursor)}>Next history page</button></>}</details>;
}

export function DisclosureAddressV2() { const identity = useIdentity(), { caseId = '', addressId = '' } = useParams(); return identity ? <AddressPanel key={identity.actor + identity.profile + identity.activation + caseId + addressId} caseId={caseId} addressId={addressId} /> : null; }
function AddressPanel({ caseId, addressId }: { caseId: string; addressId: string }) {
  const identity=useIdentity(), originalExpiry=useRef(identity?.expires??0), deadline=useRef(originalExpiry.current), revision=useRef(0), pending=useRef<AbortController|undefined>(undefined), timer=useRef<ReturnType<typeof setTimeout>|undefined>(undefined);
  const [version,setVersion]=useState(0), [state,setState]=useState<{record?:DisclosureCase;data?:DataEnvelope;loading:boolean;error?:string}>({loading:true});
  const current=()=>!!identity&&appSession.snapshot().identity?.activation===identity.activation&&appSession.snapshot().identity?.actor===identity.actor&&appSession.snapshot().identity?.profile===identity.profile&&deadline.current>Date.now()/1000;
  // Removing record/data synchronously also unmounts and aborts its child list.
  const refresh=()=>{++revision.current;pending.current?.abort();setState({loading:true});setVersion(value=>value+1);};
  useEffect(()=>{window.addEventListener('focus',refresh);return()=>window.removeEventListener('focus',refresh);},[]);
  useEffect(()=>{
    const owned=++revision.current, abort=new AbortController();pending.current=abort;let live=true;
    const check=()=>{if(!live||owned!==revision.current||abort.signal.aborted||!current())throw Error('The original disclosure context expired or changed.');};
    const arm=()=>{if(timer.current)clearTimeout(timer.current);timer.current=setTimeout(()=>{++revision.current;abort.abort();setState({loading:false,error:'The original disclosure access expired. Return to the case to request current data.'});},Math.max(1,Math.min(2147483647,deadline.current*1000-Date.now())));};
    setState({loading:true});arm();
    void(async()=>{
      try{
        check();const rawRecord=await appSession.disclosure<unknown>('/disclosure/cases/'+encodeURIComponent(caseId),{signal:abort.signal});check();
        const record=parseDisclosureCase(rawRecord);
        if(record.caseId!==caseId||record.status!=='open'||record.recipientActorId!==identity?.actor||!record.scope.resources.includes('addresses'))throw Error('This case no longer permits disclosed address reads.');
        deadline.current=Math.min(deadline.current,record.expiresAt);check();arm();
        const raw=await appSession.disclosure<unknown>(`/grant/${caseId}/resolve/${encodeURIComponent(addressId)}`,{signal:abort.signal});check();
        const data=parseDisclosureData(raw,caseId,'addresses',{record,view:'resolve',sessionExpiresAt:originalExpiry.current}),address=(data.result as {item:DataAddress}).item;
        // A previous rendering key may authorize the request alias; Go returns
        // the active-key alias. Scope is checked by the case-bound endpoint.
        if(address.address&&record.scope.addresses.mode==='list'&&!record.scope.addresses.values.includes(address.address))throw Error('The address does not match the requested case scope.');
        deadline.current=Math.min(deadline.current,data.effectiveUntil);check();arm();setState({record,data,loading:false});
      }catch(error){if(live&&owned===revision.current&&!abort.signal.aborted)setState({loading:false,error:failure(error)});}
    })();
    return()=>{live=false;++revision.current;abort.abort();if(timer.current)clearTimeout(timer.current);};
  },[version,identity?.activation,identity?.actor,identity?.profile,caseId,addressId]);
  const data=current()?state.data:undefined,address=data?(data.result as {item:DataAddress}).item:undefined;
  return <section className="space-y-5"><PageHeader title="Disclosed Address" subtitle="Address data available through this case"><Link className="btn-secondary" to={'/disclosures/cases/'+caseId}>Back to case</Link></PageHeader><button className="btn-secondary" onClick={refresh}>Refresh case and address</button><Status {...state}/>{address&&state.record&&data&&<><DisclosureBanner record={state.record} envelope={data} expires={deadline.current}/><DisclosurePanelPresentation title="Address"><InfoRow label="Address" value={<code className="break-all">{address.display}</code>}/></DisclosurePanelPresentation>{state.record.scope.resources.includes('transactions')&&<ResourcePanel record={state.record} resource="transactions" addressId={addressId} sessionExpiresAt={deadline.current}/>}</>}</section>;
}

export function DisclosureTransactionV2() { const identity = useIdentity(), { caseId = '', addressId = '', hash = '' } = useParams(); return identity ? <TransactionPanel key={identity.actor + identity.profile + identity.activation + caseId + addressId + hash} caseId={caseId} addressId={addressId} hash={hash} /> : null; }
function TransactionPanel({ caseId, addressId, hash }: { caseId: string; addressId: string; hash: string }) {
  const identity=useIdentity(), originalExpiry=useRef(identity?.expires??0), deadline=useRef(originalExpiry.current), revision=useRef(0), pending=useRef<AbortController|undefined>(undefined), timer=useRef<ReturnType<typeof setTimeout>|undefined>(undefined);
  const [version,setVersion]=useState(0), [state,setState]=useState<{record?:DisclosureCase;data?:DataEnvelope;loading:boolean;error?:string}>({loading:true});
  const current=()=>!!identity&&appSession.snapshot().identity?.activation===identity.activation&&appSession.snapshot().identity?.actor===identity.actor&&appSession.snapshot().identity?.profile===identity.profile&&deadline.current>Date.now()/1000;
  const refresh=()=>{++revision.current;pending.current?.abort();setState({loading:true});setVersion(value=>value+1);};
  useEffect(()=>{window.addEventListener('focus',refresh);return()=>window.removeEventListener('focus',refresh);},[]);
  useEffect(()=>{
    const owned=++revision.current, abort=new AbortController();pending.current=abort;let live=true;
    const check=()=>{if(!live||owned!==revision.current||abort.signal.aborted||!current())throw Error('The original disclosure context expired or changed.');};
    const arm=()=>{if(timer.current)clearTimeout(timer.current);timer.current=setTimeout(()=>{++revision.current;abort.abort();setState({loading:false,error:'The original disclosure access expired. Return to the case to request current data.'});},Math.max(1,Math.min(2147483647,deadline.current*1000-Date.now())));};
    setState({loading:true});arm();
    void(async()=>{
      try{
        check();const rawRecord=await appSession.disclosure<unknown>('/disclosure/cases/'+encodeURIComponent(caseId),{signal:abort.signal});check();
        const record=parseDisclosureCase(rawRecord);
        if(record.caseId!==caseId||record.status!=='open'||record.recipientActorId!==identity?.actor||record.scope.level!=='full'||!record.scope.resources.includes('transactions'))throw Error('This case no longer permits full transaction details.');
        deadline.current=Math.min(deadline.current,record.expiresAt);check();arm();
        const raw=await appSession.disclosure<unknown>(`/grant/${caseId}/${encodeURIComponent(addressId)}/transactions/${encodeURIComponent(hash)}`,{signal:abort.signal});check();
        const data=parseDisclosureData(raw,caseId,'transactions',{record,view:'detail',sessionExpiresAt:originalExpiry.current}),tx=(data.result as {item:DataTransaction}).item;
        // Go selects a representative target-wallet alias (sender first), which may
        // differ from the authorized recipient alias in the requested endpoint.
        if(tx.transactionHash!==hash||tx.blockTime<record.scope.dataTime.start||tx.blockTime>record.scope.dataTime.end||record.scope.addresses.mode==='list'&&!record.scope.addresses.values.includes(tx.from)&&!record.scope.addresses.values.includes(tx.to??''))throw Error('The transaction does not match the requested case scope.');
        deadline.current=Math.min(deadline.current,data.effectiveUntil);check();arm();setState({record,data,loading:false});
      }catch(error){if(live&&owned===revision.current&&!abort.signal.aborted)setState({loading:false,error:failure(error)});}
    })();
    return()=>{live=false;++revision.current;abort.abort();if(timer.current)clearTimeout(timer.current);};
  },[version,identity?.activation,identity?.actor,identity?.profile,caseId,addressId,hash]);
  const data=current()?state.data:undefined,tx=data?(data.result as {item:DataTransaction}).item:undefined;
  return <section className="space-y-5"><PageHeader title="Transaction Details" subtitle="Transaction data available through this case"><Link className="btn-secondary" to={`/disclosures/cases/${caseId}`}>Back to case</Link></PageHeader><button className="btn-secondary" onClick={refresh}>Refresh case and transaction</button><Status {...state}/>{tx&&state.record&&data&&<><DisclosureBanner record={state.record} envelope={data} expires={deadline.current}/><DisclosureTransactionDetail tx={tx}/></>}</section>;
}
