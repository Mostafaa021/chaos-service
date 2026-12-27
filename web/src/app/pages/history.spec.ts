import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { AuditEntry, Run } from '../core/model';
import { Audit } from './audit';
import { Results } from './results';

const run = (n: number): Partial<Run> => ({
  runId: `r${n}`,
  state: 'Done',
  status: 'Inconclusive',
  reason: 'aborted by sara',
  name: n === 1 ? '=evil()' : `exp ${n}`,
  environment: 'mesh',
  fault: 'toxiproxy.latency',
  requestedBy: 'sara',
  createdAt: '2026-12-01T10:00:00Z',
  finishedAt: '2026-12-01T10:05:00Z',
});
const runs = (from: number, count: number) => Array.from({ length: count }, (_, i) => run(from - i));

describe('long lists', () => {
  let http: HttpTestingController;
  let page: HTMLElement;
  let harness: RouterTestingHarness;
  let files: { name: string; content: Promise<string> }[];

  beforeEach(async () => {
    files = [];
    let blob = new Blob();
    URL.createObjectURL = vi.fn((b: Blob) => {
      blob = b;
      return 'blob:x';
    }) as typeof URL.createObjectURL;
    URL.revokeObjectURL = vi.fn();
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      files.push({ name: this.download, content: blob.text() });
    });
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([
          { path: 'results', component: Results },
          { path: 'audit', component: Audit },
          { path: '**', children: [] },
        ]),
      ],
    });
    http = TestBed.inject(HttpTestingController);
    harness = await RouterTestingHarness.create();
    page = harness.fixture.nativeElement;
  });
  afterEach(() => vi.restoreAllMocks());

  const settle = async () => {
    harness.detectChanges();
    await harness.fixture.whenStable();
    harness.detectChanges();
  };
  const button = (text: string) => [...page.querySelectorAll('button')].find((b) => b.textContent!.trim() === text)!;
  const field = (label: string) =>
    [...page.querySelectorAll('mat-form-field')]
      .find((f) => f.querySelector('mat-label')!.textContent === label)!
      .querySelector<HTMLInputElement>('input, select')!;
  const fill = async (label: string, value: string) => {
    field(label).value = value;
    field(label).dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
  };
  /** Answers the one open question to this address, and returns what was asked. */
  const answer = async (url: string, rows: unknown[]) => {
    const r = http.expectOne((q) => q.url === url);
    r.flush(rows);
    await settle();
    return Object.fromEntries(r.request.params.keys().map((k) => [k, r.request.params.get(k)]));
  };
  const openResults = async (query = '') => {
    await harness.navigateByUrl('/results' + query);
    http.expectOne('/api/environments').flush({ environments: [{ name: 'mesh' }], guardrails: {} });
    await settle();
  };

  it('shows older results page by page', async () => {
    await openResults();
    expect(await answer('/api/runs', runs(120, 50))).toEqual({ state: 'finished', limit: '50' });
    button('Show older').click();
    expect(await answer('/api/runs', runs(70, 20))).toEqual({ state: 'finished', limit: '50', before: 'r71' });
    expect(page.querySelectorAll('tbody tr').length).toBe(70);
    expect(button('Show older')).toBeUndefined();
  });

  it('keeps the filter in the address, and counts both days of a period', async () => {
    await openResults();
    await answer('/api/runs', runs(5, 5));
    await fill('Experiment', ' payments ');
    await answer('/api/runs', []);
    await fill('Result', 'Inconclusive');
    await answer('/api/runs', []);
    await fill('From', '2026-12-01');
    await answer('/api/runs', []);
    await fill('To', '0202-12-01'); // the third digit of the year: nothing is asked yet
    http.expectNone((q) => q.url === '/api/runs');
    await fill('To', '2026-12-01');
    const asked = await answer('/api/runs', []);
    expect(asked['name']).toBe('payments');
    expect(asked['status']).toBe('Inconclusive');
    expect(asked['from']).toBe(new Date(2026, 11, 1).toISOString());
    expect(asked['to']).toBe(new Date(2026, 11, 2).toISOString());
    expect(TestBed.inject(Router).url).toBe('/results?name=payments&status=Inconclusive&from=2026-12-01&to=2026-12-01');
    expect(page.textContent).toContain('No result matches.');

    button('Show all').click();
    await settle();
    expect(await answer('/api/runs', runs(5, 5))).toEqual({ state: 'finished', limit: '50' });
    expect(field('Experiment').value).toBe('');
  });

  it('ignores a year that is still being typed', async () => {
    await openResults('?from=0002-12-01&to=0202-12-01');
    expect(await answer('/api/runs', [])).toEqual({ state: 'finished', limit: '50' });
  });

  it('opens with the filter of a link, also for an environment that is gone', async () => {
    await openResults('?environment=old&status=Failed&from=nonsense');
    expect(await answer('/api/runs', [])).toEqual({ state: 'finished', limit: '50', environment: 'old', status: 'Failed' });
    expect(field('Environment').value).toBe('old');
    expect(field('Result').value).toBe('Failed');
  });

  it('forgets the answer to a filter that was changed meanwhile', async () => {
    await openResults();
    const slow = http.expectOne((q) => q.url === '/api/runs');
    await fill('Started by', 'omar');
    expect(slow.cancelled).toBe(true);
    await answer('/api/runs', runs(3, 1));
    expect(page.querySelectorAll('tbody tr').length).toBe(1);
  });

  it('says so when the server can not be reached, and keeps what is on screen', async () => {
    await openResults();
    await answer('/api/runs', runs(120, 50));
    button('Show older').click();
    http.expectOne((q) => q.url === '/api/runs').flush('', { status: 502, statusText: '' });
    await settle();
    expect(page.querySelector('[role=alert]')!.textContent).toContain("can't be reached");
    expect(page.querySelectorAll('tbody tr').length).toBe(50);
    expect(button('Show older').disabled).toBe(false);
  });

  it('shows no rows of the old filter when the new one can not be asked', async () => {
    await openResults();
    await answer('/api/runs', runs(5, 5));
    await fill('Started by', 'omar');
    http.expectOne((q) => q.url === '/api/runs').flush('', { status: 502, statusText: '' });
    await settle();
    expect(page.querySelectorAll('tbody tr').length).toBe(0);
    expect(page.querySelector('[role=alert]')!.textContent).toContain("can't be reached");
    await fill('Started by', 'sara'); // the fields are still there to try again
    await answer('/api/runs', runs(3, 3));
    expect(page.querySelectorAll('tbody tr').length).toBe(3);
    expect(page.querySelector('[role=alert]')).toBeNull();
  });

  it('puts everything that matches into the file, not only what is on screen', async () => {
    await openResults('?by=sara');
    await answer('/api/runs', runs(503, 50));
    button('Download (CSV)').click();
    expect(await answer('/api/runs', runs(503, 500))).toEqual({ state: 'finished', limit: '500', by: 'sara' });
    expect((await answer('/api/runs', runs(3, 3)))['before']).toBe('r4');
    expect(files.length).toBe(1);
    expect(files[0].name).toMatch(/^chaos-results-\d{4}-\d\d-\d\d\.csv$/);
    const lines = (await files[0].content).trim().split('\r\n');
    expect(lines.length).toBe(504);
    expect(lines[0]).toContain('"Experiment","Result","Reason"');
    expect(lines[503]).toContain(`"'=evil()","No verdict","aborted by sara","mesh","Slow connection","sara","2026-12-01 `);
    expect(page.querySelectorAll('tbody tr').length).toBe(50);
  });

  it('writes no file when a part of it is missing', async () => {
    await openResults();
    await answer('/api/runs', runs(600, 50));
    button('Download (CSV)').click();
    await answer('/api/runs', runs(600, 500));
    http.expectOne((q) => q.url === '/api/runs').flush('', { status: 502, statusText: '' });
    await settle();
    expect(files.length).toBe(0);
    expect(page.querySelector('[role=alert]')!.textContent).toContain("can't be reached");
    expect(button('Download (CSV)').disabled).toBe(false);
  });

  it('shows who did what, with a link to the run or the experiment', async () => {
    const entry = (seq: number, action: string, object: string): AuditEntry => ({
      seq,
      action,
      object,
      at: '2026-12-01T10:00:00Z',
      user: 'sara',
    });
    await harness.navigateByUrl('/audit');
    await settle();
    await answer('/api/audit', [entry(3, 'run.start', 'r1'), entry(2, 'experiment.edit', 'e1'), entry(1, 'user.create', 'omar')]);
    const rows = [...page.querySelectorAll('tbody tr')];
    expect(rows.map((r) => r.querySelector('a')?.getAttribute('href'))).toEqual(['/runs/r1', '/experiments/e1', undefined]);
    expect(rows[2].textContent).toContain('Added a user');
    await fill('What', 'run.start');
    expect(await answer('/api/audit', [entry(3, 'run.start', 'r1')])).toEqual({ action: 'run.start', limit: '50' });
  });
});
