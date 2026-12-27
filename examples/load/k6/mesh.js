// k6 load profiles for the demo mesh (design §32.8). One script, chosen by
// K6_PROFILE; it drives the gateway, which fans out across all four stacks.
//
//   docker compose -f examples/load/k6/docker-compose.yml run --rm k6
//   docker compose -f examples/load/k6/docker-compose.yml run --rm -e K6_PROFILE=spike k6
//
// Profiles (the load types in design §2):
//   smoke  50 req/s for 30s: the mesh answers and stays under its thresholds
//   ramp   10 → RAMP_MAX (default 100) req/s over 2m, hold 1m, back down
//   spike  30 req/s, jump to SPIKE_RATE (default 120) req/s for 30s, back to 30
//   soak   50 req/s for SOAK_DURATION (default 30m)
//   step   STEP_START, +STEP_INC every STEP_DURATION (defaults 25, 25, 2m) up to
//          STEP_MAX (300) req/s. Every request is tagged with its stage, and each
//          stage has its own error threshold: the capacity is the highest stage
//          whose http_req_failed{stage:N} passed in the summary. A preview of
//          capacity mode (§15). The run stops once the error rate over the whole
//          run passes 5%, a safety stop that lags the real breaking point
//
// Every request is tagged testid=<profile>, so in Prometheus:
//   sum(rate(k6_http_reqs_total{testid="spike"}[30s]))

import http from 'k6/http';
import { check, fail } from 'k6';
import exec from 'k6/execution';

const PROFILE = __ENV.K6_PROFILE || 'smoke';
const TARGET = __ENV.TARGET || 'http://gateway:8080/work';
const ALLOWED_HOSTS = (__ENV.ALLOWED_HOSTS || 'gateway,localhost').split(',').map((h) => h.trim());

// Design §15: load targets must be in an allowed environment. Refuse to start
// rather than put load on a host nobody listed (a typo, or a prod URL).
const host = (TARGET.match(/^https?:\/\/([^/:]+)/) || [])[1];
if (!host || !ALLOWED_HOSTS.includes(host)) {
  fail(`TARGET host "${host}" is not in ALLOWED_HOSTS (${ALLOWED_HOSTS.join(', ')}); refusing to send load`);
}

const arrival = (stages, startRate) => ({
  executor: 'ramping-arrival-rate',
  startRate,
  timeUnit: '1s',
  preAllocatedVUs: 50,
  maxVUs: 400,
  stages,
});

// Peaks sit under the mesh's measured capacity on a laptop: ~125 req/s from k6
// (on top of loadgen's 30) with no errors; errors start at 150 (design §32.8).
// Raise them to look past the breaking point; the run then fails its thresholds.
// A positive whole number, or refuse to start: 0 or a negative STEP_INC would
// make stepStages() loop forever, and a typo would become NaN.
function positiveInt(name, def) {
  const raw = __ENV[name] || def;
  if (!/^[1-9][0-9]*$/.test(raw)) fail(`${name}="${raw}" must be a positive whole number`);
  return parseInt(raw, 10);
}
// "30s", "2m", "1h" -> milliseconds; refuse anything else.
function durationMs(name, def) {
  const raw = __ENV[name] || def;
  const m = /^([1-9][0-9]*)(s|m|h)$/.exec(raw);
  if (!m) fail(`${name}="${raw}" must look like 30s, 2m or 1h`);
  return parseInt(m[1], 10) * { s: 1000, m: 60000, h: 3600000 }[m[2]];
}

const RAMP_MAX = positiveInt('RAMP_MAX', '100');
const SPIKE_RATE = positiveInt('SPIKE_RATE', '120');
const STEP_START = positiveInt('STEP_START', '25');
const STEP_INC = positiveInt('STEP_INC', '25');
const STEP_MAX = positiveInt('STEP_MAX', '300');
const STEP_HOLD_MS = durationMs('STEP_DURATION', '2m');
const STEP_RAMP_MS = 10000;

const STEP_RATES = [];
for (let rate = STEP_START; rate <= STEP_MAX; rate += STEP_INC) STEP_RATES.push(rate);
if (PROFILE === 'step' && STEP_RATES.length === 0) fail(`STEP_START (${STEP_START}) is above STEP_MAX (${STEP_MAX})`);

function stepStages() {
  return STEP_RATES.flatMap((rate) => [
    { target: rate, duration: `${STEP_RAMP_MS / 1000}s` },
    { target: rate, duration: `${STEP_HOLD_MS / 1000}s` },
  ]);
}

// Which step stage a request belongs to, from the time since the test started.
// The 10s ramp between stages is tagged "ramping" and has no threshold.
function stepTag() {
  const period = STEP_RAMP_MS + STEP_HOLD_MS;
  const elapsed = exec.instance.currentTestRunDuration;
  const i = Math.floor(elapsed / period);
  if (i >= STEP_RATES.length || elapsed - i * period < STEP_RAMP_MS) return 'ramping';
  return String(STEP_RATES[i]);
}

