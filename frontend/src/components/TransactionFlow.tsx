import { createContext, useContext, useEffect, useMemo, useRef, useState } from 'react';
import { ChevronLeft, ChevronRight, Info } from 'lucide-react';
import type { FlowParticipant, FlowStep, TransactionFlow as Flow } from '../lib/api';
import { Link, useSearchParams } from 'react-router-dom';
import { AddressLink } from './AddressLink';
import { Tooltip, TooltipContent, TooltipTrigger } from './ui/tooltip';
import { arrowLabel, callBars, clampIndex, splitStepText, isTechnical, lanesFor, stepTone, TONE_LABEL, visibleSteps, type StepTone } from '../lib/txFlow';

// Flow tab: the transaction drawn as a sequence diagram (one lane per address, one
// row per step) with a Back/Next walkthrough that explains the current step in plain
// words. The steps and their text come from the backend (GET /transactions/{hash}/flow).

// Lanes share the card's width with the caption column (each row's sentence),
// between these bounds; past the minimum the diagram scrolls sideways under the
// caption column, which stays in place.
const LANE_MIN_W = 140;
const LANE_MAX_W = 200;
const ROW_H = 40;
const PAD_Y = 12;
// Left gutter for the step numbers.
const GUTTER = 44;
// Room right of a lane for an event label drawn beside its dot.
const LABEL_ROOM = 150;
// The caption column shows on cards at least this wide; narrower cards rely on the
// walkthrough card above.
const CAPTION_MIN_W = 380;
const CAPTION_FROM_CARD_W = 640;
// Call bars: width, and the shift of a bar nested on the same lane.
const BAR_W = 6;
const BAR_NEST = 4;

// diagramLayout fits n lanes and, on a wide card, the caption column.
function diagramLayout(n: number, cardW: number) {
  const lanes = Math.max(n, 1);
  const caption = cardW >= CAPTION_FROM_CARD_W;
  const room = cardW - GUTTER - LABEL_ROOM / 2 - (caption ? CAPTION_MIN_W : 0);
  const laneW = Math.min(LANE_MAX_W, Math.max(LANE_MIN_W, room / lanes));
  // The last lane's event labels need LABEL_ROOM right of its centre.
  const lanesW = GUTTER + lanes * laneW + Math.max(0, LABEL_ROOM - laneW / 2) + 8;
  const captionW = caption ? Math.max(CAPTION_MIN_W, cardW - lanesW) : 0;
  return { laneW, lanesW, captionW, width: Math.max(cardW, lanesW + captionW) };
}

const TONE_STROKE: Record<StepTone, string> = {
  call: 'stroke-primary',
  read: 'stroke-neutral-400',
  delegate: 'stroke-neutral-400',
  money: 'stroke-success-600 dark:stroke-success-500',
  create: 'stroke-primary',
  event: 'stroke-warning-600 dark:stroke-warning-500',
  failed: 'stroke-error-600 dark:stroke-error-500',
  undone: 'stroke-neutral-300',
};

// Status colours are fixed hex values, so each needs its own dark-mode shade to stay
// readable on the dark card; neutrals flip by themselves.
const TONE_TEXT: Record<StepTone, string> = {
  call: 'fill-primary',
  read: 'fill-neutral-500',
  delegate: 'fill-neutral-500',
  money: 'fill-success-600 dark:fill-success-500',
  create: 'fill-primary',
  event: 'fill-warning-700 dark:fill-warning-500',
  failed: 'fill-error-600 dark:fill-error-500',
  undone: 'fill-neutral-400',
};

// Same light/dark pairs as the shared .badge-* classes in index.css (neutrals flip by
// themselves in dark mode, so they carry no dark: overrides there or here).
const TONE_BADGE: Record<StepTone, string> = {
  call: 'bg-primary-50 dark:bg-primary-900/20 text-primary-600 dark:text-primary-400',
  read: 'bg-neutral-100 text-neutral-600',
  delegate: 'bg-neutral-100 text-neutral-600',
  money: 'bg-success-50 dark:bg-success-500/10 text-success-700 dark:text-success-500',
  create: 'bg-primary-50 dark:bg-primary-900/20 text-primary-600 dark:text-primary-400',
  event: 'bg-warning-50 dark:bg-warning-500/10 text-warning-700 dark:text-warning-500',
  failed: 'bg-error-50 dark:bg-error-500/10 text-error-700 dark:text-error-500',
  undone: 'bg-neutral-100 text-neutral-500',
};

