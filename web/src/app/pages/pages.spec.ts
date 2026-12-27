import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { Router, provideRouter, withComponentInputBinding } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { provideFormlyCore } from '@ngx-formly/core';
import { withFormlyMaterial } from '@ngx-formly/material';
import { withFormlyFieldNativeSelect } from '@ngx-formly/material/native-select';
import { of } from 'rxjs';
import { Experiment, ExperimentDocument, Schedule } from '../core/model';
import { Session } from '../core/session';
import { Ask } from '../shared/ask';
import { Editor } from './editor';
import { Approvals } from './approvals';
import { RunPage } from './run';
import { SafetyRulesPage } from './safety-rules';
import { Schedules } from './schedules';
import { TeamsPage } from './teams';
import { TrafficLimits } from './traffic-limits';
import { Users } from './users';

const doc: ExperimentDocument = {
  apiVersion: 'chaos/v1',
  kind: 'Experiment',
  metadata: { name: 'slow', team: '' },
  spec: {
    environment: 'mesh',
    target: { kind: 'toxiproxy' },
    fault: { type: 'toxiproxy.latency', params: { proxy: 'orders' } },
    duration: '30s',
    steadyState: [{ name: 'own', query: 'up', min: 1 }],
    recovery: { within: '1m' },
    observation: { interval: '5s', maxGaps: 3 },
  },
};
const saved = (version: number): Experiment => ({
  id: 'e1',
  version,
  name: 'slow',
  team: '',
  environment: 'mesh',
  fault: 'toxiproxy.latency',
  document: doc,
  updatedBy: 'emil',
  updatedAt: '',
  archived: false,
});

const weekly: Schedule = {
  id: 's-1',
  version: 3,
  name: 'Weekly orders',
  on: true,
  plan: { experiments: ['e1'], days: ['mon'], from: '10:00', to: '16:00', timezone: 'Africa/Cairo' },
  savedBy: 'emil',
  savedAt: '',
  nextFrom: '2026-12-28T08:00:00Z',
  nextTo: '2026-12-28T14:00:00Z',
  last: { at: '2026-12-21T09:12:00Z', note: 'the run before it has not ended yet' },
};

