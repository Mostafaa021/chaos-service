import { AbortRule, Check, CheckTemplates, ExperimentDocument, Limits, Plugin, Service, TrafficPattern, TrafficRules } from './model';
import { seconds, shortDuration, timeText } from './words';

/** What the editor shows. Unlike the document it is flat and keeps half-filled rows. */
export interface ExperimentForm {
  name: string;
  team: string;
  environment: string;
  fault: string;
  params: Record<string, unknown>;
  namespace: string;
  labels: { key: string; value: string }[];
  blast: { mode: string; value: number | null; minHealthyRemaining: number | null };
  duration: string;
  checks: CheckRow[];
  stops: StopRow[];
  within: string;
  interval: string;
  maxGaps: number | null;
  /** No target: no extra traffic. */
  traffic: {
    target: string;
    pattern: Exclude<TrafficPattern, 'steps'>;
    rate: number | null;
    peak: number | null;
    peakFor: string;
  };
  /** Look for the traffic limit instead of breaking something. */
  search: boolean;
  steps: { target: string; rate: number | null; step: number | null; peak: number | null; stepFor: string; goal: number | null };
}

export interface CheckRow {
  /** Never saved. Lets a stop rule follow its check when that is renamed. */
  uid: number;
  name: string;
  /** Template ID, or "" for a query written by hand. */
  template: string;
  service: string;
  query: string;
  min: number | null;
  max: number | null;
  for: string;
}

export interface StopRow {
  /** uid of a check; a rule of an imported file may name one that doesn't exist. */
  check: number | null;
  missing?: string;
  min: number | null;
  max: number | null;
  for: string;
}

let lastUid = 0;

export function newCheck(environment?: CheckTemplates): CheckRow {
  const row: CheckRow = { uid: ++lastUid, name: '', template: '', service: '', query: '', min: null, max: null, for: '' };
  const t = environment?.templates[0];
  if (t) {
    row.service = environment.services[0] ?? '';
    useTemplate(row, t.id, environment);
  }
  return row;
}

/** Fills a row from a ready-made check; limits go back to that check's defaults. */
export function useTemplate(row: CheckRow, id: string, ready: CheckTemplates): void {
  const t = ready.templates.find((x) => x.id === id);
  row.template = id;
  if (!t) {
    return; // by hand: keep the query as a starting point
  }
  row.service ||= ready.services[0] ?? '';
  row.query = t.queries[row.service] ?? '';
  row.name = `${row.service}-${t.id}`;
  row.min = t.min ?? null;
  row.max = t.max ?? null;
  row.for = shortDuration(t.for);
}

export function useService(row: CheckRow, service: string, ready: CheckTemplates): void {
  const t = ready.templates.find((x) => x.id === row.template);
  if (t && row.name === `${row.service}-${t.id}`) {
    row.name = `${service}-${t.id}`;
  }
  row.service = service;
  row.query = t?.queries[service] ?? row.query;
}

/** The service that stands for exactly these pods. */
export function serviceOf(f: ExperimentForm, services: Service[]): Service | undefined {
  const labels = f.labels.filter((l) => l.key.trim());
  return services.find(
    (s) =>
      s.namespace === f.namespace.trim() &&
      labels.length === Object.keys(s.selector).length &&
      labels.every((l) => s.selector[l.key.trim()] === l.value.trim()),
  );
}

const noTraffic = (): ExperimentForm['traffic'] => ({ target: '', pattern: 'steady', rate: 50, peak: 100, peakFor: '20s' });

const someSteps = (): ExperimentForm['steps'] => ({ target: '', rate: 25, step: 25, peak: 125, stepFor: '1m', goal: null });

/** The rates of a search, or none if the numbers don't add up. */
export function stepRates(s: ExperimentForm['steps']): number[] {
  const [rate, step, peak] = [s.rate ?? 0, s.step ?? 0, s.peak ?? 0];
  if (![rate, step, peak].every(Number.isInteger) || rate < 1 || step < 1 || peak <= rate || (peak - rate) % step) return [];
  return (peak - rate) / step < 1000 ? Array.from({ length: (peak - rate) / step + 1 }, (_, i) => rate + i * step) : [];
}

export function emptyForm(environment: string, fault: string): ExperimentForm {
  return {
    name: '',
    team: '',
    environment,
    fault,
    params: {},
    namespace: '',
    labels: [{ key: '', value: '' }],
    blast: { mode: 'count', value: 1, minHealthyRemaining: 1 },
    duration: '1m',
    checks: [],
    stops: [],
    within: '1m',
    interval: '5s',
    maxGaps: 3,
    traffic: noTraffic(),
    search: false,
    steps: someSteps(),
  };
}