type View = 'diagram' | 'list';

export function TransactionFlow({ flow }: { flow: Flow }) {
  const technicalCount = useMemo(() => flow.steps.filter(isTechnical).length, [flow.steps]);
  // Where the reader is (view, technical steps, step) lives in the URL, so Back from a
  // linked page, or a shared link, opens the flow at the same place. The list reads as
  // sentences, so it is the default; the diagram is the picture.
  const [params, setParams] = useSearchParams();
  // The URL as last written: the router hands updaters the last rendered URL, so two
  // updates before a render (a held arrow key) would otherwise both start from it.
  const latest = useRef(params);
  useEffect(() => {
    latest.current = params;
  }, [params]);
  const view: View = params.get('view') === 'diagram' ? 'diagram' : 'list';
  const showTechnical = params.get('technical') === '1';
  const current = Math.max(0, (parseInt(params.get('step') ?? '1', 10) || 1) - 1);
  // `move` steps from the step in the URL at the time of the update, so quick clicks or
  // a held arrow key all count.
  const update = (change: { view?: View; technical?: boolean; step?: number; move?: number; total?: number }) =>
    setParams(() => {
      const n = new URLSearchParams(latest.current);
      if (change.view !== undefined) {
        if (change.view === 'list') n.delete('view');
        else n.set('view', change.view);
      }
      if (change.technical !== undefined) {
        if (change.technical) n.set('technical', '1');
        else n.delete('technical');
      }
      let step = change.step;
      if (change.move !== undefined) {
        const now = clampIndex((parseInt(n.get('step') ?? '1', 10) || 1) - 1, change.total ?? 0);
        step = clampIndex(now + change.move, change.total ?? 0);
      }
      if (step !== undefined) {
        if (step <= 0) n.delete('step');
        else n.set('step', String(step + 1));
      }
      latest.current = n;
      return n;
    }, { replace: true });
  const setView = (v: View) => update({ view: v });
  const setCurrent = (i: number) => update({ step: i });
  const steps = useMemo(() => visibleSteps(flow.steps, showTechnical), [flow.steps, showTechnical]);
  const lanes = useMemo(() => lanesFor(steps, flow.participants), [steps, flow.participants]);
  const idx = clampIndex(current, steps.length);
  const step = steps[idx];

  // Keep the same step selected when technical steps are shown or hidden.
  const toggleTechnical = () => {
    const keep = step?.index;
    const next = visibleSteps(flow.steps, !showTechnical);
    const pos = next.findIndex((s) => s.index >= (keep ?? 0));
    update({ technical: !showTechnical, step: pos < 0 ? next.length - 1 : pos });
  };

  const go = (d: number) => update({ move: d, total: steps.length });
  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowRight' || e.key === 'ArrowDown') {
      e.preventDefault();
      go(1);
    } else if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') {
      e.preventDefault();
      go(-1);
    }
  };

  const [hovered, setHovered] = useState<string | null>(null);

  const byAddress = useMemo(() => {
    const m = new Map<string, FlowParticipant>();
    for (const p of flow.participants) m.set(p.address.toLowerCase(), p);
    return m;
  }, [flow.participants]);

  return (
    <HoverContext.Provider value={{ hovered, setHovered }}>
    <div className="space-y-4" data-testid="tx-flow" onKeyDown={onKeyDown}>
      <div className="card p-4 space-y-2">
        <p className="text-sm text-neutral-800" data-testid="flow-summary">{flow.summary}</p>
        {(flow.notes ?? []).map((n) => (
          <p key={n} className="flex items-start gap-1.5 text-xs text-neutral-500">
            <Info className="w-3.5 h-3.5 mt-0.5 shrink-0" />
            <span>{n}</span>
          </p>
        ))}
      </div>

      {step && (
        <Walkthrough
          step={step}
          position={idx}
          total={steps.length}
          currency={flow.currency}
          byAddress={byAddress}
          onBack={() => go(-1)}
          onNext={() => go(1)}
        />
      )}

      <div className="flex flex-wrap items-center gap-3 text-sm">
        <div className="inline-flex rounded-md border border-neutral-200 overflow-hidden" role="group" aria-label="Flow view">
          {(['list', 'diagram'] as const).map((v) => (
            <button
              key={v}
              type="button"
              onClick={() => setView(v)}
              aria-pressed={view === v}
              data-testid={`flow-view-${v}`}
              className={`px-3 py-1 capitalize ${view === v ? 'bg-primary-50 dark:bg-primary-900/20 text-primary-600 dark:text-primary-400 font-medium' : 'text-neutral-600 hover:bg-neutral-50'}`}
            >
              {v}
            </button>
          ))}
        </div>
        {technicalCount > 0 && (
          <label
            className="inline-flex items-center gap-2 text-neutral-600 cursor-pointer select-none"
            title="Read-only calls change nothing. Code delegation is a contract running another contract's code for itself, for example behind a proxy."
          >
            <input type="checkbox" checked={showTechnical} onChange={toggleTechnical} data-testid="flow-show-technical" />
            Show technical steps ({technicalCount})
          </label>
        )}
      </div>

      {view === 'diagram' ? (
        <div className="space-y-2">
          <Legend steps={steps} />
          <SequenceDiagram steps={steps} lanes={lanes} current={idx} currency={flow.currency} byAddress={byAddress} onSelect={setCurrent} />
        </div>
      ) : (
        <StepList steps={steps} current={idx} byAddress={byAddress} onSelect={setCurrent} />
      )}
    </div>
    </HoverContext.Provider>
  );
}

