import { describe,it,expect,beforeEach } from 'vitest';
import { boundedHistoryPositions,clearNativeNavigation,firstPosition,forgetNativeNavigation,navigationOwner,restorePosition,retainNativeNavigation,savePosition } from './nativeNavigation';
describe('bounded native history maps shared by pagination and transfer filters',()=>{
 beforeEach(()=>sessionStorage.clear());
 it('releases invalid and evicted history pointers across many owners and standards',()=>{
  let pointers:Record<string,unknown>={invalid:{response:'must not survive'}};
  for(let i=0;i<40;i++){
   const owner=JSON.stringify(['actor','activation','/transfers',i%3===0?'ERC20':i%3===1?'ERC721':'ERC1155',i]);
   const position=firstPosition(owner,Math.floor(Date.now()/1000)+300);savePosition(position);
   pointers=boundedHistoryPositions(pointers,position);
   expect(Object.keys(pointers).length).toBeLessThanOrEqual(12);expect(JSON.stringify(pointers).length).toBeLessThanOrEqual(64*1024);expect(pointers[owner]).toEqual(position);
  }
  expect(pointers.invalid).toBeUndefined();expect(Object.keys(pointers)).toHaveLength(12);
 });
 it('bounds large historical snapshots even when matching tab records remain small',()=>{
  const pointers:Record<string,unknown>={};
  for(let i=0;i<6;i++){const p=firstPosition('transfer-kind-'+i,Math.floor(Date.now()/1000)+300);savePosition(p);pointers[p.owner]={...p,cursors:Array(6).fill('x'.repeat(8192))};}
  const next=firstPosition('ERC1155',Math.floor(Date.now()/1000)+300);savePosition(next);
  const result=boundedHistoryPositions(pointers,next);expect(JSON.stringify(result).length).toBeLessThanOrEqual(64*1024);expect(Object.keys(result).length).toBeLessThan(7);expect(result.ERC1155).toEqual(next);
 });
});

describe('saved positions belong to one signed-in viewer',()=>{
 const key='native-explorer-navigation-v1';
 const viewer=(c:string,activation:string)=>({actor:'ops:p1:'+c.repeat(43),profile:'azure',activation,expires:Math.floor(Date.now()/1000)+300});
 const a=viewer('A','11111111-1111-1111-1111-111111111111'),b=viewer('B','22222222-2222-2222-2222-222222222222');
 beforeEach(()=>{sessionStorage.clear();clearNativeNavigation();window.history.replaceState(null,'');});
 it('clears the tab records and the current history entry',()=>{
  const owner=navigationOwner(a,'/transactions',25,'')!,position=firstPosition(owner,a.expires);savePosition(position);
  window.history.replaceState({usr:{nativePages:{[owner]:position},other:1},key:'k',idx:0},'');
  clearNativeNavigation();
  expect(sessionStorage.getItem(key)).toBeNull();expect(restorePosition(owner)).toBeUndefined();
  expect(window.history.state).toEqual({usr:{other:1},key:'k',idx:0});
 });
 it('keeps only the given viewer records and history entries',()=>{
  const ownerA=navigationOwner(a,'/transactions',25,'')!,ownerB=navigationOwner(b,'/transactions',25,'')!;
  const pa=firstPosition(ownerA,a.expires),pb=firstPosition(ownerB,b.expires);savePosition(pa);savePosition(pb);
  window.history.replaceState({usr:{nativePages:{[ownerA]:pa,[ownerB]:pb}},key:'k',idx:0},'');
  retainNativeNavigation(a);
  expect(restorePosition(ownerA)).toEqual(pa);expect(restorePosition(ownerB)).toBeUndefined();
  expect(JSON.parse(sessionStorage.getItem(key)!)).toEqual([pa]);
  expect(window.history.state.usr.nativePages).toEqual({[ownerA]:pa});
 });
 it('forgets one viewer without touching another viewer records',()=>{
  const ownerA=navigationOwner(a,'/transactions',25,'')!,ownerB=navigationOwner(b,'/transactions',25,'')!;
  const pa=firstPosition(ownerA,a.expires),pb=firstPosition(ownerB,b.expires);savePosition(pa);savePosition(pb);
  window.history.replaceState({usr:{nativePages:{[ownerA]:pa,[ownerB]:pb}},key:'k',idx:0},'');
  forgetNativeNavigation(a);
  expect(restorePosition(ownerA)).toBeUndefined();expect(restorePosition(ownerB)).toEqual(pb);
  expect(window.history.state.usr.nativePages).toEqual({[ownerB]:pb});
  forgetNativeNavigation(null);expect(sessionStorage.getItem(key)).toBeNull();expect(restorePosition(ownerB)).toBeUndefined();
 });
});