export function toForm(doc: ExperimentDocument, ready: CheckTemplates): ExperimentForm {
  const s = doc.spec;
  const load = s.load?.params;
  const search = load?.pattern === 'steps';
  const checks = (s.steadyState ?? []).map((c): CheckRow => {
    const row: CheckRow = {
      uid: ++lastUid,
      name: c.name,
      template: '',
      service: '',
      query: c.query,
      min: c.min ?? null,
      max: c.max ?? null,
      for: c.for === '0s' ? '' : shortDuration(c.for),
    };
    for (const t of ready.templates) {
      const service = ready.services.find((x) => t.queries[x] === c.query);
      if (service) {
        row.template = t.id;
        row.service = service;
        break;
      }
    }
    return row;
  });
  const stops = (s.abortWhen ?? []).map((a): StopRow => {
    const check = checks.find((c) => c.name === a.ref);
    return {
      check: check?.uid ?? null,
      missing: check ? undefined : a.ref,
      min: a.min ?? null,
      max: a.max ?? null,
      for: shortDuration(a.for),
    };
  });
  const labels = Object.entries(s.target.selector ?? {}).map(([key, value]) => ({ key, value }));
  return {
    name: doc.metadata.name,
    team: doc.metadata.team ?? '',
    environment: s.environment,
    fault: s.fault?.type ?? '',
    params: { ...s.fault?.params },
    namespace: s.target.namespace ?? '',
    labels: labels.length ? labels : [{ key: '', value: '' }],
    blast: {
      mode: s.blastRadius?.mode ?? 'count',
      value: s.blastRadius?.value ?? 1,
      // The server's default without a blast radius is one target, one healthy left.
      minHealthyRemaining: s.blastRadius ? (s.blastRadius.minHealthyRemaining ?? 0) : 1,
    },
    duration: search ? '1m' : shortDuration(s.duration), // that of a search is calculated
    checks,
    stops,
    within: shortDuration(s.recovery?.within),
    interval: shortDuration(s.observation?.interval),
    maxGaps: s.observation?.maxGaps ?? null,
    traffic: {
      ...noTraffic(),
      ...(load && load.pattern !== 'steps' && { ...load, pattern: load.pattern }),
      ...(load?.peakFor && { peakFor: shortDuration(load.peakFor) }),
    },
    search,
    steps: search
      ? {
          target: load.target,
          rate: load.rate,
          step: load.step ?? null,
          peak: load.peak ?? null,
          stepFor: shortDuration(load.stepFor),
          goal: load.goal || null,
        }
      : someSteps(),
  };
}

function limits(row: { min: number | null; max: number | null }): { min?: number; max?: number } {
  return { ...(isNumber(row.min) && { min: row.min }), ...(isNumber(row.max) && { max: row.max }) };
}

function isNumber(v: unknown): v is number {
  return typeof v === 'number' && Number.isFinite(v);
}

/**
 * Builds the document. base is the document the form was opened with: fields the
 * form doesn't show (labels, allowFullOutage) must survive an edit.
 */