// The address under the pointer (lower case), if any. Hovering an address in a
// sentence or a lane header marks it everywhere and fades the steps without it.
const HoverContext = createContext<{ hovered: string | null; setHovered: (a: string | null) => void }>({
  hovered: null,
  setHovered: () => {},
});

function involves(step: FlowStep, address: string): boolean {
  return [step.from, step.to, step.token?.address].some((a) => a?.toLowerCase() === address);
}

// Opacity for a step while an address is hovered: full when it involves that address.
function fadeFor(step: FlowStep, hovered: string | null): string {
  return hovered && !involves(step, hovered) ? 'opacity-30' : '';
}

const MARK = 'bg-warning-100 dark:bg-warning-500/25 rounded-sm';

const KIND_LABEL: Record<string, string> = { account: 'Account', contract: 'Contract', token: 'Token' };

// The participant behind an address, for names and hover details.
type ByAddress = Map<string, FlowParticipant>;

// StepText renders a step's sentence with its addresses linked and its function or
// event explained on hover. Links open in a new tab, so the flow stays where it was,
// and a click on one does not also select the row.
function StepText({ step, byAddress }: { step: FlowStep; byAddress: ByAddress }) {
  const { hovered, setHovered } = useContext(HoverContext);
  const parts = splitStepText(step, (a) => {
    const p = byAddress.get(a.toLowerCase());
    return p && !p.label.startsWith('0x') ? p.label : undefined;
  });
  return (
    <>
      {parts.map((part, i) => {
        if (part.kind === 'text') return <span key={i}>{part.text}</span>;
        if (part.kind === 'address') {
          const p = byAddress.get(part.address.toLowerCase());
          return (
            <Tooltip key={i}>
              <TooltipTrigger asChild>
                <Link
                  to={`/address/${part.address}`}
                  target="_blank"
                  rel="noopener noreferrer"
                  onClick={(e) => e.stopPropagation()}
                  onMouseEnter={() => setHovered(part.address.toLowerCase())}
                  onMouseLeave={() => setHovered(null)}
                  onFocus={() => setHovered(part.address.toLowerCase())}
                  onBlur={() => setHovered(null)}
                  className={`text-primary-600 dark:text-primary-400 hover:underline ${hovered === part.address.toLowerCase() ? MARK : ''}`}
                  data-hovered={hovered === part.address.toLowerCase() || undefined}
                  data-testid="flow-text-address"
                >
                  {part.text}
                </Link>
              </TooltipTrigger>
              <TooltipContent className="max-w-sm">
                {p && !p.label.startsWith('0x') && <div className="font-medium">{p.label}</div>}
                <div className="text-zinc-400">
                  {KIND_LABEL[p?.kind ?? ''] ?? 'Address'}{p?.verified ? ' · verified' : p?.kind === 'contract' ? ' · not verified' : ''}
                </div>
                <div className="font-mono break-all">{part.address}</div>
              </TooltipContent>
            </Tooltip>
          );
        }
        return (
          <Tooltip key={i}>
            <TooltipTrigger asChild>
              <span
                tabIndex={0}
                className="underline decoration-dotted underline-offset-2 cursor-help"
                data-testid="flow-text-method"
              >
                {part.text}
              </span>
            </TooltipTrigger>
            <TooltipContent className="max-w-sm">
              <MethodDetails step={step} />
            </TooltipContent>
          </Tooltip>
        );
      })}
    </>
  );
}