describe('pages', () => {
  let http: HttpTestingController;
  let page: HTMLElement;
  let harness: RouterTestingHarness;
  const confirm = vi.fn(() => of(true));
  const reason = vi.fn(() => of<string | undefined>(''));

  const scrolled = vi.fn();
  beforeEach(async () => {
    scrolled.mockClear();
    Element.prototype.scrollIntoView = scrolled; // jsdom has none
    confirm.mockReset().mockReturnValue(of(true));
    reason.mockReset().mockReturnValue(of(''));
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideFormlyCore([...withFormlyMaterial(), withFormlyFieldNativeSelect()]),
        provideRouter(
          [
            { path: 'users', component: Users },
            { path: 'traffic-limits', component: TrafficLimits },
            { path: 'safety-rules', component: SafetyRulesPage },
            { path: 'schedules', component: Schedules },
            { path: 'teams', component: TeamsPage },
            { path: 'approvals', component: Approvals },
            { path: 'report/:id', component: RunPage },
            { path: 'experiments/new', component: Editor },
            { path: 'experiments/:id', component: Editor },
            { path: 'runs/:id', component: Users },
            { path: 'login', children: [] },
          ],
          withComponentInputBinding(),
        ),
        { provide: Ask, useValue: { confirm, reason } },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    TestBed.inject(Session).user.set({ name: 'anna', role: 'admin', team: '', disabled: false, createdAt: '' });
    harness = await RouterTestingHarness.create();
    page = harness.fixture.nativeElement;
  });

  const settle = async () => {
    harness.detectChanges();
    await harness.fixture.whenStable();
    harness.detectChanges();
  };
  const button = (text: string) => [...page.querySelectorAll('button')].find((b) => b.textContent!.trim() === text)!;
  const type = async (name: string, value: string) => {
    const field = page.querySelector<HTMLInputElement>(`[name="${name}"]`)!;
    field.value = value;
    field.dispatchEvent(new Event('input', { bubbles: true }));
    await settle();
  };

  const choose = async (name: string, value: string) => {
    const select = page.querySelector<HTMLSelectElement>(name)!;
    // Formly gives its options values of its own: choose those by their text.
    select.value = [...select.options].find((o) => o.value === value || o.text.trim() === value)!.value;
    select.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
  };

  /** Answers who will be asked before a start. */
  const asked = (...teams: string[]) => http.expectOne('/api/experiments/approvers').flush({ teams });

  async function openEditor(latest = 2, version = 0) {
    await harness.navigateByUrl('/experiments/e1' + (version ? `?version=${version}` : ''));
    http.expectOne('/api/experiments/e1').flush(saved(latest));
    if (version) http.expectOne('/api/experiments/e1?version=' + version).flush(saved(version));
    await answerEditor();
    http.expectOne((r) => r.url === '/api/runs').flush([]);
    await settle();
  }

  async function answerEditor() {
    http.expectOne('/api/plugins').flush([
      {
        allowed: true,
        info: {
          name: 'toxiproxy.latency',
          targetKind: 'toxiproxy',
          description: '',
          usesBlastRadius: false,
          params: [{ name: 'proxy', type: 'string', required: true, description: '' }],
        },
      },
      {
        allowed: true,
        info: {
          name: 'chaosmesh.network-loss',
          targetKind: 'kubernetes',
          description: '',
          usesBlastRadius: true,
          params: [{ name: 'lossPercent', type: 'int', required: true, description: '', min: 1, max: 100 }],
        },
      },
    ]);
    http.expectOne('/api/environments').flush({
      environments: ['mesh', 'lab', 'cluster'].map((name) => ({
        name,
        maxConcurrentRuns: 1,
        proxies: ['orders'],
        allowedFaults: [name === 'cluster' ? 'chaosmesh.network-loss' : 'toxiproxy.latency'],
        services: name === 'cluster' ? [{ name: 'pay', namespace: 'shop', selector: { app: 'pay' } }] : [],
        agents: [],
        agentConnected: true,
        limits: { maxDuration: name === 'lab' ? '1m0s' : '10m0s', maxBlastRadiusPercent: 50, maxTargets: 3 },
        ...(name !== 'lab' && { traffic: rulesOf(125) }),
        ...(name === 'lab' && {
          windows: {
            timezone: 'UTC',
            open: [{ days: ['mon'], from: '08:00', to: '18:00' }],
            openNow: false,
            opensAt: '2026-12-28T08:00:00Z',
          },
        }),
      })),
      guardrails: { maxDuration: '10m0s', maxBlastRadiusPercent: 50, maxTargets: 3, allowedFaults: [] },
    });
    http.expectOne('/api/check-templates?environment=mesh').flush(checksOf('mesh'));
    await settle();
  }
  const rulesOf = (limit: number, version = 0) => ({
    targets: ['gateway'],
    limit,
    hardLimit: 1000,
    version,
    previous: 125,
    updatedBy: 'sara',
    updatedAt: '2026-12-22T10:00:00Z',
  });
  const checksOf = (environment: string) => ({
    services: ['orders'],
    templates: [{ id: 'errors', name: 'Errors', description: '', unit: '', max: 1, queries: { orders: 'errors in ' + environment } }],
  });

  it('shows the real role again when a change is refused', async () => {
    const emil = { name: 'emil', role: 'engineer', disabled: false, createdAt: '2026-12-22T10:00:00Z' };
    await harness.navigateByUrl('/users');
    http.expectOne('/api/users').flush([emil]);
    await settle();
    const select = () => page.querySelector<HTMLSelectElement>('[aria-label="Role of emil"]')!;
    select().value = 'viewer';
    select().dispatchEvent(new Event('change'));
    http.expectOne('/api/users/emil').flush({ code: 'CONFLICT', detail: 'no' }, { status: 409, statusText: '' });
    http.expectOne('/api/users').flush([emil]);
    await settle();
    expect(select().value).toBe('engineer');
    expect(page.querySelector('[role=alert]')?.textContent).toContain('no');
  });

  it('adds a pipeline without a password', async () => {
    const button = (text: string) => [...page.querySelectorAll('button')].find((b) => b.textContent!.trim() === text)!;
    const set = (el: HTMLInputElement | HTMLSelectElement, value: string, event: string) => {
      el.value = value;
      el.dispatchEvent(new Event(event));
    };
    await harness.navigateByUrl('/users');
    http.expectOne('/api/users').flush([]);
    await settle();
    set(page.querySelector<HTMLSelectElement>('select[name=role]')!, 'pipeline', 'change');
    set(page.querySelector<HTMLInputElement>('input[name=name]')!, 'jenkins', 'input');
    await settle();
    expect(page.querySelector('input[name=password]')).toBeNull();
    button('Add user').click();
    expect(http.expectOne({ method: 'POST', url: '/api/users' }).request.body).toEqual({ name: 'jenkins', role: 'pipeline', password: '' });
  });

  it('shows a new token once', async () => {
    const jenkins = { name: 'jenkins', role: 'pipeline', disabled: false, createdAt: '2026-12-22T10:00:00Z' };
    const button = (text: string) => [...page.querySelectorAll('button')].find((b) => b.textContent!.trim() === text)!;
    await harness.navigateByUrl('/users');
    http.expectOne('/api/users').flush([jenkins]);
    await settle();
    expect(page.textContent).toContain('No token');
    expect(page.querySelector('[aria-label="Role of jenkins"]')).toBeNull(); // it stays a pipeline
    expect(page.querySelector('[aria-label="New password for jenkins"]')).toBeNull();
    button('New token').click();
    await settle();
    button('Create token').click();
    const call = http.expectOne('/api/users/jenkins/token');
    expect(call.request.body).toEqual({ days: 90 });
    call.flush({ token: 'chaos_abc', until: '2027-03-24T10:00:00Z' });
    http.expectOne('/api/users').flush([{ ...jenkins, tokenUntil: '2027-03-24T10:00:00Z' }]);
    await settle();
    expect(page.querySelector<HTMLInputElement>('[aria-label="Token of jenkins"]')!.value).toBe('chaos_abc');
    expect(page.textContent).toContain('Token until 24 Mar 2027');
    button('Done').click();
    await settle();
    expect(page.querySelector('[aria-label="Token of jenkins"]')).toBeNull();
  });

  it('gives a service to a team, and shows the real owner again when that is refused', async () => {
    const answer = async (team: string) => {
      http.expectOne('/api/teams').flush({
        teams: ['Money', 'Shop'],
        users: [
          { name: 'nora', role: 'viewer', team: 'Money', disabled: false },
          { name: 'jenkins', role: 'pipeline', team: 'Money', disabled: false },
        ],
        services: [
          { environment: 'mesh', service: 'payments', team, known: true },
          { environment: 'old', service: 'retired', team: 'Money', known: false },
        ],
      });
      await settle();
    };
    const owner = (name: string) => page.querySelector<HTMLSelectElement>(`[aria-label="Owner of ${name}"]`)!;
    const remove = (name: string) => page.querySelector<HTMLButtonElement>(`[aria-label="Delete team ${name}"]`)!;
    await harness.navigateByUrl('/teams');
    await answer('Money');
    expect(owner('payments in mesh').value).toBe('Money');
    expect([...owner('retired in old').options].map((o) => o.text)).toEqual(['Nobody', 'Money']); // only the way out
    expect(remove('Money').disabled).toBe(true);
    expect(remove('Shop').disabled).toBe(false);
    expect(page.textContent).toContain('Nobody in Money can approve');
    await choose('[aria-label="Owner of payments in mesh"]', 'Shop');
    const put = http.expectOne({ method: 'PUT', url: '/api/owners' });
    expect(put.request.body).toEqual({ environment: 'mesh', service: 'payments', from: 'Money', team: 'Shop' });
    put.flush({ code: 'CONFLICT', detail: 'someone was faster' }, { status: 409, statusText: '' });
    await answer('');
    expect(owner('payments in mesh').value).toBe('');
    expect(page.querySelector('[role=alert]')!.textContent).toContain('someone was faster');
    await choose('[aria-label="Team of nora"]', '');
    expect(http.expectOne({ method: 'PUT', url: '/api/users/nora/team' }).request.body).toEqual({ team: '' });
  });

  it('offers an answer only for the teams the person may answer for', async () => {
    const run = {
      runId: 'r1',
      name: 'slow',
      fault: 'toxiproxy.latency',
      environment: 'mesh',
      requestedBy: 'emil',
      state: 'WaitingApproval',
      status: 'WaitingApproval',
      createdAt: '2026-12-23T10:00:00Z',
      approvals: [{ team: 'Money' }, { team: '' }, { team: 'Shop', approved: true, by: 'sara', at: '2026-12-23T10:01:00Z' }],
      mayAnswer: ['Money'],
    };
    await harness.navigateByUrl('/approvals');
    await new Promise((r) => setTimeout(r)); // the first poll
    http.expectOne('/api/runs?state=approval').flush([run]);
    await settle();
    const text = page.textContent!.replace(/\s+/g, ' ');
    expect(text).toContain('The administrators: no answer yet');
    expect(text).toContain('Team Shop: approved by sara');
    expect([...page.querySelectorAll('button')].map((b) => b.getAttribute('aria-label'))).toEqual([
      'Approve for team Money',
      'Decline for team Money',
    ]);
    reason.mockReturnValue(of(undefined)); // changed their mind
    button('Decline').click();
    http.expectNone('/api/runs/r1/approval');
    reason.mockReturnValue(of('release today'));
    button('Decline').click();
    const post = http.expectOne('/api/runs/r1/approval');
    expect(post.request.body).toEqual({ team: 'Money', approved: false, reason: 'release today' });
    post.flush({ code: 'CONFLICT', detail: 'answered already' }, { status: 409, statusText: '' });
    http.expectOne('/api/runs?state=approval').flush([{ ...run, mayAnswer: [] }]);
    await settle();
    expect(page.querySelector('[role=alert]')!.textContent).toContain('answered already');
    expect(page.querySelectorAll('button').length).toBe(0);
  });

  it('shows the hours of the environment, and why a start is refused outside them', async () => {
    await openEditor();
    expect(page.textContent).not.toContain('within these hours');
    await choose('[name=environment]', 'lab');
    http.expectOne('/api/check-templates?environment=lab').flush(checksOf('lab'));
    await settle();
    expect(page.textContent).toContain(
      'Experiments in lab must start and end within these hours: Mon, 08:00 to 18:00 (UTC). It is closed now',
    );
    button('Save and start').click();
    http
      .expectOne('/api/experiments/approvers')
      .flush({ code: 'OUTSIDE_WINDOW', detail: 'It can start from Mon 28 Dec, 08:00 (UTC)' }, { status: 409, statusText: '' });
    await settle();
    expect(page.textContent).toContain('It can start from Mon 28 Dec, 08:00 (UTC)');
    expect(scrolled).toHaveBeenCalledTimes(1); // the reason is below a long form
    expect(confirm).not.toHaveBeenCalled();
  });

  it('says before a start whose approval it needs', async () => {
    await openEditor();
    confirm.mockReturnValue(of(false));
    button('Start').click();
    asked('Money', '');
    expect((confirm.mock.calls as unknown as [{ text: string }][])[0][0].text).toContain(
      'It waits until team Money and the administrators have approved it.',
    );
    http.expectNone('/api/runs');
  });

  it('changes a traffic limit, and shows what someone else set meanwhile', async () => {
    const answer = async (mesh: object) => {
      http.expectOne('/api/environments').flush({
        environments: [{ name: 'mesh', traffic: mesh }, { name: 'lab' }, { name: 'cluster', traffic: rulesOf(125) }],
      });
      await settle();
    };
    const limit = (name: string) => page.querySelector<HTMLInputElement>(`[aria-label="Limit of ${name}"]`)!;
    const save = () => page.querySelector<HTMLButtonElement>('[aria-label="Save the limit of mesh"]')!;
    const write = async (name: string, value: string) => {
      limit(name).value = value;
      limit(name).dispatchEvent(new Event('input', { bubbles: true }));
      await settle();
    };
    await harness.navigateByUrl('/traffic-limits');
    await answer(rulesOf(125));
    expect(page.querySelectorAll('tbody tr').length).toBe(2);
    expect(page.textContent).toContain('Never changed');
    expect(save().disabled).toBe(true);
    await write('cluster', '7');
    await write('mesh', '300');
    save().click();
    const put = http.expectOne({ method: 'PUT', url: '/api/environments/mesh/traffic-limit' });
    expect(put.request.body).toEqual({ limit: 300, version: 0 });
    put.flush({ code: 'CONFLICT' }, { status: 409, statusText: '' });
    await answer(rulesOf(200, 1));
    expect(page.querySelector('[role=alert]')!.textContent).toContain('Someone else');
    expect(limit('mesh').value).toBe('200');
    expect(limit('cluster').value).toBe('7'); // not saved, not lost
    expect(page.textContent).toContain('was 125');
    await write('mesh', '0');
    save().click();
    const off = http.expectOne({ method: 'PUT', url: '/api/environments/mesh/traffic-limit' });
    expect(off.request.body).toEqual({ limit: 0, version: 1 });
    off.flush({});
    await answer(rulesOf(0, 2));
    expect(page.querySelector('[role=status]')!.textContent).toContain('no extra traffic');
  });

  it('makes an environment stricter, and shows what someone else set meanwhile', async () => {
    const file = {
      maxDuration: '10m0s',
      maxBlastRadiusPercent: 50,
      maxTargets: 3,
      allowedFaults: ['toxiproxy.latency', 'kubernetes.pod-kill'],
    };
    const windows = { timezone: 'UTC', open: [{ days: ['mon', 'tue', 'wed'], from: '08:00', to: '18:00' }] };
    const answer = async (rules: object, version = 0) => {
      http.expectOne('/api/rules').flush([
        { environment: 'mesh', file, rules, version, updatedBy: 'sara', updatedAt: '2026-12-22T10:00:00Z' },
        { environment: 'lab', file: { ...file, windows }, rules: {}, version: 0, updatedBy: '', updatedAt: '' },
      ]);
      await settle();
    };
    const card = (name: string) => page.querySelector<HTMLElement>(`section[aria-label="${name}"]`)!;
    const input = (name: string, field: string) => card(name).querySelector<HTMLInputElement>(`[name="${field}"]`)!;
    const write = async (name: string, field: string, value: string) => {
      input(name, field).value = value;
      input(name, field).dispatchEvent(new Event('input', { bubbles: true }));
      await settle();
    };
    const save = (name: string) => card(name).querySelector<HTMLButtonElement>('button[type=submit]')!;
    const tick = async (label: string) => {
      [...card('mesh').querySelectorAll('label')]
        .find((l) => l.textContent.trim() === label)!
        .querySelector('input')!
        .click();
      await settle();
    };
    const put = () => http.expectOne({ method: 'PUT', url: '/api/environments/mesh/rules' });

    await harness.navigateByUrl('/safety-rules');
    await answer({});
    expect(save('mesh').disabled).toBe(true);
    expect(card('lab').textContent).toContain(
      "Mon to Wed, 08:00 to 18:00 (UTC). This is in the settings file, so it can't be changed here.",
    );
    await write('lab', 'targets', '1');
    await write('mesh', 'longest', '11m');
    save('mesh').click();
    await settle();
    expect(card('mesh').querySelector('[role=alert]')!.textContent).toContain('Longest run: at most 10m.');

    await write('mesh', 'longest', '2m');
    await tick('Kill a pod');
    await tick('Only at certain hours');
    button('Add another time').click();
    await settle();
    await tick('Tue'); // of the first time, which goes away again
    button('Remove').click();
    await settle();
    expect([...card('mesh').querySelectorAll('.hours input')].some((i) => (i as HTMLInputElement).checked)).toBe(false);
    await tick('Mon');
    await write('mesh', 'timezone', 'UTC');
    save('mesh').click();
    const first = put();
    expect(first.request.body).toEqual({
      version: 0,
      rules: {
        maxDuration: '2m',
        blockedFaults: ['kubernetes.pod-kill'],
        windows: { timezone: 'UTC', open: [{ days: ['mon'], from: '08:00', to: '18:00' }] },
      },
    });
    first.flush({ code: 'CONFLICT' }, { status: 409, statusText: '' });
    await answer({ maxTargets: 2 }, 1);
    expect(card('mesh').querySelector('[role=alert]')!.textContent).toContain('Someone else');
    expect(input('mesh', 'longest').value).toBe('');
    expect(input('mesh', 'targets').value).toBe('2');
    expect(input('lab', 'targets').value).toBe('1'); // not saved, not lost

    await write('mesh', 'targets', '');
    save('mesh').click();
    const second = put();
    expect(second.request.body).toEqual({ version: 1, rules: {} });
    second.flush({});
    await answer({}, 2);
    expect(card('mesh').querySelector('[role=status]')!.textContent).toContain('Saved');
    expect(card('mesh').textContent).toContain('Last change: sara, 22 Dec 2026');
  });

  it('keeps an experiment within the limits of its environment', async () => {
    await openEditor();
    expect(page.textContent).toContain('at most 10m');
    await choose('[name=environment]', 'lab');
    http.expectOne('/api/check-templates?environment=lab').flush(checksOf('lab'));
    await settle();
    expect(page.textContent).toContain('at most 1m');
    await type('duration', '2m');
    button('Save').click();
    await settle();
    expect(page.querySelector('[role=alert]')!.textContent).toContain('How long: at most 1m.');
  });

  it('adds extra traffic to an experiment, within the limit of the environment', async () => {
    await openEditor();
    expect(page.querySelector('[name=trafficRate]')).toBeNull();
    await choose('[name=trafficTarget]', 'gateway');
    await choose('[name=trafficPattern]', 'spike');
    await type('trafficRate', '40');
    await type('trafficPeak', '126');
    button('Save').click();
    await settle();
    expect(page.querySelector('[role=alert]')!.textContent).toContain('at most 125');
    await type('trafficPeak', '125');
    button('Save').click();
    const { document } = http.expectOne({ method: 'PUT', url: '/api/experiments/e1' }).request.body;
    expect(document.spec.load).toEqual({
      type: 'k6',
      params: { target: 'gateway', pattern: 'spike', rate: 40, peak: 125, peakFor: '20s' },
    });
  });

  it('looks for the traffic limit instead of breaking something', async () => {
    await openEditor();
    page.querySelectorAll<HTMLInputElement>('[name=search]')[1].click();
    await settle();
    expect(page.querySelector('[name=fault]')).toBeNull();
    expect(page.querySelector('[name=duration]')).toBeNull();
    expect(page.querySelector('.sum')!.textContent).toContain('5 steps: 25, 50 … 125 requests per second. Takes at most 5m');
    await type('stepLast', '100');
    await type('stepGoal', '75');
    button('Save and start').click();
    asked();
    const question = (confirm.mock.calls as unknown as [{ text: string }][]).at(-1)![0].text;
    expect(question).toContain('25 to 100 requests per second to gateway, 25 more every 1m, until a health check breaks');
    expect(question).not.toContain('breaks something');
    const { document } = http.expectOne({ method: 'PUT', url: '/api/experiments/e1' }).request.body;
    expect(document.spec.fault).toBeUndefined();
    expect(document.spec.load).toEqual({
      type: 'k6',
      params: { target: 'gateway', pattern: 'steps', rate: 25, step: 25, peak: 100, stepFor: '1m', goal: 75 },
    });
  });

  it('leaves a fault without extra traffic after a look at the search', async () => {
    await openEditor();
    const choices = page.querySelectorAll<HTMLInputElement>('[name=search]');
    choices[1].click();
    await settle();
    choices[0].click();
    await settle();
    expect(page.querySelector<HTMLSelectElement>('[name=trafficTarget]')!.value).toBe('');
    expect(button('Save').disabled).toBe(true); // it is the experiment it was
  });

  it('says so when the chosen environment allows no extra traffic', async () => {
    await openEditor();
    await choose('[name=trafficTarget]', 'gateway');
    await choose('[name=environment]', 'lab');
    http.expectOne('/api/check-templates?environment=lab').flush(checksOf('lab'));
    await settle();
    button('Save').click();
    await settle();
    expect(page.querySelector('[role=alert]')!.textContent).toContain('Extra traffic to gateway is not allowed');
    await choose('[name=trafficTarget]', '');
    expect(page.querySelector('[name=trafficTarget]')).toBeNull();
  });

  it('shows the traffic of a finished run, and what else changed meanwhile', async () => {
    const listeners = new Map<string, (e: unknown) => void>();
    vi.stubGlobal(
      'EventSource',
      class {
        static CLOSED = 2;
        addEventListener = (type: string, f: (e: unknown) => void) => listeners.set(type, f);
        close = () => undefined;
      },
    );
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe = () => undefined;
        disconnect = () => undefined;
      },
    );
    const load = { type: 'k6', params: { target: 'gateway', pattern: 'steady', rate: 100 } };
    const buildUrl = 'https://jenkins.example.com/job/pay/7/';
    const run = { runId: 'r1', state: 'Done', status: 'Passed', name: 'slow', environment: 'mesh', fault: 'x', exitCode: 0, buildUrl };
    const answer = () =>
      http.expectOne('/api/runs/r1').flush({ ...run, document: { ...doc, spec: { ...doc.spec, steadyState: [], load } } });
    await harness.navigateByUrl('/report/r1');
    answer();
    http.expectOne('/api/check-templates?environment=mesh').flush(checksOf('mesh'));
    await settle();
    expect(page.textContent).toContain('100 requests per second to gateway');
    expect(page.querySelector<HTMLAnchorElement>('a[target=_blank]')!.href).toBe(buildUrl);
    expect(page.textContent).toContain('Nothing was sent.');
    listeners.get('end')!({});
    await settle();
    answer();
    http.expectOne('/api/runs/r1/report').flush({
      status: 'Passed',
      reason: '',
      traffic: { ...load.params, sent: 12000, failed: 60, dropped: 3, averageMs: 45 },
      notes: ['pod b was evicted'],
    });
    await settle();
    expect([...page.querySelectorAll('.verdict li')].map((l) => l.textContent)).toEqual(['pod b was evicted']);
    const text = page.querySelector('dl.traffic')!.textContent!;
    for (const part of ['12,000', '60 (0.5 %)', '3', '45 ms']) expect(text).toContain(part);
    vi.unstubAllGlobals();
  });

  it('shows the steps of a search, live and in the report', async () => {
    const listeners = new Map<string, (e: unknown) => void>();
    vi.stubGlobal(
      'EventSource',
      class {
        static CLOSED = 2;
        addEventListener = (type: string, f: (e: unknown) => void) => listeners.set(type, f);
        close = () => undefined;
      },
    );
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe = () => undefined;
        disconnect = () => undefined;
      },
    );
    const load = { type: 'k6', params: { target: 'gateway', pattern: 'steps', rate: 25, step: 25, peak: 100, stepFor: '1m0s' } };
    const answer = (run: object) =>
      http.expectOne('/api/runs/r1').flush({
        ...{ runId: 'r1', name: 'limit', environment: 'mesh', fault: '', exitCode: 0, ...run },
        document: { ...doc, spec: { ...doc.spec, fault: undefined, steadyState: [], duration: '4m0s', load } },
      });
    await harness.navigateByUrl('/report/r1');
    answer({ state: 'Running', status: 'Observing' });
    http.expectOne('/api/check-templates?environment=mesh').flush(checksOf('mesh'));
    await settle();
    const step = (seq: number, s: object) =>
      listeners.get('run')!({
        lastEventId: String(seq),
        data: JSON.stringify({ time: '2026-12-23T10:00:00Z', type: 'step', message: '', step: { sent: 0, failed: 0, averageMs: 0, ...s } }),
      });
    step(1, { rate: 25, result: 'running' });
    step(2, { rate: 25, result: 'held', sent: 25, averageMs: 95 });
    step(3, { rate: 50, result: 'running' });
    await settle();
    const rows = () =>
      [...page.querySelectorAll<HTMLTableRowElement>('.steps tbody tr')].map((r) =>
        [...r.cells].map((c) => c.textContent!.trim()).join(' | '),
      );
    expect(rows()).toEqual(['25 | 25 | 0 % | 95 ms | held', '50 | – | – | – | running now']);
    expect(page.querySelector('.verdict')!.textContent).toContain('Raising the traffic');
    listeners.get('end')!({});
    await settle();
    answer({ state: 'Done', status: 'Measured', reason: 'holds 25 extra requests/s, breaks at 50' });
    const steps = [
      { rate: 25, result: 'held', sent: 25, failed: 0, averageMs: 95 },
      { rate: 50, result: 'broke', why: 'errors = 0.5', sent: 49, failed: 0.31, averageMs: 2400 },
    ];
    http.expectOne('/api/runs/r1/report').flush({ status: 'Measured', reason: '', limit: { held: 25, brokeAt: 50, steps } });
    await settle();
    expect(rows()[1]).toBe('50 | 49 | 31 % | 2.4 s | broke: errors = 0.5');
    expect(page.textContent).toContain('None: traffic limit');
    vi.unstubAllGlobals();
  });

  it('opens an experiment as saved and notices a change', async () => {
    await openEditor();
    expect(button('Save').disabled).toBe(true);
    await type('duration', '40s');
    expect(button('Save').disabled).toBe(false);
    await type('duration', '30s');
    expect(button('Save').disabled).toBe(true);
  });

  it('asks before another version replaces unsaved changes', async () => {
    await openEditor();
    await type('duration', '40s');
    confirm.mockReturnValue(of(false));
    const version = page.querySelector<HTMLSelectElement>('[name=version]')!;
    version.value = '1';
    version.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
    expect(confirm).toHaveBeenCalledOnce();
    expect(version.value).toBe('2');
    expect(page.querySelector<HTMLInputElement>('[name=duration]')!.value).toBe('40s');
  });

  it('locks the fields while a save is on its way', async () => {
    await openEditor();
    await type('duration', '40s');
    button('Save').click();
    await settle();
    expect(page.querySelector('fieldset')!.disabled).toBe(true);
    http.expectOne({ method: 'PUT', url: '/api/experiments/e1' }).flush(saved(3));
    await settle();
    expect(page.querySelector('fieldset')!.disabled).toBe(false);
  });

  it('gives unsaved changes back after the session ended, but only to their owner', async () => {
    const session = TestBed.inject(Session);
    const anna = session.user()!;
    const signIn = async (name: string) => {
      session.user.set(null);
      await harness.navigateByUrl('/login');
      session.user.set({ ...anna, name });
      await openEditor(3); // someone saved meanwhile
    };
    const duration = () => page.querySelector<HTMLInputElement>('[name=duration]')!.value;
    await openEditor();
    await type('duration', '40s');
    await signIn('anna');
    expect(duration()).toBe('40s');
    expect(page.textContent).toContain('are back');
    button('Save').click();
    const save = http.expectOne({ method: 'PUT', url: '/api/experiments/e1' });
    expect(save.request.body.version).toBe(2); // so the server reports the conflict
    save.flush({ code: 'CONFLICT' }, { status: 409, statusText: '' });
    await settle();
    await signIn('emil');
    expect(duration()).toBe('30s');
    await signIn('anna');
    expect(duration()).toBe('30s');
  });

  it('offers the checks of the environment on screen, also after a sign-in, and none if they are missing', async () => {
    const session = TestBed.inject(Session);
    const anna = session.user()!;
    const check = () => page.querySelector<HTMLSelectElement>('[name^=template]')!;
    const lab = '/api/check-templates?environment=lab';
    await openEditor();
    await choose('[name=environment]', 'lab');
    http.expectOne(lab).flush(null, { status: 503, statusText: '' });
    await settle();
    expect([...check().options].map((o) => o.value)).toEqual(['']);

    session.user.set(null);
    await harness.navigateByUrl('/login');
    session.user.set(anna);
    await openEditor();
    http.expectOne(lab).flush(checksOf('lab'));
    await settle();
    await choose('[name^=template]', 'errors');
    button('Save').click();
    const { document } = http.expectOne({ method: 'PUT', url: '/api/experiments/e1' }).request.body;
    expect(document.spec).toMatchObject({ environment: 'lab', steadyState: [{ query: 'errors in lab' }] });
  });

  it('offers only the faults of the environment, and its services by name', async () => {
    await openEditor();
    const faults = () => [...page.querySelectorAll<HTMLOptionElement>('[name=fault] option')].map((o) => o.text.trim());
    expect(faults()).toEqual(['Slow connection']);

    await choose('[name=environment]', 'cluster');
    http.expectOne('/api/check-templates?environment=cluster').flush(checksOf('cluster'));
    await settle();
    expect(faults()).toEqual(['Lose packets']);
    expect(page.querySelector('[name=namespace]')).toBeNull();

    await choose('[name=target]', 'pay');
    await type('value', '1');
    page.querySelector<HTMLInputElement>('formly-form input')!.value = '40';
    page.querySelector('formly-form input')!.dispatchEvent(new Event('input', { bubbles: true }));
    await settle();
    button('Save').click();
    const { document } = http.expectOne({ method: 'PUT', url: '/api/experiments/e1' }).request.body;
    expect(document.spec).toMatchObject({
      target: { kind: 'kubernetes', namespace: 'shop', selector: { app: 'pay' } },
      fault: { type: 'chaosmesh.network-loss', params: { lossPercent: 40 } },
    });
  });

  it('moves a ready-made check to a service of the chosen environment', async () => {
    await openEditor();
    await choose('[name^=template]', 'errors');
    await choose('[name=environment]', 'cluster');
    http.expectOne('/api/check-templates?environment=cluster').flush({
      services: ['pay'],
      templates: [{ id: 'errors', name: 'Errors', description: '', unit: '', max: 1, queries: { pay: 'errors of pay' } }],
    });
    await settle();
    expect(page.querySelector<HTMLSelectElement>('[name^=template]')!.value).toBe('errors');
    await choose('[name=target]', 'pay');
    page.querySelector<HTMLInputElement>('formly-form input')!.value = '40';
    page.querySelector('formly-form input')!.dispatchEvent(new Event('input', { bubbles: true }));
    await settle();
    button('Save').click();
    const { document } = http.expectOne({ method: 'PUT', url: '/api/experiments/e1' }).request.body;
    expect(document.spec.steadyState).toMatchObject([{ name: 'pay-errors', query: 'errors of pay' }]);
  });

  it('lets other pods be chosen by namespace and labels', async () => {
    await openEditor();
    await choose('[name=environment]', 'cluster');
    http.expectOne('/api/check-templates?environment=cluster').flush(checksOf('cluster'));
    await settle();
    await choose('[name=target]', 'pay');
    await choose('[name=target]', 'other pods');
    expect(page.querySelector<HTMLInputElement>('[name=namespace]')!.value).toBe('shop');
    await type('value0', 'web');
    expect(page.querySelector<HTMLSelectElement>('[name=target]')!.value).toBe('other pods');
  });

  it('opens the chosen version also after a start was refused', async () => {
    const refused = async () => {
      http.expectOne('/api/runs').flush({ code: 'KILL_SWITCH_ACTIVE' }, { status: 423, statusText: '' });
      await settle();
    };
    await openEditor(2, 1);
    await type('duration', '40s');
    button('Save and start').click();
    asked();
    http.expectOne({ method: 'PUT', url: '/api/experiments/e1' }).flush(saved(3));
    await refused();
    await choose('[name=version]', '1');
    http.expectOne('/api/experiments/e1').flush(saved(3)); // the address says version 1 already
    http.expectOne('/api/experiments/e1?version=1').flush(saved(1));
    await answerEditor();
    http.expectOne((r) => r.url === '/api/runs').flush([]);
    await settle();
    expect(page.querySelector<HTMLSelectElement>('[name=version]')!.value).toBe('1');
    expect(page.textContent).toContain('You are looking at an old version');

    await harness.navigateByUrl('/experiments/new');
    await answerEditor();
    await type('name', 'slow');
    await choose('.params select', 'orders');
    button('Save and start').click();
    asked();
    http.expectOne({ method: 'POST', url: '/api/experiments' }).flush(saved(1));
    await refused();
    await type('duration', '40s');
    button('Save and start').click();
    asked();
    http.expectOne({ method: 'PUT', url: '/api/experiments/e1' }).flush(saved(2));
    await refused();
    await choose('[name=version]', '1');
    expect(TestBed.inject(Router).url).toBe('/experiments/e1?version=1');
  });

  it('still says that a new experiment was saved when its own page is open', async () => {
    await harness.navigateByUrl('/experiments/new');
    await answerEditor();
    await type('name', 'slow');
    await choose('.params select', 'orders');
    button('Save').click();
    http.expectOne({ method: 'POST', url: '/api/experiments' }).flush(saved(1));
    await settle();
    http.expectOne('/api/experiments/e1').flush(saved(1));
    await answerEditor();
    expect(TestBed.inject(Router).url).toBe('/experiments/e1');
    expect(page.textContent).toContain('Saved as version 1');
  });

  it('can still save after a failed "Save mine as a copy"', async () => {
    await openEditor();
    await type('duration', '40s');
    button('Save').click();
    http.expectOne({ method: 'PUT', url: '/api/experiments/e1' }).flush({ code: 'CONFLICT' }, { status: 409, statusText: '' });
    await settle();
    button('Save mine as a copy').click();
    button('Save mine as a copy').click(); // a double click makes one copy
    const copy = http.expectOne({ method: 'POST', url: '/api/experiments' });
    expect(copy.request.body.document).toMatchObject({ metadata: { name: 'slow-copy' }, spec: { duration: '40s' } });
    copy.flush(null, { status: 502, statusText: '' });
    await settle();
    expect(page.querySelector<HTMLInputElement>('[name=name]')!.value).toBe('slow');
    button('Save').click();
    http.expectOne({ method: 'PUT', url: '/api/experiments/e1' });
  });

  it('repeats a start that got no answer with the same key, but a refused one with a new key', async () => {
    await openEditor();
    const start = async (status: number, code?: string) => {
      button('Start').click();
      asked();
      const r = http.expectOne('/api/runs');
      r.flush({ code }, { status, statusText: '' });
      await settle();
      return r.request.headers.get('Idempotency-Key');
    };
    const first = await start(502);
    expect(first).toBeTruthy();
    expect(await start(503, 'UNAVAILABLE')).toBe(first);
    expect(await start(409, 'TARGET_BUSY')).toBe(first);
    expect(await start(502)).not.toBe(first);
    expect(TestBed.inject(Router).url).toBe('/experiments/e1');
  });

  describe('schedules', () => {
    const show = async (...all: Schedule[]) => {
      await harness.navigateByUrl('/schedules');
      await new Promise((r) => setTimeout(r)); // the first look
      http.expectOne('/api/experiments?archived=false').flush([saved(1), { ...saved(1), id: 'e2', name: 'stop' }]);
      http.expectOne('/api/schedules').flush(all);
      await settle();
    };
    const tick = async (label: string) => {
      const box = [...page.querySelectorAll('label')].find((l) => l.textContent!.trim().startsWith(label))!.querySelector('input')!;
      box.click();
      await settle();
    };
    const action = async (name: string) => {
      page.querySelector<HTMLButtonElement>(`[aria-label="${name}"]`)!.click();
      await settle();
    };

    it('shows what starts, when, and why it did not start', async () => {
      await show(weekly);
      const row = page.querySelector('tbody tr')!.textContent!.replace(/\s+/g, ' ');
      expect(row).toContain('Weekly orders by emil');
      expect(row).toContain('Mon at a random moment between 10:00 and 16:00 (Africa/Cairo)');
      expect(row).toContain('did not start: the run before it has not ended yet');
      expect(page.querySelector('tbody a')!.getAttribute('href')).toBe('/experiments/e1');
    });

    it('links the run that was started, and names what it picks from', async () => {
      await show({ ...weekly, plan: { ...weekly.plan, experiments: ['e1', 'e2'] }, last: { at: '2026-12-21T09:12:00Z', runId: 'r7' } });
      expect(page.querySelector('tbody')!.textContent!.replace(/\s+/g, ' ')).toContain('One of slow, stop');
      expect(page.querySelector('a[href="/runs/r7"]')).toBeTruthy();
    });

    it('creates one', async () => {
      await show();
      expect(page.textContent).toContain('Nothing starts by itself yet.');
      button('New schedule').click();
      await settle();
      button('Save').click();
      await settle();
      expect(page.querySelector('[role=alert]')!.textContent).toContain('Give the schedule a name.');
      await type('name', ' Daily ');
      await type('timezone', 'UTC');
      await tick('stop');
      await tick('Tue');
      button('Save').click();
      const req = http.expectOne('/api/schedules');
      expect(req.request.method).toBe('POST');
      expect(req.request.body).toEqual({
        name: 'Daily',
        on: true,
        plan: { experiments: ['e2'], days: ['tue'], from: '10:00', timezone: 'UTC' },
        version: 0,
      });
      req.flush(weekly);
      http.expectOne('/api/schedules').flush([weekly]);
      await settle();
      expect(page.querySelector('[role=status]')!.textContent).toContain('Saved.');
      expect(page.querySelector('form')).toBeNull();
    });

    it('finds an experiment, without saving on Enter or hiding what is chosen', async () => {
      await harness.navigateByUrl('/schedules');
      await new Promise((r) => setTimeout(r));
      const many = Array.from({ length: 9 }, (_, i) => ({ ...saved(1), id: 'x' + i, name: 'test ' + i }));
      http.expectOne('/api/experiments?archived=false').flush(many);
      http.expectOne('/api/schedules').flush([]);
      await settle();
      button('New schedule').click();
      await settle();
      await tick('test 3');
      await type('search', 'TEST 7');
      expect([...page.querySelectorAll('.choices label')].map((l) => l.textContent!.trim().slice(0, 6))).toEqual(['test 3', 'test 7']);
      const enter = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true });
      page.querySelector('[name=search]')!.dispatchEvent(enter);
      expect(enter.defaultPrevented).toBe(true); // a browser would send the form
    });

    it('changes one, and keeps what was typed when the server refuses it', async () => {
      await show(weekly);
      await action('Change Weekly orders');
      await type('name', 'Weekly');
      button('Save').click();
      const req = http.expectOne('/api/schedules/s-1');
      expect(req.request.method).toBe('PUT');
      expect(req.request.body).toEqual({ name: 'Weekly', on: true, plan: weekly.plan, version: 3 });
      req.flush({ code: 'NEEDS_APPROVAL', detail: 'team Shop must approve' }, { status: 403, statusText: '' });
      await settle();
      expect(page.querySelector('[role=alert]')!.textContent).toContain('team Shop must approve');
      expect(page.querySelector<HTMLInputElement>('[name=name]')!.value).toBe('Weekly');
    });

    it('asks before it throws changes away', async () => {
      await show(weekly);
      await action('Change Weekly orders');
      await type('name', 'Weekly');
      confirm.mockReturnValue(of(false));
      button('Cancel').click();
      await settle();
      expect(page.querySelector('form')).toBeTruthy();
      confirm.mockReturnValue(of(true));
      button('Cancel').click();
      await settle();
      expect(page.querySelector('form')).toBeNull();
      expect(confirm).toHaveBeenCalledTimes(2);
    });

    it('is switched off and deleted from the list', async () => {
      await show(weekly);
      await action('Switch off Weekly orders');
      const req = http.expectOne('/api/schedules/s-1');
      expect(req.request.body).toEqual({ name: 'Weekly orders', on: false, plan: weekly.plan, version: 3 });
      req.flush({ code: 'CONFLICT', detail: 'x' }, { status: 409, statusText: '' });
      http.expectOne('/api/schedules').flush([{ ...weekly, version: 4 }]);
      await settle();
      expect(page.querySelector('[role=alert]')!.textContent).toContain('Someone else changed this schedule');
      confirm.mockReturnValue(of(false));
      await action('Delete Weekly orders');
      http.expectNone('/api/schedules/s-1');
      confirm.mockReturnValue(of(true));
      await action('Delete Weekly orders');
      const del = http.expectOne('/api/schedules/s-1');
      expect(del.request.method).toBe('DELETE');
      del.flush(null);
      http.expectOne('/api/schedules').flush([]);
      await settle();
      expect(page.querySelector('tbody')).toBeNull();
    });

    it('lets a viewer only read', async () => {
      TestBed.inject(Session).user.set({ name: 'vera', role: 'viewer', team: '', disabled: false, createdAt: '' });
      await show(weekly);
      expect(page.querySelectorAll('button').length).toBe(0);
      expect(page.textContent).toContain('Weekly orders');
    });
  });
});
