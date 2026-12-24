import { describe, expect, it, vi } from 'vitest';
import { opsLinks, opsOrigin } from './opsConsole';

describe('OPS console links', () => {
  it('derives the account and disclosure pages from the approved OPS origin only', () => {
    expect(opsLinks('https://ops.test:8443')).toEqual({ account: 'https://ops.test:8443/login', disclosures: 'https://ops.test:8443/admin/disclosure' });
    expect(opsLinks('https://ops.test/path?q=1#f')).toEqual({ account: 'https://ops.test/login', disclosures: 'https://ops.test/admin/disclosure' });
    for (const bad of ['http://ops.test', 'javascript:alert(1)', 'not a url', '']) expect(opsLinks(bad)).toEqual({});
  });
  it('loads the origin from the approved network setup and retries after a failure', async () => {
    const load = vi.fn().mockRejectedValueOnce(Error('offline')).mockResolvedValue({ privacyProxyPublicUrl: 'https://ops.test' });
    await expect(opsOrigin(load)).rejects.toThrow('offline');
    await expect(opsOrigin(load)).resolves.toBe('https://ops.test');
    await expect(opsOrigin(load)).resolves.toBe('https://ops.test');
    expect(load).toHaveBeenCalledTimes(2);
  });
});
