import { emptyForm, mistakes, sameDocument, newCheck, stepRates, toDocument, toForm, useService, useTemplate } from './experiment-form';
import { CheckTemplates, ExperimentDocument, Limits, Plugin } from './model';

const ready: CheckTemplates = {
  services: ['gateway', 'orders'],
  templates: [
    {
      id: 'error-rate',
      name: 'Error rate',
      description: '',
      unit: 'ratio',
      max: 0.01,
      queries: { gateway: 'err(gateway)', orders: 'err(orders)' },
    },
    {
      id: 'rate',
      name: 'Requests',
      description: '',
      unit: 'perSecond',
      min: 0.5,
      for: '10s',
      queries: { gateway: 'req(gateway)', orders: 'req(orders)' },
    },
  ],
};
const plugin = (name: string, targetKind: string, usesBlastRadius: boolean): Plugin => ({
  info: { name, targetKind, usesBlastRadius, description: '', params: [] },
  allowed: true,
});
const docker = plugin('docker.container-stop', 'docker', true);
const proxy = plugin('toxiproxy.latency', 'toxiproxy', false);
const rules: Limits = { maxDuration: '10m0s', maxBlastRadiusPercent: 50, maxTargets: 3 };

const saved: ExperimentDocument = {
  apiVersion: 'chaos/v1',
  kind: 'Experiment',
  metadata: { name: 'stop inventory', team: 'inventory', labels: { tier: 'one' } },
  spec: {
    environment: 'mesh',
    target: { kind: 'docker', selector: { app: 'inventory' } },
    fault: { type: 'docker.container-stop', params: { mode: 'stop' } },
    blastRadius: { mode: 'percent', value: 50, minHealthyRemaining: 0, allowFullOutage: true },
    duration: '45s',
    steadyState: [
      { name: 'errors', query: 'err(orders)', max: 0 },
      { name: 'own', query: 'up', min: 1, for: '5s' },
    ],
    abortWhen: [{ ref: 'errors', max: 0.15, for: '15s' }],
    recovery: { within: '1m' },
    observation: { interval: '5s', maxGaps: 3 },
  },
};