// What the hover over a function or event says: its signature and arguments, or why
// it could not be decoded.
function MethodDetails({ step }: { step: FlowStep }) {
  const isEvent = step.kind === 'event';
  const what = isEvent ? 'Event' : 'Function';
  if (!step.signature && !step.decoded) {
    return (
      <div className="space-y-1">
        <div className="font-medium">{what} not decoded</div>
        <div className="text-zinc-400">The contract is not verified, so only its {isEvent ? 'topic' : 'selector'} is known.</div>
        <div className="font-mono break-all">{step.method}</div>
      </div>
    );
  }
  const args = step.args ?? [];
  return (
    <div className="space-y-1">
      <div className="text-zinc-400">{what}{step.decoded === 'common' ? ' (standard signature)' : ''}</div>
      <div className="font-mono break-all">{step.signature ?? step.method}</div>
      {args.length > 0 && (
        <ul className="font-mono space-y-0.5">
          {args.slice(0, 6).map((a, i) => (
            <li key={`${a.name}-${i}`} className="break-all">
              <span className="text-zinc-400">{a.name || `arg${i}`}:</span>{' '}
              {a.value ? (a.value.length > 48 ? `${a.value.slice(0, 47)}…` : a.value) : <span className="italic text-zinc-400">not decoded</span>}
            </li>
          ))}
          {args.length > 6 && <li className="text-zinc-400">and {args.length - 6} more</li>}
        </ul>
      )}
    </div>
  );
}

