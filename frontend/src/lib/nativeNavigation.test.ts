import { describe,it,expect,beforeEach } from 'vitest';
import { boundedHistoryPositions,clearNativeNavigation,firstPosition,forgetNativeNavigation,navigationOwner,restorePosition,retainNativeNavigation,savePosition } from './nativeNavigation';
describe('bounded native history references', () => {
  beforeEach(() => clearNativeNavigation());
  it('retains only opaque references to live positions', () => {
    let pointers: unknown = { invalid: { response: 'must not survive' } };
    for (let i = 0; i < 40; i++) {
      const owner = JSON.stringify(['actor', '/transfers', 'filter', i]);
      const position = firstPosition(owner, Math.floor(Date.now() / 1000) + 300);
      savePosition(position);
      pointers = boundedHistoryPositions(pointers, position);
      expect(pointers).toHaveLength(Math.min(i + 1, 12));
      expect(JSON.stringify(pointers)).not.toContain('actor');
      expect(restorePosition(owner, pointers)).toEqual(position);
    }
  });
});
describe('saved positions belong to one signed-in viewer',()=>{
 const key='native-explorer-navigation-v1';
 const viewer=(c:string,activation:string)=>({actor:'ops:p1:'+c.repeat(43),profile:'azure',activation,expires:Math.floor(Date.now()/1000)+300});
 const a=viewer('A','11111111-1111-1111-1111-111111111111'),b=viewer('B','22222222-2222-2222-2222-222222222222');
 beforeEach(()=>{sessionStorage.clear();clearNativeNavigation();window.history.replaceState(null,'');});
 it('clears the tab records and the current history entry',()=>{
  const owner=navigationOwner(a,'/transactions',25,'')!,position=firstPosition(owner,a.expires);savePosition(position);
  window.history.replaceState({usr:{nativePages:[position.id],other:1},key:'k',idx:0},'');
  clearNativeNavigation();
  expect(sessionStorage.getItem(key)).toBeNull();expect(restorePosition(owner)).toBeUndefined();
  expect(window.history.state).toEqual({usr:{other:1},key:'k',idx:0});
 });
 it('keeps only the given viewer records and history entries',()=>{
  const ownerA=navigationOwner(a,'/transactions',25,'')!,ownerB=navigationOwner(b,'/transactions',25,'')!;
  const pa=firstPosition(ownerA,a.expires),pb=firstPosition(ownerB,b.expires);savePosition(pa);savePosition(pb);
  window.history.replaceState({usr:{nativePages:[pa.id,pb.id]},key:'k',idx:0},'');
  retainNativeNavigation(a);
  expect(restorePosition(ownerA)).toEqual(pa);expect(restorePosition(ownerB)).toBeUndefined();
  expect(JSON.parse(sessionStorage.getItem(key)!)).toEqual([pa]);
  expect(window.history.state.usr.nativePages).toEqual([pa.id]);
 });
 it('forgets one viewer without touching another viewer records',()=>{
  const ownerA=navigationOwner(a,'/transactions',25,'')!,ownerB=navigationOwner(b,'/transactions',25,'')!;
  const pa=firstPosition(ownerA,a.expires),pb=firstPosition(ownerB,b.expires);savePosition(pa);savePosition(pb);
  window.history.replaceState({usr:{nativePages:[pa.id,pb.id]},key:'k',idx:0},'');
  forgetNativeNavigation(a);
  expect(restorePosition(ownerA)).toBeUndefined();expect(restorePosition(ownerB)).toEqual(pb);
  expect(window.history.state.usr.nativePages).toEqual([pb.id]);
  forgetNativeNavigation(null);expect(sessionStorage.getItem(key)).toBeNull();expect(restorePosition(ownerB)).toBeUndefined();
 });
});
