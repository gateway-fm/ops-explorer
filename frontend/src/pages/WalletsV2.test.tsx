import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { WalletsV2 } from './WalletsV2';
const mocks=vi.hoisted(()=>({address:'0x'+'a'.repeat(40),load:vi.fn(),cancel:vi.fn()}));
vi.mock('../lib/v2Session',()=>{const state={identity:{activation:'one'}};return {appSession:{snapshot:()=>state,subscribe:()=>()=>{}}};});
vi.mock('../lib/v2Wallet',()=>({WalletController:class {
  state={links:[{address:mocks.address,verifiedAt:'2026-11-20T12:00:00Z',proofVersion:2}],busy:false,error:null};
  snapshot=()=>this.state;subscribe=()=>()=>{};load=mocks.load;cancel=mocks.cancel;
}}));
vi.mock('../lib/opsConsole',()=>({useOPSLinks:()=>({account:'https://ops.test/login',disclosures:'https://ops.test/admin/disclosure'})}));
afterEach(()=>vi.restoreAllMocks());
it('lists and copies the exact verified own wallet and sends link changes to the OPS account page',async()=>{
  const writeText=vi.fn().mockResolvedValue(undefined);vi.spyOn(navigator,'clipboard','get').mockReturnValue({writeText} as unknown as Clipboard);
  render(<MemoryRouter><WalletsV2/></MemoryRouter>);await waitFor(()=>expect(mocks.load).toHaveBeenCalledTimes(1));
  expect(screen.getByTitle(mocks.address)).toHaveAttribute('href','/address/'+mocks.address);
  fireEvent.click(screen.getByTitle('Copy to clipboard'));await waitFor(()=>expect(writeText).toHaveBeenCalledWith(mocks.address));
  expect(screen.getByText('Verified')).toBeInTheDocument();
  expect(screen.getByRole('link',{name:'Manage wallet links in OPS'})).toHaveAttribute('href','https://ops.test/login');
  for(const name of ['Link wallet','Unlink','Confirm link','Confirm permanent unlink'])expect(screen.queryByRole('button',{name})).toBeNull();
  fireEvent.click(screen.getByRole('button',{name:'Refresh links'}));expect(mocks.load).toHaveBeenCalledTimes(2);
});
