import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { ExperimentDocument } from '../core/model';
import { DryRun } from './dry-run';

class FakeSource extends EventTarget {
  static readonly CLOSED = 2;
  static last: FakeSource;
  readyState = 1;
  onopen?: () => void;
  onerror?: () => void;
  constructor() {
    super();
    FakeSource.last = this;
  }
  close() {
    this.readyState = 2;
  }
}

describe('dry run', () => {
  afterEach(() => vi.unstubAllGlobals());

  async function show(outdated = false) {
    vi.stubGlobal('EventSource', FakeSource);
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    const f = TestBed.createComponent(DryRun);
    f.componentRef.setInput('runId', 'r1');
    f.componentRef.setInput('document', { spec: { steadyState: [{ name: 'own', query: 'q', max: 1 }] } } as ExperimentDocument);
    f.componentRef.setInput('outdated', outdated);
    await f.whenStable();
    const text = async () => {
      await f.whenStable();
      return f.nativeElement.textContent as string;
    };
    const end = (report: object) => {
      FakeSource.last.dispatchEvent(new MessageEvent('end', { data: '{}' }));
      TestBed.tick();
      TestBed.inject(HttpTestingController).expectOne('/api/runs/r1/report').flush(report);
    };
    return { text, end };
  }

  it('shows the result after a short outage of the server', async () => {
    const { text, end } = await show();
    FakeSource.last.readyState = 2;
    FakeSource.last.onerror!();
    TestBed.inject(HttpTestingController).expectOne('/api/runs/r1').flush(null, { status: 502, statusText: '' });
    expect(await text()).toContain("can't be reached");
    FakeSource.last.onopen!();
    expect(await text()).not.toContain("can't be reached");
    end({
      status: 'DryRun',
      selection: { selected: [{ id: 'a', name: 'orders-1' }], excluded: [{ id: 'b', name: 'orders-2', reason: 'not opted in' }] },
      checks: { precheck: { own: { samples: 1, last: 3 } } },
    });
    const shown = await text();
    for (const part of ['orders-1', 'orders-2: not opted in', 'own: 3', 'outside the limit']) expect(shown).toContain(part);
  });

  it('says so when the experiment was changed since', async () => {
    expect(await (await show(true)).text()).toContain('You changed the experiment since');
  });

  it('never calls a refused dry run a good one', async () => {
    const { text, end } = await show();
    end({ status: 'Skipped', reason: 'no eligible target', selection: { selected: null } });
    expect(await text()).toContain('A real run would not work now. no eligible target');
  });
});
