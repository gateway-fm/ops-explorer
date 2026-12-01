import { describe, it, expect } from 'vitest';
import type { FlowStep, FlowParticipant } from './api';
import { arrowLabel, callBars, clampIndex, splitStepText, lanesFor, stepTone, visibleSteps } from './txFlow';

const A = '0x' + '1'.repeat(40);
const B = '0x' + '2'.repeat(40);
const C = '0x' + '3'.repeat(40);

function step(over: Partial<FlowStep>): FlowStep {
  return { index: 0, kind: 'call', depth: 0, from: A, to: B, text: '', ...over };
}

describe('txFlow helpers', () => {
  it('classifies tones, failures first', () => {
    expect(stepTone(step({ readOnly: true }))).toBe('read');
    expect(stepTone(step({ kind: 'token_transfer' }))).toBe('money');
    expect(stepTone(step({ kind: 'event', error: 'x' }))).toBe('failed');
    expect(stepTone(step({ rolledBack: true }))).toBe('undone');
  });

  it('hides read-only and delegated-code steps unless they failed', () => {
    const steps = [
      step({ index: 0 }),
      step({ index: 1, readOnly: true }),
      step({ index: 2, readOnly: true, error: 'boom' }),
      step({ index: 3, callType: 'delegatecall' }),
    ];
    expect(visibleSteps(steps, false).map((s) => s.index)).toEqual([0, 2]);
    expect(visibleSteps(steps, true)).toHaveLength(4);
    expect(stepTone(steps[3])).toBe('delegate');
  });

  it('keeps only lanes the shown steps use, in backend order', () => {
    const participants: FlowParticipant[] = [
      { address: A, label: 'Sender', kind: 'account' },
      { address: C, label: 'Oracle', kind: 'contract' },
      { address: B, label: 'Vault', kind: 'contract' },
    ];
    expect(lanesFor([step({})], participants).map((l) => l.label)).toEqual(['Sender', 'Vault']);
  });

  it('labels arrows with amounts, token ids and repeats', () => {
    expect(arrowLabel(step({ kind: 'value_transfer', amount: '1.5', value: '1500000000000000000' }), 'tTEST')).toBe('1.5 tTEST');
    expect(arrowLabel(step({ kind: 'value_transfer', amount: '1', value: '1000000000000000000', repeat: 2 }), 'tTEST')).toBe('1 tTEST ×2');
    expect(arrowLabel(step({ kind: 'token_transfer', token: { address: C, symbol: 'USDC', raw: '5', amount: '0.000005' } }), 'ETH')).toBe('0.000005 USDC');
    expect(arrowLabel(step({ kind: 'token_transfer', token: { address: C, symbol: 'NFT', standard: 'ERC721', raw: '1', tokenId: '7' } }), 'ETH')).toBe('NFT #7');
    expect(arrowLabel(step({ method: 'latestAnswer', decoded: 'common', repeat: 30 }), 'ETH')).toBe('latestAnswer ×30');
    expect(arrowLabel(step({ kind: 'event', method: '0x' + 'd'.repeat(64) }), 'ETH')).toBe('0xdddddddd…');
  });

  it('clamps the walkthrough index', () => {
    expect(clampIndex(-1, 3)).toBe(0);
    expect(clampIndex(5, 3)).toBe(2);
    expect(clampIndex(0, 0)).toBe(0);
  });

  it('runs a call bar through the steps nested under it', () => {
    const steps = [
      step({ index: 0, depth: 0 }), // outer call: rows 0..3
      step({ index: 1, depth: 1 }), // inner call: rows 1..2
      step({ index: 2, depth: 2, kind: 'event' }),
      step({ index: 3, depth: 1, kind: 'token_transfer' }),
      step({ index: 4, depth: 0, kind: 'event' }), // back at the top level
      step({ index: 5, depth: 0 }), // a call with nothing under it: no bar
    ];
    expect(callBars(steps)).toEqual([{ row: 0, end: 3 }, { row: 1, end: 2 }]);
    expect(callBars([])).toEqual([]);
  });

  it('splits a sentence into its addresses, names and function', () => {
    const st = step({ from: A, to: B, method: 'deposit', text: 'The sender 0x1111…1111 called deposit on Vault' });
    const parts = splitStepText(st, (a) => (a === B ? 'Vault' : undefined));
    expect(parts).toEqual([
      { kind: 'text', text: 'The sender ' },
      { kind: 'address', text: '0x1111…1111', address: A },
      { kind: 'text', text: ' called ' },
      { kind: 'method', text: 'deposit' },
      { kind: 'text', text: ' on ' },
      { kind: 'address', text: 'Vault', address: B },
    ]);
    // An unknown event topic is shortened in the sentence; a name inside a word is not a match.
    const topic = '0x' + 'ab'.repeat(32);
    const ev = step({ kind: 'event', from: B, to: B, method: topic, text: `Vaulty: contract Vault reported event ${topic.slice(0, 10)}…` });
    const evParts = splitStepText(ev, () => 'Vault');
    expect(evParts.filter((x) => x.kind !== 'text').map((x) => x.text)).toEqual(['Vault', `${topic.slice(0, 10)}…`]);
    expect(splitStepText(step({ text: 'plain' }), () => undefined)).toEqual([{ kind: 'text', text: 'plain' }]);
  });
});