export function toDocument(f: ExperimentForm, plugin: Plugin | undefined, base?: ExperimentDocument): ExperimentDocument {
  const kind = plugin?.info.targetKind ?? base?.spec.target.kind ?? '';
  const selector = Object.fromEntries(f.labels.filter((l) => l.key.trim()).map((l) => [l.key.trim(), l.value.trim()]));
  const params = Object.fromEntries(Object.entries(f.params).filter(([, v]) => v !== null && v !== undefined && v !== ''));
  const doc: ExperimentDocument = {
    apiVersion: 'chaos/v1',
    kind: 'Experiment',
    metadata: { ...base?.metadata, name: f.name.trim(), team: f.team.trim() },
    spec: {
      ...base?.spec,
      environment: f.environment,
      target: {
        kind,
        ...(kind === 'kubernetes' && { namespace: f.namespace.trim() }),
        ...(kind !== 'toxiproxy' && { selector }),
      },
      fault: { type: f.fault, params },
      duration: f.duration.trim(),
      steadyState: f.checks.map((c): Check => ({
        name: c.name.trim(),
        query: c.query.trim(),
        ...limits(c),
        ...(c.for.trim() && { for: c.for.trim() }),
      })),
      recovery: { within: f.within.trim() },
      observation: { interval: f.interval.trim(), maxGaps: f.maxGaps ?? 0 },
    },
  };
  delete doc.spec.blastRadius;
  if (plugin?.info.usesBlastRadius) {
    doc.spec.blastRadius = {
      ...base?.spec.blastRadius,
      mode: f.blast.mode,
      value: f.blast.value ?? 0,
      minHealthyRemaining: f.blast.minHealthyRemaining ?? 0,
    };
  }
  delete doc.spec.load;
  const t = f.traffic;
  if (f.search) {
    // Nothing is broken, and the length follows from the steps.
    delete doc.spec.fault;
    delete doc.spec.blastRadius;
    delete doc.spec.duration;
    doc.spec.target = { kind: '' };
    doc.spec.load = {
      type: 'k6',
      params: {
        target: f.steps.target,
        pattern: 'steps',
        rate: f.steps.rate ?? 0,
        step: f.steps.step ?? 0,
        peak: f.steps.peak ?? 0,
        stepFor: f.steps.stepFor.trim(),
        ...(f.steps.goal && { goal: f.steps.goal }),
      },
    };
  } else if (t.target) {
    doc.spec.load = {
      type: 'k6',
      params: {
        target: t.target,
        pattern: t.pattern,
        rate: t.rate ?? 0,
        ...(t.pattern !== 'steady' && { peak: t.peak ?? 0 }),
        ...(t.pattern === 'spike' && { peakFor: t.peakFor.trim() }),
      },
    };
  }
  delete doc.spec.abortWhen;
  if (f.stops.length) {
    doc.spec.abortWhen = f.stops.map((r): AbortRule => ({
      ref: f.checks.find((c) => c.uid === r.check)?.name.trim() ?? r.missing ?? '',
      ...limits(r),
      for: r.for.trim(),
    }));
  }
  return doc;
}

/**
 * Whether two documents mean the same. The server sorts parameters and labels and
 * writes 60s as 1m0s, so their texts can differ.
 */
export function sameDocument(a: ExperimentDocument | undefined, b: ExperimentDocument | undefined): boolean {
  const plain = (v: unknown, key = ''): unknown => {
    if (Array.isArray(v)) return v.map((x) => plain(x));
    if (typeof v === 'object' && v !== null) {
      return Object.entries(v)
        .map(([k, x]) => [k, plain(x, k)] as const)
        .filter(([k, x]) => x !== undefined && !(k === 'for' && x === 0)) // no "for" means 0s
        .sort(([x], [y]) => (x < y ? -1 : 1));
    }
    return ['duration', 'for', 'within', 'interval', 'peakFor', 'stepFor'].includes(key) && typeof v === 'string' ? (seconds(v) ?? v) : v;
  };
  return JSON.stringify(plain(a)) === JSON.stringify(plain(b));
}