describe('experiment form', () => {
  it('opens and saves an experiment without changing it, hidden fields included', () => {
    expect(toDocument(toForm(saved, ready), docker, saved)).toEqual(saved);
  });

  it('recognises a ready-made check by its query', () => {
    const [errors, own] = toForm(saved, ready).checks;
    expect([errors.template, errors.service]).toEqual(['error-rate', 'orders']);
    expect(own.template).toBe('');
  });

  it('keeps an early stop with its check when the check is renamed', () => {
    const f = toForm(saved, ready);
    f.checks[0].name = 'orders errors';
    expect(toDocument(f, docker, saved).spec.abortWhen?.[0].ref).toBe('orders errors');
  });

  it('keeps a limit of 0, but not an empty one', () => {
    const f = toForm(saved, ready);
    f.stops[0].max = null;
    f.stops[0].min = 0;
    const doc = toDocument(f, docker, saved);
    expect(doc.spec.steadyState[0].max).toBe(0);
    expect(doc.spec.abortWhen?.[0]).toEqual({ ref: 'errors', min: 0, for: '15s' });
  });

  it('drops what another kind of fault does not use', () => {
    const f = toForm(saved, ready);
    f.fault = proxy.info.name;
    f.params = { proxy: 'orders', latencyMs: 100, jitterMs: null, stream: '' };
    const { spec } = toDocument(f, proxy, saved);
    expect(spec.target).toEqual({ kind: 'toxiproxy' });
    expect(spec.blastRadius).toBeUndefined();
    expect(spec.fault?.params).toEqual({ proxy: 'orders', latencyMs: 100 });
  });

  it('fills a check from a template and follows the service', () => {
    const row = newCheck(ready);
    expect(row).toMatchObject({ name: 'gateway-error-rate', query: 'err(gateway)', max: 0.01, min: null });
    useService(row, 'orders', ready);
    expect(row).toMatchObject({ name: 'orders-error-rate', query: 'err(orders)' });
    useTemplate(row, 'rate', ready);
    expect(row).toMatchObject({ name: 'orders-rate', min: 0.5, max: null, for: '10s' });
    row.name = 'my own name';
    useService(row, 'gateway', ready);
    expect(row.name).toBe('my own name');
    useTemplate(row, '', ready);
    expect(row).toMatchObject({ template: '', query: 'req(gateway)' });
  });

  it('finds a document the same however the server writes it, but not a changed one', () => {
    const mine = structuredClone(saved);
    mine.spec.fault = { type: 'x', params: { proxy: 'orders', latencyMs: 200 } };
    mine.spec.duration = '60s';
    mine.spec.steadyState[0].for = '0s';
    const servers = structuredClone(mine);
    servers.spec.fault = { params: { latencyMs: 200, proxy: 'orders' }, type: 'x' };
    servers.spec.duration = '1m0s';
    delete servers.spec.steadyState[0].for;
    expect(sameDocument(mine, servers)).toBe(true);
    servers.spec.fault.params!['latencyMs'] = 201;
    expect(sameDocument(mine, servers)).toBe(false);
    expect(sameDocument(mine, undefined)).toBe(false);
  });

  it('keeps extra traffic through an edit, with only the settings of its pattern', () => {
    const load = { type: 'k6', params: { target: 'gateway', pattern: 'spike' as const, rate: 50, peak: 100, peakFor: '20s' } };
    const doc = { ...saved, spec: { ...saved.spec, load } };
    const f = toForm(doc, ready);
    expect(toDocument(f, docker, doc)).toEqual(doc);
    f.traffic.pattern = 'ramp';
    expect(toDocument(f, docker, doc).spec.load?.params).toEqual({ target: 'gateway', pattern: 'ramp', rate: 50, peak: 100 });
    f.traffic.pattern = 'steady';
    expect(toDocument(f, docker, doc).spec.load?.params).toEqual({ target: 'gateway', pattern: 'steady', rate: 50 });
    f.traffic.target = '';
    expect(toDocument(f, docker, doc).spec).not.toHaveProperty('load');
    const slower = structuredClone(doc);
    slower.spec.load.params.peakFor = '0m20s';
    expect(sameDocument(doc, slower)).toBe(true);
  });

  const searching: ExperimentDocument = {
    ...saved,
    spec: {
      environment: 'mesh',
      target: { kind: '' },
      load: { type: 'k6', params: { target: 'gateway', pattern: 'steps', rate: 25, step: 25, peak: 100, stepFor: '1m0s', goal: 50 } },
      duration: '4m0s',
      steadyState: saved.spec.steadyState,
      recovery: { within: '1m' },
      observation: { interval: '5s', maxGaps: 3 },
    },
  };

  it('opens a search for the traffic limit and saves it without a fault, a target or a length', () => {
    const f = toForm(searching, ready);
    expect(f.search).toBe(true);
    const doc = toDocument(f, docker, searching);
    expect(doc.spec).not.toHaveProperty('fault');
    expect(doc.spec).not.toHaveProperty('blastRadius');
    expect(doc.spec).not.toHaveProperty('duration');
    expect(doc.spec.target).toEqual({ kind: '' });
    expect(doc.spec.load!.params).toEqual({ target: 'gateway', pattern: 'steps', rate: 25, step: 25, peak: 100, stepFor: '1m', goal: 50 });
    f.steps.goal = null;
    expect(toDocument(f, docker, searching).spec.load!.params).not.toHaveProperty('goal');
  });

  it('changes a search into a fault without extra traffic, and back', () => {
    const f = toForm(searching, ready);
    f.search = false;
    f.fault = 'toxiproxy.latency';
    const doc = toDocument(f, proxy, searching);
    expect(doc.spec.fault?.type).toBe('toxiproxy.latency');
    expect(doc.spec.duration).toBeTruthy();
    expect(doc.spec).not.toHaveProperty('load'); // nobody asked for it
    f.search = true;
    expect(toDocument(f, proxy, searching).spec.load?.params.peak).toBe(100);
  });

  it('lists the steps, and none when the numbers do not add up', () => {
    const s = { target: 'gateway', rate: 25, step: 25, peak: 100, stepFor: '1m', goal: null };
    expect(stepRates(s)).toEqual([25, 50, 75, 100]);
    for (const bad of [{ peak: 110 }, { peak: 25 }, { step: 0 }, { step: null }, { rate: 1.5 }]) {
      expect(stepRates({ ...s, ...bad })).toEqual([]);
    }
  });

  it('names the mistakes of a search', () => {
    const allowed = { targets: ['gateway'], limit: 125, hardLimit: 1000, version: 0, previous: 0, updatedBy: '', updatedAt: '' };
    const f = toForm(searching, ready);
    const found = (steps: Partial<typeof f.steps>) =>
      mistakes({ ...f, steps: { ...f.steps, ...steps } }, undefined, rules, allowed).join('\n');
    expect(found({})).toBe('');
    expect(found({ target: '' })).toContain('Choose where to send');
    expect(found({ peak: 150 })).toContain('Last step: at most 125');
    expect(found({ peak: 110 })).toContain("can't be reached");
    expect(found({ peak: 20 })).toContain('more than the first step');
    expect(found({ goal: 60 })).toContain('choose one of the steps');
    expect(found({ stepFor: '30s' })).toContain('at least 40s');
    expect(found({ stepFor: 'soon' })).toContain('at least 40s');
    expect(found({ stepFor: '4m' })).toContain('take 16m: at most 10m');
    expect(found({ rate: 1, step: 1, peak: 100, goal: null })).toContain('at most 20');
    expect(found({ stepFor: '40s' })).toBe(''); // own may be broken for 5s, 10s count
    f.checks[1].for = '30s';
    expect(found({})).toContain('must be shorter than the 30s');
  });

  it('names the mistakes of extra traffic', () => {
    const rules2 = { targets: ['gateway'], limit: 125, hardLimit: 1000, version: 0, previous: 0, updatedBy: '', updatedAt: '' };
    const f = toForm(saved, ready); // 45 s
    const found = (change: Partial<typeof f.traffic>, allowed: typeof rules2 | undefined = rules2) =>
      mistakes(
        { ...f, traffic: { target: 'gateway', pattern: 'steady', rate: 50, peak: 100, peakFor: '20s', ...change } },
        docker,
        rules,
        allowed,
      );
    expect(found({})).toEqual([]);
    expect(found({ pattern: 'spike' })).toEqual([]);
    expect(found({ peak: 9999 })).toEqual([]); // not used by this pattern
    expect(found({ rate: 126 })[0]).toContain('at most 125');
    expect(found({ pattern: 'ramp', peak: 126 })[0]).toContain('at most 125');
    expect(found({ pattern: 'ramp', peak: 50 })[0]).toContain('more than the normal rate');
    expect(found({ pattern: 'spike', peakFor: '31s' })[0]).toContain('two thirds');
    expect(found({ rate: null })[0]).toContain('whole number');
    expect(found({ rate: 1.5 })[0]).toContain('whole number');
    expect(found({}, { ...rules2, limit: 0 })[0]).toContain('switched off');
    expect(found({ target: 'shop' })[0]).toContain('not allowed');
    expect(mistakes({ ...f, traffic: { ...f.traffic, target: 'gateway' } }, docker, rules)[0]).toContain('not allowed');
  });

  it('names every usual mistake', () => {
    const f = emptyForm('mesh', docker.info.name);
    f.duration = '11m';
    f.within = 'soon';
    f.checks = [newCheck(ready), newCheck(ready)];
    f.checks[1].max = null;
    f.stops = [{ check: null, min: null, max: null, for: '' }];
    const found = mistakes(f, docker, rules).join('\n');
    for (const part of [
      'a name',
      'one label',
      'at most 10m',
      'Time to recover',
      'two checks',
      'set at least one limit',
      'choose a health check',
      'Early stop 1: write a time',
    ]) {
      expect(found).toContain(part);
    }
    expect(mistakes(toForm(saved, ready), docker, rules)).toEqual([]);
  });

  it('shows an early stop that names an unknown check as a mistake, and keeps the name', () => {
    const odd = structuredClone(saved);
    odd.spec.abortWhen![0].ref = 'gone';
    const f = toForm(odd, ready);
    expect(mistakes(f, docker, rules)).toEqual(['Early stop 1: choose a health check.']);
    expect(toDocument(f, docker, odd)).toEqual(odd);
  });
});