const scenarios = {
  smoke: { executor: 'constant-arrival-rate', rate: 50, timeUnit: '1s', duration: '30s', preAllocatedVUs: 20, maxVUs: 60 },
  ramp: arrival([{ target: RAMP_MAX, duration: '2m' }, { target: RAMP_MAX, duration: '1m' }, { target: 0, duration: '30s' }], 10),
  spike: arrival([{ target: 30, duration: '30s' }, { target: SPIKE_RATE, duration: '5s' }, { target: SPIKE_RATE, duration: '30s' }, { target: 30, duration: '5s' }, { target: 30, duration: '1m' }], 30),
  soak: { executor: 'constant-arrival-rate', rate: 50, timeUnit: '1s', duration: __ENV.SOAK_DURATION || '30m', preAllocatedVUs: 20, maxVUs: 100 },
  step: arrival(stepStages(), STEP_START),
};

if (!scenarios[PROFILE]) {
  fail(`unknown K6_PROFILE "${PROFILE}"; use one of: ${Object.keys(scenarios).join(', ')}`);
}

// Thresholds are the steady state of design §32: under 2% errors, p95 under
// the gateway's 2s upstream timeout. For `step`, k6 thresholds count from the
// start of the run, so error-free early stages dilute later failures: the
// whole-run 5% abort only stops the test, and each stage gets its own
// threshold to read the capacity from.
const failed = PROFILE === 'step'
  ? [{ threshold: 'rate<0.05', abortOnFail: true, delayAbortEval: '30s' }]
  : ['rate<0.02'];
const perStage = PROFILE === 'step'
  ? Object.fromEntries(STEP_RATES.map((r) => [`http_req_failed{stage:${r}}`, ['rate<0.05']]))
  : {};

export const options = {
  scenarios: { [PROFILE]: scenarios[PROFILE] },
  tags: { testid: PROFILE },
  thresholds: {
    http_req_failed: failed,
    http_req_duration: ['p(95)<1500'],
    // Sustained dropped iterations mean k6 could not keep the rate: the result
    // says less about the mesh (design §15, "generator saturated"). A rate, not
    // a count: one drop while k6 adds VUs at the start is normal. When the mesh
    // itself slows down, VUs pile up waiting and drops follow the errors, so
    // read this together with http_req_failed.
    dropped_iterations: ['rate<1'],
    ...perStage,
  },
};

// The end-of-run summary. k6 shows a threshold on a sub-metric with no data as
// passed, so for `step` every stage it never reached would look fine. This
// prints only the stages that had requests, and the capacity: the last stage
// before the first one over 5% errors.
export function handleSummary(data) {
  const m = data.metrics;
  const pct = (x) => `${(100 * x).toFixed(2)}%`;
  const ms = (x) => `${Math.round(x)}ms`;
  const lines = [`k6 ${PROFILE} → ${TARGET}`];
  const reqs = m.http_reqs ? m.http_reqs.values.count : 0;
  const failed = m.http_req_failed ? m.http_req_failed.values : { rate: 0, passes: 0 };
  const dur = m.http_req_duration ? m.http_req_duration.values : {};
  const dropped = m.dropped_iterations ? m.dropped_iterations.values.count : 0;
  lines.push(`  requests ${reqs}, failed ${pct(failed.rate)} (${failed.passes}), p95 ${ms(dur['p(95)'] || 0)}, max ${ms(dur.max || 0)}, dropped ${dropped}`);

  let allOk = true;
  for (const [name, metric] of Object.entries(m)) {
    if (!metric.thresholds || name.includes('{stage:')) continue;
    for (const [expr, t] of Object.entries(metric.thresholds)) {
      allOk = allOk && t.ok;
      lines.push(`  ${t.ok ? '✓' : '✗'} ${name} ${expr}`);
    }
  }

  if (PROFILE === 'step') {
    lines.push('  stage (req/s)   requests   failed');
    let capacity = null;
    let broken = null;
    for (const rate of STEP_RATES) {
      const sm = m[`http_req_failed{stage:${rate}}`];
      const n = sm ? sm.values.passes + sm.values.fails : 0;
      if (n === 0) break; // not reached
      const bad = sm.values.rate >= 0.05;
      lines.push(`  ${String(rate).padStart(13)}   ${String(n).padStart(8)}   ${pct(sm.values.rate).padStart(6)}${bad ? '  ✗' : ''}`);
      if (bad && broken === null) broken = rate;
      if (!bad && broken === null) capacity = rate;
    }
    lines.push(broken === null
      ? `  capacity: at least ${capacity} req/s (no reached stage went over 5% errors)`
      : `  capacity: ${capacity === null ? `below ${STEP_START}` : `${capacity} req/s`} (first stage over 5% errors: ${broken} req/s)`);
  }
  lines.push(allOk ? '  result: all thresholds passed' : '  result: thresholds crossed');
  return { stdout: `${lines.join('\n')}\n` };
}

export default function () {
  const params = { timeout: '5s' };
  if (PROFILE === 'step') params.tags = { stage: stepTag() };
  const res = http.get(TARGET, params);
  check(res, { 'status 200': (r) => r.status === 200 });
}
