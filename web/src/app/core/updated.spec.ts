import { TestBed } from '@angular/core/testing';
import { NavigationError, Router } from '@angular/router';
import { openAnew } from './updated';

describe('after an update of the app', () => {
  afterEach(() => vi.unstubAllGlobals());

  async function fail(error: Error, { navigated = true, ok = true } = {}) {
    const fetched = vi.fn(async () => ({ ok }));
    vi.stubGlobal('fetch', fetched);
    TestBed.configureTestingModule({ providers: [{ provide: Router, useValue: { navigated } }] });
    const go = vi.fn();
    TestBed.runInInjectionContext(() => openAnew(new NavigationError(1, '/users', error), go));
    await new Promise((r) => setTimeout(r));
    return go;
  }
  const gone = new TypeError('Failed to fetch dynamically imported module: http://localhost/chunk-ABCDEFGH.js');

  it('loads the address anew when the file of a page is gone', async () => {
    expect(await fail(gone)).toHaveBeenCalledWith('/users');
  });

  it('stays on the page while the server is away', async () => {
    expect(await fail(gone, { ok: false })).not.toHaveBeenCalled();
  });

  it('never repeats the first page of a tab, nor other errors', async () => {
    expect(await fail(gone, { navigated: false })).not.toHaveBeenCalled();
    TestBed.resetTestingModule();
    expect(await fail(new Error('something else'))).not.toHaveBeenCalled();
  });
});
