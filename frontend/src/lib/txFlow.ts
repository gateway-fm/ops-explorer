import type { FlowParticipant, FlowStep } from './api';

// Helpers for the Flow tab. The backend owns the step model and its plain-language
// text; these only decide what to draw and how.

export type StepTone = 'call' | 'read' | 'delegate' | 'money' | 'create' | 'event' | 'failed' | 'undone';

export function stepTone(step: FlowStep): StepTone {
  if (step.error) return 'failed';
  if (step.rolledBack) return 'undone';
  switch (step.kind) {
    case 'value_transfer':
    case 'token_transfer':
      return 'money';
    case 'create':
      return 'create';
    case 'event':
      return 'event';
  }
  if (step.callType === 'delegatecall' || step.callType === 'callcode') return 'delegate';
  return step.readOnly ? 'read' : 'call';
}

export const TONE_LABEL: Record<StepTone, string> = {
  call: 'Call',
  read: 'Read-only call',
  delegate: 'Runs other code',
  money: 'Transfer',
  create: 'New contract',
  event: 'Event',
  failed: 'Failed',
  undone: 'Undone',
};

// Technical steps are read-only calls (they change nothing) and code delegation (a
// contract running another contract's code for itself, e.g. behind a proxy). Hiding
// them by default keeps the story to what changed hands. A failed step always shows.
export function isTechnical(step: FlowStep): boolean {
  if (step.error) return false;
  return !!step.readOnly || step.callType === 'delegatecall' || step.callType === 'callcode';
}

export function visibleSteps(steps: FlowStep[], showTechnical: boolean): FlowStep[] {
  return showTechnical ? steps : steps.filter((s) => !isTechnical(s));
}

// Lanes are the participants that appear in the shown steps, in the backend's order
// (first appearance), so hiding read-only calls also drops lanes only they used.
export function lanesFor(steps: FlowStep[], participants: FlowParticipant[]): FlowParticipant[] {
  const used = new Set<string>();
  for (const s of steps) {
    used.add(s.from.toLowerCase());
    used.add(s.to.toLowerCase());
  }
  const out = participants.filter((p) => used.has(p.address.toLowerCase()));
  // An address the backend did not list (should not happen) still gets a lane.
  const listed = new Set(out.map((p) => p.address.toLowerCase()));
  for (const s of steps) {
    for (const a of [s.from, s.to]) {
      if (!listed.has(a.toLowerCase())) {
        listed.add(a.toLowerCase());
        out.push({ address: a, label: a ? shortAddr(a) : 'new contract', kind: 'account' });
      }
    }
  }
  return out;
}

export function shortAddr(a: string): string {
  return /^0x[0-9a-fA-F]{40}$/.test(a) ? `${a.slice(0, 6)}…${a.slice(-4)}` : a;
}

// The short label drawn on a step's arrow.
export function arrowLabel(step: FlowStep, currency: string): string {
  const times = step.repeat && step.repeat > 1 ? ` ×${step.repeat}` : '';
  switch (step.kind) {
    case 'value_transfer':
      return `${step.amount ?? step.value} ${currency}${times}`;
    case 'token_transfer': {
      const t = step.token;
      if (!t) return 'Transfer';
      const sym = t.symbol ?? 'tokens';
      if (t.standard === 'ERC721' && t.tokenId) return `${sym} #${t.tokenId}`;
      return `${t.amount ?? `${t.raw} units`} ${sym}`;
    }
    case 'create':
      return 'create';
  }
  const name = step.method ? methodName(step) : '(no function)';
  const value = step.value ? ` + ${step.amount ?? step.value} ${currency}` : '';
  return `${name}${value}${times}`;
}

function methodName(step: FlowStep): string {
  if (step.decoded || !step.method) return step.method ?? '';
  // Unknown event topics are long; selectors are already short.
  return step.method.length > 12 ? `${step.method.slice(0, 10)}…` : step.method;
}

// A call's bar runs from its row through the steps nested under it (the following
// steps with a greater depth): the time that call is running. Calls with nothing
// nested under them get no bar.
export function callBars(steps: FlowStep[]): { row: number; end: number }[] {
  const bars: { row: number; end: number }[] = [];
  steps.forEach((s, i) => {
    if (s.kind !== 'call' && s.kind !== 'create') return;
    let end = i;
    while (end + 1 < steps.length && steps[end + 1].depth > s.depth) end++;
    if (end > i) bars.push({ row: i, end });
  });
  return bars;
}

// A piece of a step's sentence: plain text, an address the sentence names, or the
// function or event it names. Lets the UI link addresses and explain functions.
export type TextPart =
  | { kind: 'text'; text: string }
  | { kind: 'address'; text: string; address: string }
  | { kind: 'method'; text: string };

// splitStepText finds, in the backend's sentence, the names it uses for the step's
// addresses (a participant's name or the short address) and for its function or
// event (the name, or the selector/topic as the sentence shortens it).
export function splitStepText(step: FlowStep, labelOf: (address: string) => string | undefined): TextPart[] {
  // address is set for an address, unset for the function or event.
  type Cand = { text: string; address?: string };
  const cands: Cand[] = [];
  const seen = new Set<string>();
  for (const a of [step.from, step.to, step.token?.address]) {
    if (!a || seen.has(a.toLowerCase())) continue;
    seen.add(a.toLowerCase());
    for (const t of [labelOf(a), shortAddr(a)]) {
      if (t) cands.push({ text: t, address: a });
    }
  }
  if (step.method) {
    cands.push({ text: step.method });
    if (step.method.length > 12) cands.push({ text: `${step.method.slice(0, 10)}…` });
  }
  // Longest first, so "0x1234…abcd" wins over a shorter name inside it.
  cands.sort((x, y) => y.text.length - x.text.length);
  const word = (c: string | undefined) => !!c && /[A-Za-z0-9_]/.test(c);

  const parts: TextPart[] = [];
  const text = step.text;
  let plain = '';
  let i = 0;
  while (i < text.length) {
    const hit = cands.find(
      (c) => text.startsWith(c.text, i) && !word(text[i - 1]) && !word(text[i + c.text.length]),
    );
    if (!hit) {
      plain += text[i];
      i++;
      continue;
    }
    if (plain) parts.push({ kind: 'text', text: plain });
    plain = '';
    parts.push(hit.address ? { kind: 'address', text: hit.text, address: hit.address } : { kind: 'method', text: hit.text });
    i += hit.text.length;
  }
  if (plain) parts.push({ kind: 'text', text: plain });
  return parts;
}

export function clampIndex(i: number, length: number): number {
  if (length <= 0) return 0;
  return Math.min(Math.max(i, 0), length - 1);
}