/** The usual mistakes, in the words of the form. The server checks everything again. */
export function mistakes(f: ExperimentForm, plugin: Plugin | undefined, g: Limits | undefined, allowed?: TrafficRules): string[] {
  const out: string[] = [];
  const needs = (ok: unknown, text: string) => ok || out.push(text);
  const duration = (text: string, what: string) => needs(seconds(text) !== null, `${what}: write a time such as 30s, 2m or 1m30s.`);
  needs(f.name.trim(), 'Give the experiment a name.');
  if (!f.search) needs(plugin, 'Choose a fault.');
  if (plugin && !f.search) {
    needs(plugin.allowed, 'This fault is not allowed in this environment.');
    if (plugin.info.targetKind !== 'toxiproxy') {
      needs(
        f.labels.some((l) => l.key.trim()),
        plugin.info.targetKind === 'kubernetes'
          ? 'Say what to break: choose a service, or add at least one label.'
          : 'Say what to break: add at least one label.',
      );
    }
    const keys = f.labels.map((l) => l.key.trim()).filter(Boolean);
    needs(plugin.info.targetKind === 'toxiproxy' || new Set(keys).size === keys.length, 'Say what to break: a label is there twice.');
    if (plugin.info.targetKind === 'docker' && f.labels.some((l) => l.key.trim() && !l.value.trim())) {
      out.push('Say what to break: a label has no value.');
    }
    if (plugin.info.targetKind === 'kubernetes') {
      needs(f.namespace.trim(), 'Say which namespace to use.');
    }
  }
  if (!f.search) duration(f.duration, 'How long');
  const longest = seconds(g?.maxDuration);
  if (!f.search && longest !== null && (seconds(f.duration) ?? 0) > longest) {
    out.push(`How long: at most ${shortDuration(g?.maxDuration)}.`);
  }
  const t = f.traffic;
  const target = f.search ? f.steps.target : t.target;
  if (f.search && !target) out.push('Choose where to send the requests.');
  if (target) {
    const number = (n: number | null, what: string) => {
      needs(Number.isInteger(n) && n! > 0, `${what}: write a whole number of requests per second.`);
      if (allowed && (n ?? 0) > allowed.limit) {
        out.push(
          allowed.limit
            ? `${what}: at most ${allowed.limit} requests per second here. An admin can change that.`
            : 'Extra traffic is switched off here. An admin can change that.',
        );
      }
    };
    needs(allowed?.targets.includes(target), `Extra traffic to ${target} is not allowed in this environment.`);
    if (f.search) {
      stepMistakes(f, longest, g, number, out);
    } else {
      number(t.rate, 'Extra traffic');
    }
    if (!f.search && t.pattern !== 'steady') {
      number(t.peak, 'Highest traffic');
      needs((t.peak ?? 0) > (t.rate ?? 0), 'Highest traffic: it must be more than the normal rate.');
    }
    if (!f.search && t.pattern === 'spike') {
      duration(t.peakFor, 'Length of the rush');
      const [rush, fault] = [seconds(t.peakFor), seconds(f.duration)];
      if (rush !== null && fault !== null && rush > (fault * 2) / 3) {
        out.push('Length of the rush: at most two thirds of the time the fault is active.');
      }
    }
  }
  duration(f.within, 'Time to recover');
  duration(f.interval, 'Measure every');
  needs(f.checks.length, 'Add at least one health check: without one the result means nothing.');
  const names = new Set<string>();
  f.checks.forEach((c, i) => {
    const what = c.name.trim() || `Health check ${i + 1}`;
    needs(c.name.trim(), `${what}: give it a name.`);
    if (names.has(c.name.trim())) {
      out.push(`${what}: two checks have this name.`);
    }
    names.add(c.name.trim());
    needs(c.query.trim(), `${what}: write its query.`);
    needs(isNumber(c.min) || isNumber(c.max), `${what}: set at least one limit.`);
    if (c.for.trim()) {
      duration(c.for, what);
    }
  });
  f.stops.forEach((r, i) => {
    const what = `Early stop ${i + 1}`;
    needs(
      f.checks.some((c) => c.uid === r.check),
      `${what}: choose a health check.`,
    );
    needs(isNumber(r.min) || isNumber(r.max), `${what}: set at least one limit.`);
    duration(r.for, what);
  });
  return out;
}

/** The first part of a step doesn't count: the ready-made checks look back this far. */
export const settleSeconds = 30;

function stepMistakes(
  f: ExperimentForm,
  longest: number | null,
  g: Limits | undefined,
  number: (n: number | null, what: string) => void,
  out: string[],
): void {
  const s = f.steps;
  number(s.rate, 'First step');
  number(s.step, 'Added each time');
  number(s.peak, 'Last step');
  const rates = stepRates(s);
  if (s.rate && s.step && s.peak && !rates.length) {
    out.push(
      s.peak <= s.rate
        ? 'Last step: it must be more than the first step.'
        : `Last step: ${s.peak} can't be reached from ${s.rate} in steps of ${s.step}.`,
    );
  }
  if (rates.length > 20) out.push(`${rates.length} steps are too many: at most 20.`);
  if (s.goal !== null && rates.length && !rates.includes(s.goal)) {
    out.push(`Must hold at least: choose one of the steps, such as ${rates[0]} or ${rates[1]}.`);
  }
  const each = seconds(s.stepFor);
  if (each === null || each < settleSeconds + 10) {
    out.push(`Each step lasts: at least ${settleSeconds + 10}s, because the first ${settleSeconds}s don't count.`);
    return;
  }
  if (longest !== null && each * rates.length > longest) {
    out.push(
      `All steps together take ${timeText(each * rates.length)}: at most ${shortDuration(g?.maxDuration)}. Use fewer or shorter steps.`,
    );
  }
  for (const c of f.checks) {
    if ((seconds(c.for) ?? 0) >= each - settleSeconds) {
      out.push(`${c.name.trim()}: "May be broken for" must be shorter than the ${each - settleSeconds}s of a step that count.`);
    }
  }
}
