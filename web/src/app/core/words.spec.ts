import {
  formatValue,
  limitText,
  paramLabel,
  planText,
  seconds,
  shortDuration,
  statusOf,
  stepResult,
  timeText,
  trafficText,
  windowsText,
} from './words';
import { ExperimentDocument } from './model';

describe('traffic', () => {
  it('is described in one sentence', () => {
    const t = { target: 'gateway', rate: 50 };
    expect(trafficText({ ...t, pattern: 'steady' })).toBe('50 requests per second to gateway');
    expect(trafficText({ ...t, pattern: 'ramp', peak: 90 })).toContain('growing to 90');
    expect(trafficText({ ...t, pattern: 'spike', peak: 90, peakFor: '1m0s' })).toContain('with 90 for 1m during');
    expect(trafficText({ ...t, pattern: 'steps', step: 25, peak: 200, stepFor: '1m0s' })).toBe(
      '50 to 200 requests per second to gateway, 25 more every 1m',
    );
  });
});

describe('the hours of an environment', () => {
  const open = [{ days: ['sun', 'mon', 'tue', 'wed', 'thu'], from: '08:00', to: '18:00' }];
  const windows = { timezone: 'Africa/Cairo', open, openNow: true, opensAt: '2026-12-23T10:00:00Z' };

  it('are one sentence', () => {
    expect(windowsText({ name: 'mesh', windows })).toBe(
      'Experiments in mesh must start and end within these hours: Sun to Thu, 08:00 to 18:00 (Africa/Cairo).',
    );
    expect(windowsText({ name: 'mesh' })).toBe('');
  });

  it('name days that are not in a row one by one', () => {
    const days = (...d: string[]) => windowsText({ name: 'mesh', windows: { ...windows, open: [{ ...open[0], days: d }] } });
    expect(days('mon', 'wed', 'fri')).toContain(': Mon, Wed, Fri, 08:00');
    expect(days('sat', 'sun')).toContain(': Sat, Sun, 08:00');
    expect(days('fri', 'sat', 'sun')).toContain(': Fri to Sun, 08:00');
  });

  it('say when it opens, on the clock of the environment', () => {
    const closed = { ...windows, openNow: false, timezone: 'Not/InThisBrowser', opensAt: '2026-12-24T08:00:00+02:00' };
    expect(windowsText({ name: 'mesh', windows: closed })).toContain('It is closed now, and opens Thu 24 Dec, 08:00.');
  });
});

describe('the plan of a run', () => {
  const spec = { environment: 'mesh', steadyState: [], recovery: { within: '60s' }, observation: { interval: '5s', maxGaps: 1 } };
  const doc = (rest: Pick<ExperimentDocument['spec'], 'target' | 'fault' | 'duration' | 'load'>): ExperimentDocument => ({
    apiVersion: '',
    kind: '',
    metadata: { name: '', team: '' },
    spec: { ...spec, ...rest },
  });

  it('says where, with which values, and for how long', () => {
    const load = { type: 'k6', params: { target: 'gateway', pattern: 'steady' as const, rate: 20 } };
    expect(
      planText(
        doc({ target: { kind: 'toxiproxy' }, fault: { type: 'x', params: { proxy: 'payments', latencyMs: 500 } }, duration: '2m0s', load }),
      ),
    ).toBe('Proxy: payments · Latency (milliseconds): 500 · for 2m · 20 requests per second to gateway');
    expect(
      planText(
        doc({ target: { kind: 'kubernetes', namespace: 'shop', selector: { app: 'cart' } }, fault: { type: 'x' }, duration: '30s' }),
      ),
    ).toBe('shop, app=cart · for 30s');
  });
});

describe('words', () => {
  it('reads and shortens durations as the server writes them', () => {
    expect(seconds('1m30s')).toBe(90);
    expect(seconds('1h0m0s')).toBe(3600);
    expect(seconds('500ms')).toBe(0.5);
    for (const bad of ['', '5', '-5s', '5 min', '1.s', undefined]) expect(seconds(bad)).toBeNull();
    expect(['2m0s', '1h0m0s', '1h30m0s', '45s', '10s', '1m30s'].map(shortDuration)).toEqual(['2m', '1h', '1h30m', '45s', '10s', '1m30s']);
  });

  it('shows values in the unit of the check', () => {
    expect(formatValue(0.0123, 'ratio')).toBe('1.23 %');
    expect(formatValue(0.25, 'seconds')).toBe('250 ms');
    expect(formatValue(12.5, 'perSecond')).toBe('12.5 per second');
    expect(formatValue(0)).toBe('0');
    expect(formatValue(undefined)).toBe('–');
    expect(limitText({ min: 0, max: 0.01 }, 'ratio')).toBe('at least 0 % and at most 1 %');
    expect(limitText({})).toBe('no limit');
  });

  it('names parameters in plain words', () => {
    expect(paramLabel({ name: 'latencyMs' })).toBe('Latency (milliseconds)');
    expect(paramLabel({ name: 'gracePeriodSeconds' })).toBe('Grace period (seconds)');
    expect(paramLabel({ name: 'proxy' })).toBe('Proxy');
    expect(paramLabel({ name: 'lossPercent' })).toBe('Loss (percent)');
    expect(paramLabel({ name: 'sizeMB' })).toBe('Size (megabytes)');
    expect(paramLabel({ name: 'rateKBps' })).toBe('Rate (kilobytes per second)');
    expect(paramLabel({ name: 'pieceBytes' })).toBe('Piece (bytes)');
  });

  it('never shows a lost run as if its experiment went on', () => {
    expect(statusOf({ state: 'Recovering', status: 'Observing', abortRequested: false }).text).toBe('Undoing the fault');
    expect(statusOf({ state: 'Running', status: 'Observing', abortRequested: true }).text).toBe('Stopping');
    expect(statusOf({ state: 'Done', status: 'NeedsManualIntervention', abortRequested: true }).tone).toBe('bad');
    expect(statusOf({ state: 'Running', status: 'SomethingNew', abortRequested: false }).text).toBe('SomethingNew');
  });

  it('never speaks of a fault in a search for the traffic limit', () => {
    const run = { state: 'Running' as const, abortRequested: false, fault: '' };
    for (const status of ['PreCheck', 'Observing', 'Verifying', 'RecoveryPending']) {
      expect(statusOf({ ...run, status }).meaning).not.toMatch(/fault|broken/);
    }
    for (const status of ['Measured', 'Passed', 'Failed', 'Inconclusive', 'Skipped', 'Rejected', 'DryRun', 'Cancelled', 'Error']) {
      expect(statusOf({ ...run, state: 'Done', status }).meaning, status).not.toMatch(/fault|broken/);
    }
  });

  it('says what became of a step', () => {
    const s = { rate: 50, sent: 50, failed: 0, averageMs: 1 };
    expect(stepResult({ ...s, result: 'held' })).toBe('held');
    expect(stepResult({ ...s, result: 'broke', why: 'errors = 0.5' })).toBe('broke: errors = 0.5');
    expect([timeText(480), timeText(90), timeText(45), timeText(0)]).toEqual(['8m', '1m30s', '45s', '0s']);
  });
});