function Walkthrough({
  step, position, total, currency, byAddress, onBack, onNext,
}: {
  step: FlowStep;
  position: number;
  total: number;
  currency: string;
  byAddress: Map<string, FlowParticipant>;
  onBack: () => void;
  onNext: () => void;
}) {
  const tone = stepTone(step);
  // A name worth showing beside the address: a contract name or token symbol, not
  // the short address the link already shows.
  const who = (a: string) => {
    const p = byAddress.get(a.toLowerCase());
    return p && !p.label.startsWith('0x') ? p : undefined;
  };
  return (
    <div className="card p-4 space-y-3" data-testid="flow-walkthrough">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs text-neutral-500" data-testid="flow-position">
          Step {position + 1} of {total}
        </span>
        <div className="flex gap-2">
          <button type="button" className="btn btn-secondary px-3 py-1" onClick={onBack} disabled={position === 0} data-testid="flow-back">
            <ChevronLeft className="w-4 h-4" /> Back
          </button>
          <button type="button" className="btn btn-primary px-3 py-1" onClick={onNext} disabled={position >= total - 1} data-testid="flow-next">
            Next <ChevronRight className="w-4 h-4" />
          </button>
        </div>
      </div>

      <div aria-live="polite">
        <span className={`inline-block text-xs px-2 py-0.5 rounded font-medium mb-2 ${TONE_BADGE[tone]}`}>{TONE_LABEL[tone]}</span>
        <p className="text-base text-neutral-900 break-words" data-testid="flow-step-text"><StepText step={step} byAddress={byAddress} /></p>
      </div>

      <dl className="grid grid-cols-[auto,1fr] gap-x-3 gap-y-1 text-sm">
        {step.from && (
          <>
            <dt className="text-neutral-500">{step.kind === 'event' ? 'Emitted by' : 'From'}</dt>
            <dd className="min-w-0"><AddressLink address={step.from} label={who(step.from)?.label} chars={6} /></dd>
          </>
        )}
        {step.to && step.kind !== 'event' && (
          <>
            <dt className="text-neutral-500">To</dt>
            <dd className="min-w-0"><AddressLink address={step.to} label={who(step.to)?.label} chars={6} /></dd>
          </>
        )}
        {step.signature && (
          <>
            <dt className="text-neutral-500">{step.kind === 'event' ? 'Event' : 'Function'}</dt>
            <dd className="font-mono text-xs break-all text-neutral-700 self-center">{step.signature}</dd>
          </>
        )}
        {!step.signature && step.method && step.kind !== 'token_transfer' && (
          <>
            <dt className="text-neutral-500">{step.kind === 'event' ? 'Event topic' : 'Selector'}</dt>
            <dd className="font-mono text-xs break-all text-neutral-700 self-center">{step.method}</dd>
          </>
        )}
        {step.value && (
          <>
            <dt className="text-neutral-500">Value</dt>
            <dd className="font-mono text-xs self-center">{step.amount} {currency}</dd>
          </>
        )}
        {step.token && (
          <>
            <dt className="text-neutral-500">Token</dt>
            <dd className="min-w-0"><AddressLink address={step.token.address} label={step.token.symbol} chars={6} /></dd>
          </>
        )}
      </dl>

      {step.args && step.args.length > 0 && (
        <div className="space-y-1">
          <div className="text-xs text-neutral-500">Arguments</div>
          <ul className="code-block p-2 text-xs space-y-0.5">
            {step.args.map((a, i) => (
              <li key={`${a.name}-${i}`} className="break-all">
                <span className="text-neutral-500">{a.name || `arg${i}`}</span>
                <span className="text-neutral-400"> ({a.type})</span>: {a.value || <span className="italic text-neutral-400">not decoded</span>}
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

// Legend for the diagram's marks; only the kinds present in the shown steps.
function Legend({ steps }: { steps: FlowStep[] }) {
  const tones = new Set(steps.map(stepTone));
  const hasBars = callBars(steps).length > 0;
  const item = (key: string, mark: React.ReactNode, label: string) => (
    <span key={key} className="inline-flex items-center gap-1.5">
      <svg width="26" height="12" aria-hidden="true">{mark}</svg>
      {label}
    </span>
  );
  const arrow = (tone: StepTone, dashed = false) => (
    <>
      <line x1="1" x2="20" y1="6" y2="6" className={TONE_STROKE[tone]} strokeWidth="1.5" strokeDasharray={dashed ? '4 2' : undefined} />
      <path d="M19,2 L25,6 L19,10 z" className={TONE_TEXT[tone]} />
    </>
  );
  const items: React.ReactNode[] = [];
  if (tones.has('call') || tones.has('create')) items.push(item('call', arrow('call'), 'Call'));
  if (tones.has('money')) items.push(item('money', arrow('money'), 'Transfer'));
  if (tones.has('read') || tones.has('delegate')) items.push(item('read', arrow('read', true), 'Read-only or runs other code'));
  if (tones.has('event')) items.push(item('event', <circle cx="13" cy="6" r="4.5" className={TONE_TEXT.event} />, 'Event'));
  if (tones.has('failed')) items.push(item('failed', arrow('failed'), 'Failed'));
  if (tones.has('undone')) items.push(item('undone', arrow('undone'), 'Undone by a failure'));
  if (hasBars) items.push(item('bar', <rect x="10" y="0" width={BAR_W} height="12" rx="1.5" className="fill-neutral-200 stroke-neutral-300" />, 'Call still running'));
  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-neutral-500" data-testid="flow-legend">
      {items}
    </div>
  );
}

function SequenceDiagram({
  steps, lanes, current, currency, byAddress, onSelect,
}: {
  steps: FlowStep[];
  lanes: FlowParticipant[];
  current: number;
  currency: string;
  byAddress: ByAddress;
  onSelect: (i: number) => void;
}) {
  const laneIndex = useMemo(() => {
    const m = new Map<string, number>();
    lanes.forEach((l, i) => m.set(l.address.toLowerCase(), i));
    return m;
  }, [lanes]);
  const { hovered, setHovered } = useContext(HoverContext);
  const scrollRef = useRef<HTMLDivElement>(null);
  // Follow the card's width so the lanes and captions use the space they have.
  const [cardW, setCardW] = useState(0);
  useEffect(() => {
    const box = scrollRef.current;
    if (!box) return;
    setCardW(box.clientWidth);
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(() => setCardW(box.clientWidth));
    ro.observe(box);
    return () => ro.disconnect();
  }, []);
  const { laneW, lanesW, captionW, width } = diagramLayout(lanes.length, cardW);
  const laneX = (i: number) => GUTTER + i * laneW + laneW / 2;
  const x = (a: string) => laneX(laneIndex.get(a.toLowerCase()) ?? 0);

  // A row is as tall as its caption needs (never under ROW_H), so a long sentence
  // shows in full; the diagram's rows follow the captions' measured heights.
  const captionsRef = useRef<HTMLOListElement>(null);
  const [captionHs, setCaptionHs] = useState<number[]>([]);
  useEffect(() => {
    const ol = captionsRef.current;
    if (!ol) {
      setCaptionHs([]);
      return;
    }
    const measure = () => {
      // Fractional heights: rounded ones drift a pixel a row against the captions.
      const hs = Array.from(ol.children, (li) => li.getBoundingClientRect().height);
      setCaptionHs((old) => (old.length === hs.length && old.every((h, i) => h === hs[i]) ? old : hs));
    };
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(measure);
    ro.observe(ol);
    return () => ro.disconnect();
  }, [steps, captionW]);
  const rowH = (i: number) => (captionW > 0 ? Math.max(ROW_H, captionHs[i] ?? ROW_H) : ROW_H);
  const tops = useMemo(() => {
    const t = [PAD_Y];
    for (let i = 0; i < steps.length; i++) t.push(t[i] + rowH(i));
    return t;
    // rowH reads captionHs and captionW.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [steps.length, captionHs, captionW]);
  const height = tops[steps.length] + PAD_Y;
  const rowY = (i: number) => tops[i] + rowH(i) / 2;

  // Each bar sits on the called address's lane, shifted right when another bar is
  // already running on that lane (a contract called again while it is busy).
  const bars = useMemo(() => {
    const open = new Map<string, number[]>();
    return callBars(steps).map((b) => {
      const lane = steps[b.row].to.toLowerCase();
      const ends = (open.get(lane) ?? []).filter((e) => e >= b.row);
      const level = ends.length;
      open.set(lane, [...ends, b.end]);
      return { ...b, lane, level };
    });
  }, [steps]);

  // Bring the current step into view as the walkthrough moves.
  useEffect(() => {
    const box = scrollRef.current;
    const s = steps[current];
    if (!box || !s) return;
    const rowTop = tops[current];
    const headerH = 48;
    if (rowTop < box.scrollTop || rowTop + rowH(current) > box.scrollTop + box.clientHeight - headerH) {
      box.scrollTop = Math.max(0, rowTop - box.clientHeight / 3);
    }
    const left = Math.min(x(s.from), x(s.to)) - laneW / 2;
    const right = Math.max(x(s.from), x(s.to)) + laneW / 2;
    const visibleW = box.clientWidth - captionW;
    if (left < box.scrollLeft || right > box.scrollLeft + visibleW) {
      box.scrollLeft = Math.max(0, left - 16);
    }
    // x depends only on lanes, already a dependency through steps/lanes changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [current, steps, laneW, captionW, tops]);

  return (
    <div
      ref={scrollRef}
      className="card overflow-auto max-h-[70vh] relative"
      data-testid="flow-diagram"
      tabIndex={0}
      aria-label="Sequence diagram of the transaction. Use the arrow keys to move between steps."
    >
      <div style={{ width }}>
        <div className="sticky top-0 z-20 flex bg-neutral-50 border-b border-neutral-200">
          <div className="shrink-0 flex" style={{ width: lanesW }}>
            <div className="shrink-0" style={{ width: GUTTER }} aria-hidden="true" />
            {lanes.map((l) => (
              <div
                key={l.address}
                className={`shrink-0 px-2 py-2.5 text-center cursor-default ${hovered === l.address.toLowerCase() ? MARK : ''}`}
                style={{ width: laneW }}
                title={l.address}
                onMouseEnter={() => setHovered(l.address.toLowerCase())}
                onMouseLeave={() => setHovered(null)}
                data-testid="flow-lane"
              >
                <div className="text-xs font-medium text-neutral-800 truncate">{l.label}</div>
                <div className="text-[10px] uppercase tracking-wide text-neutral-400">{l.kind}{l.verified ? ' · verified' : ''}</div>
              </div>
            ))}
          </div>
          {captionW > 0 && (
            <div
              className="sticky right-0 shrink-0 flex items-center px-3 bg-neutral-50 border-l border-neutral-200 text-xs font-medium text-neutral-600"
              style={{ width: captionW }}
            >
              What happened
            </div>
          )}
        </div>
        <div className="flex">
          <svg width={lanesW} height={height} className="block shrink-0" role="img" aria-label={`${steps.length} steps across ${lanes.length} addresses`}>
            <defs>
              {(Object.keys(TONE_STROKE) as StepTone[]).map((t) => (
                <marker key={t} id={`flow-arrow-${t}`} viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
                  <path d="M0,0 L10,5 L0,10 z" className={TONE_TEXT[t]} />
                </marker>
              ))}
            </defs>
            {steps.map((_, i) => (
              <rect
                key={`bg-${i}`}
                x={0}
                y={tops[i]}
                width={lanesW}
                height={rowH(i)}
                className="fill-primary"
                fillOpacity={i === current ? 0.12 : 0}
                onClick={() => onSelect(i)}
              />
            ))}
            {lanes.map((l, i) => {
              const on = hovered === l.address.toLowerCase();
              return (
                <line
                  key={l.address}
                  x1={laneX(i)}
                  x2={laneX(i)}
                  y1={0}
                  y2={height}
                  className={on ? 'stroke-warning-500' : 'stroke-neutral-200'}
                  strokeWidth={on ? 2 : 1}
                  strokeDasharray={on ? undefined : '4 4'}
                />
              );
            })}
            {bars.map((b) => {
              const cx = x(b.lane) + b.level * BAR_NEST;
              const y1 = rowY(b.row);
              const y2 = tops[b.end] + rowH(b.end) - 6;
              return (
                <rect
                  key={`bar-${b.row}`}
                  data-testid="flow-bar"
                  x={cx - BAR_W / 2}
                  y={y1}
                  width={BAR_W}
                  height={y2 - y1}
                  rx={1.5}
                  className="fill-neutral-200 stroke-neutral-300"
                  pointerEvents="none"
                />
              );
            })}
            {steps.map((s, i) => {
              const y = rowY(i);
              const tone = stepTone(s);
              const active = i === current;
              const x1 = x(s.from);
              const x2 = x(s.to);
              const label = arrowLabel(s, currency);
              const self = s.kind === 'event' || x1 === x2;
              const maxChars = self ? 22 : Math.max(8, Math.floor(Math.abs(x2 - x1) / 6.5));
              const shown = label.length > maxChars ? `${label.slice(0, maxChars - 1)}…` : label;
              return (
                <g
                  key={`${s.index}-${i}`}
                  data-testid="flow-row"
                  data-active={active || undefined}
                  onClick={() => onSelect(i)}
                  className={`cursor-pointer transition-opacity ${fadeFor(s, hovered)}`}
                  opacity={tone === 'undone' && !active ? 0.6 : 1}
                >
                  <rect x={0} y={tops[i]} width={lanesW} height={rowH(i)} fillOpacity={0} />
                  <text x={GUTTER - 16} y={y + 4} textAnchor="end" className={`text-[11px] tabular-nums ${active ? 'fill-primary font-semibold' : 'fill-neutral-400'}`}>{i + 1}</text>
                  {self ? (
                    <>
                      <circle cx={x1} cy={y} r={active ? 6 : 4.5} className={`${TONE_TEXT[tone]}`} />
                      <text x={x1 + 10} y={y + 4} className={`${TONE_TEXT[tone]} text-[11px] ${active ? 'font-semibold' : ''}`}>{shown}</text>
                    </>
                  ) : (
                    <>
                      <line
                        x1={x1}
                        x2={x2 + (x2 > x1 ? -3 : 3)}
                        y1={y}
                        y2={y}
                        className={TONE_STROKE[tone]}
                        strokeWidth={active ? 2.5 : 1.5}
                        strokeDasharray={tone === 'read' || tone === 'delegate' ? '5 3' : undefined}
                        markerEnd={`url(#flow-arrow-${tone})`}
                      />
                      <text x={(x1 + x2) / 2} y={y - 6} textAnchor="middle" className={`${TONE_TEXT[tone]} text-[11px] ${active ? 'font-semibold' : ''}`}>
                        {shown}
                      </text>
                    </>
                  )}
                  <title>{s.text}</title>
                </g>
              );
            })}
          </svg>
          {captionW > 0 && (
            <ol
              ref={captionsRef}
              className="sticky right-0 shrink-0 bg-neutral-50 border-l border-neutral-200"
              style={{ width: captionW, paddingTop: PAD_Y, paddingBottom: PAD_Y }}
              data-testid="flow-captions"
            >
              {steps.map((s, i) => {
                const tone = stepTone(s);
                const active = i === current;
                return (
                  <li
                    key={`${s.index}-${i}`}
                    style={{ minHeight: ROW_H }}
                    onClick={() => onSelect(i)}
                    className={`flex items-center gap-2 px-3 py-1.5 text-xs leading-snug cursor-pointer transition-opacity ${fadeFor(s, hovered)} ${active ? 'bg-primary-50 dark:bg-primary-900/20 text-neutral-900 font-medium' : 'text-neutral-700 hover:bg-neutral-100'}`}
                  >
                    <span className={`text-[10px] px-1.5 py-0.5 rounded font-medium shrink-0 ${TONE_BADGE[tone]}`}>{TONE_LABEL[tone]}</span>
                    <span className={`min-w-0 break-words ${tone === 'undone' ? 'text-neutral-400' : ''}`}><StepText step={s} byAddress={byAddress} /></span>
                  </li>
                );
              })}
            </ol>
          )}
        </div>
      </div>
    </div>
  );
}

function StepList({ steps, current, byAddress, onSelect }: { steps: FlowStep[]; current: number; byAddress: ByAddress; onSelect: (i: number) => void }) {
  const { hovered } = useContext(HoverContext);
  const activeRef = useRef<HTMLLIElement>(null);
  useEffect(() => {
    activeRef.current?.scrollIntoView?.({ block: 'nearest' });
  }, [current]);
  return (
    <ol className="card divide-y divide-neutral-100 max-h-[70vh] overflow-y-auto" data-testid="flow-list">
      {steps.map((s, i) => {
        const tone = stepTone(s);
        const active = i === current;
        return (
          <li key={`${s.index}-${i}`} ref={active ? activeRef : undefined}>
            {/* A row, not a <button>: the sentence holds links of its own. */}
            <div
              role="button"
              tabIndex={0}
              onClick={() => onSelect(i)}
              onKeyDown={(e) => {
                if (e.target !== e.currentTarget) return;
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault();
                  onSelect(i);
                }
              }}
              aria-current={active ? 'step' : undefined}
              className={`w-full text-left flex items-baseline gap-3 py-2 pl-3 pr-3 text-sm cursor-pointer transition-opacity ${fadeFor(s, hovered)} ${active ? 'bg-primary-50 dark:bg-primary-900/20' : 'hover:bg-neutral-50'}`}
            >
              <span className={`text-xs w-7 shrink-0 text-right tabular-nums ${active ? 'text-primary-600 dark:text-primary-400 font-semibold' : 'text-neutral-400'}`}>{i + 1}</span>
              {/* Nesting: how deep in the call tree this step happened. */}
              <span className="flex items-baseline gap-2 min-w-0" style={{ paddingLeft: `${Math.min(s.depth, 6) * 1.25}rem` }}>
                <span className={`text-[10px] px-1.5 py-0.5 rounded font-medium shrink-0 ${TONE_BADGE[tone]}`}>{TONE_LABEL[tone]}</span>
                <span className={`min-w-0 break-words ${tone === 'undone' ? 'text-neutral-400' : 'text-neutral-800'}`}><StepText step={s} byAddress={byAddress} /></span>
              </span>
            </div>
          </li>
        );
      })}
    </ol>
  );
}
