import { formatDate } from '@angular/common';
import { Environment, ExperimentDocument, Hours, Param, Run, Step, Traffic } from './model';

/** ok, bad, warn, busy or quiet: decides the colour. The text always says it too. */
export type Tone = 'ok' | 'bad' | 'warn' | 'busy' | 'quiet';

export interface StatusWords {
  text: string;
  tone: Tone;
  meaning: string;
}

const statuses: Record<string, StatusWords> = {
  WaitingApproval: { text: 'Waiting for approval', tone: 'warn', meaning: 'It starts when every team that was asked has approved it.' },
  Pending: { text: 'Waiting', tone: 'quiet', meaning: 'It starts when the runs before it are done.' },
  PreCheck: { text: 'Checking', tone: 'busy', meaning: 'Making sure the system is healthy before anything is broken.' },
  Injecting: { text: 'Starting the fault', tone: 'busy', meaning: 'The fault is being applied.' },
  Observing: { text: 'Fault active', tone: 'busy', meaning: 'The fault is active and the health checks are being watched.' },
  Aborting: { text: 'Stopping', tone: 'warn', meaning: 'The run is being stopped.' },
  RollingBack: { text: 'Undoing the fault', tone: 'busy', meaning: 'The fault is being removed.' },
  Verifying: { text: 'Checking recovery', tone: 'busy', meaning: 'The fault is gone; waiting until the system is healthy again.' },
  RecoveryPending: { text: 'Agent lost', tone: 'warn', meaning: 'The agent stopped answering. Another one will undo the fault.' },
  Recovering: { text: 'Undoing the fault', tone: 'warn', meaning: 'Another agent took over and is undoing the fault.' },
  Passed: { text: 'Passed', tone: 'ok', meaning: 'The system coped with the fault and recovered.' },
  Failed: { text: 'Failed', tone: 'bad', meaning: 'The system did not cope: a health check left its limits or did not recover.' },
  Inconclusive: { text: 'No verdict', tone: 'warn', meaning: 'The run ended early, so it says nothing about the system.' },
  Skipped: { text: 'Skipped', tone: 'quiet', meaning: 'Nothing was broken: it was not safe, or the system was unhealthy already.' },
  Rejected: { text: 'Refused', tone: 'warn', meaning: 'The safety rules do not allow this run. Nothing was broken.' },
  Cancelled: { text: 'Cancelled', tone: 'quiet', meaning: 'It was cancelled before it started.' },
  Error: { text: 'Error', tone: 'bad', meaning: 'The run could not be carried out.' },
  NeedsManualIntervention: { text: 'Needs attention', tone: 'bad', meaning: 'The fault may still be active: it could not be undone.' },
  DryRun: { text: 'Dry run done', tone: 'ok', meaning: 'Nothing was broken.' },
};

/** The same states in a search for the traffic limit, where nothing is broken on purpose. */
const searching: Record<string, StatusWords> = {
  PreCheck: { text: 'Checking', tone: 'busy', meaning: 'Making sure the system is healthy before any traffic is sent.' },
  Observing: { text: 'Raising the traffic', tone: 'busy', meaning: 'The extra traffic grows step by step until a health check breaks.' },
  Verifying: {
    text: 'Checking recovery',
    tone: 'busy',
    meaning: 'The extra traffic has stopped; waiting until the system is healthy again.',
  },
  RecoveryPending: {
    text: 'Agent lost',
    tone: 'warn',
    meaning: 'The agent stopped answering, and its traffic stopped with it. Another one will close the run.',
  },
  Recovering: { text: 'Closing the run', tone: 'warn', meaning: 'Another agent took over and is closing the run.' },
  Measured: { text: 'Measured', tone: 'ok', meaning: 'The search has an answer. No goal was set, so there is nothing to pass or fail.' },
  Passed: { text: 'Passed', tone: 'ok', meaning: 'It held at least the traffic you asked for.' },
  Failed: { text: 'Failed', tone: 'bad', meaning: 'It gave way before the goal, or did not recover afterwards.' },
  Inconclusive: { text: 'No verdict', tone: 'warn', meaning: 'The search ended without a sure answer.' },
  Skipped: { text: 'Skipped', tone: 'quiet', meaning: 'No traffic was sent: the system was unhealthy already.' },
  Rejected: { text: 'Refused', tone: 'warn', meaning: 'The safety rules do not allow this run. No traffic was sent.' },
  DryRun: { text: 'Dry run done', tone: 'ok', meaning: 'No traffic was sent.' },
};

export function statusOf(run: Pick<Run, 'state' | 'status' | 'abortRequested'> & { fault?: string }): StatusWords {
  // While another agent recovers a run, status still holds what the lost agent wrote last.
  const key = run.state === 'Recovering' || run.state === 'RecoveryPending' ? run.state : run.status;
  const words = (run.fault === '' ? searching[key] : undefined) ?? statuses[key] ?? { text: key, tone: 'quiet', meaning: '' };
  if (run.abortRequested && run.state === 'Running' && !['RollingBack', 'Verifying'].includes(run.status)) {
    return statuses['Aborting'];
  }
  return words;
}

/** How a run can end, for a list to choose from. */
export const results = [
  'Passed',
  'Failed',
  'Measured',
  'Inconclusive',
  'Skipped',
  'Rejected',
  'Cancelled',
  'Error',
  'NeedsManualIntervention',
].map((status) => ({ status, text: (statuses[status] ?? searching[status]).text }));

/** What the audit log records. A test in internal/wiring finds an action that is missing here. */
export const actions: Record<string, string> = {
  'run.start': 'Started an experiment',
  'run.abort': 'Aborted a run',
  'run.approve': 'Approved a run',
  'run.decline': 'Declined a run',
  'run.retry-rollback': 'Tried a rollback again',
  'killswitch.on': 'Stopped everything',
  'killswitch.off': 'Allowed runs again',
  'experiment.create': 'Created an experiment',
  'experiment.edit': 'Changed an experiment',
  'experiment.archive': 'Archived or restored an experiment',
  'schedule.create': 'Planned an experiment',
  'schedule.edit': 'Changed a schedule',
  'schedule.delete': 'Deleted a schedule',
  'schedule.skip': 'Did not start a planned run',
  'runs.prune': 'Removed old runs',
  'traffic.limit': 'Changed a traffic limit',
  'rules.change': 'Changed the safety rules',
  'service.owner': 'Changed the owner of a service',
  'team.create': 'Added a team',
  'team.delete': 'Deleted a team',
  'team.member': 'Changed the team of a user',
  'user.create': 'Added a user',
  'user.change': 'Changed a user',
  'user.token': 'Gave a pipeline a new token',
  login: 'Signed in',
};

/** "emil", or "emil, by the schedule Weekly orders" */
export function startedBy(r: Pick<Run, 'requestedBy' | 'schedule'>): string {
  return r.schedule ? `${r.requestedBy}, by the schedule ${r.schedule}` : r.requestedBy;
}

export function actionName(action: string): string {
  return actions[action] ?? action;
}

/** '' stands for the administrators: they are asked when nobody knows whose service it is. */
export function teamName(team: string): string {
  return team ? `team ${team}` : 'the administrators';
}

export function teamNames(teams: string[]): string {
  return teams.map(teamName).join(' and ');
}

const faults: Record<string, string> = {
  'toxiproxy.latency': 'Slow connection',
  'toxiproxy.timeout': 'No answer',
  'toxiproxy.reset-peer': 'Cut connections',
  'toxiproxy.bandwidth': 'Narrow line',
  'toxiproxy.slicer': 'Answers in small pieces',
  'docker.container-stop': 'Stop a container',
  'kubernetes.pod-kill': 'Kill a pod',
  'chaosmesh.network-loss': 'Lose packets',
  'chaosmesh.network-delay': 'Slow network',
  'chaosmesh.network-partition': 'Cut off from a service',
  'chaosmesh.dns-error': 'Name lookup fails',
  'chaosmesh.cpu-stress': 'Busy CPU',
  'chaosmesh.memory-stress': 'Full memory',
};

export function faultName(type: string): string {
  return type === '' ? 'None: traffic limit' : (faults[type] ?? type);
}

const stepResults: Record<Step['result'], string> = {
  running: 'running now',
  held: 'held',
  broke: 'broke',
  unmeasured: 'not fully measured',
  tooLittle: 'k6 could not send enough',
  unfinished: 'not finished',
};

export function stepResult(s: Step): string {
  return stepResults[s.result] + (s.why ? `: ${s.why}` : '');
}

/** "50 requests per second to gateway, growing to 100" */
export function trafficText(t: Traffic): string {
  if (t.pattern === 'steps') {
    return `${t.rate} to ${t.peak} requests per second to ${t.target}, ${t.step} more every ${shortDuration(t.stepFor)}`;
  }
  const normal = `${t.rate} request${t.rate === 1 ? '' : 's'} per second to ${t.target}`;
  if (t.pattern === 'ramp') return `${normal}, growing to ${t.peak} during the fault`;
  if (t.pattern === 'spike') return `${normal}, with ${t.peak} for ${shortDuration(t.peakFor)} during the fault`;
  return normal;
}

export const week = ['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat'];
export const zones = ['UTC', ...Intl.supportedValuesOf('timeZone').filter((z) => z !== 'UTC')];

export function isTimeZone(name: string): boolean {
  try {
    return !!name && !!new Intl.DateTimeFormat('en', { timeZone: name });
  } catch {
    return false;
  }
}

export function dayName(d: string): string {
  return d.charAt(0).toUpperCase() + d.slice(1);
}

/** ["sun", "mon", "tue"] → "Sun to Tue" */
export function daysText(days: string[]): string {
  const names = days.map(dayName);
  const inRow = days.every((d, i) => i === 0 || d === week[(week.indexOf(days[i - 1]) + 1) % 7]);
  return days.length > 2 && inRow ? `${names[0]} to ${names.at(-1)}` : names.join(', ');
}

/** "Sun to Thu, 08:00 to 18:00 (Africa/Cairo)" */
export function hoursText(w: Hours): string {
  const to = (t: string) => (t === '00:00' ? '24:00' : t); // the same moment, easier to read
  return `${w.open.map((o) => `${daysText(o.days)}, ${o.from} to ${to(o.to)}`).join('; ')} (${w.timezone})`;
}

/** When experiments may run in an environment, or '' for at any hour. */
export function windowsText({ name, windows: w }: Pick<Environment, 'name' | 'windows'>): string {
  if (!w) return '';
  const text = `Experiments in ${name} must start and end within these hours: ${hoursText(w)}.`;
  if (w.openNow) return text;
  // The server sends the clock of the environment: a browser may not know its time zone.
  const opens = formatDate(w.opensAt.slice(0, 19) + 'Z', 'EEE d MMM, HH:mm', 'en-US', 'UTC');
  return `${text} It is closed now, and opens ${opens}.`;
}

/** What a run will do, for whoever has to approve it: where, with which values, and for how long. */
export function planText(d: ExperimentDocument): string {
  const { target, fault, duration, load } = d.spec;
  const parts: string[] = [];
  if (fault) {
    const where = [target.namespace, ...Object.entries(target.selector ?? {}).map(([k, v]) => `${k}=${v}`)].filter(Boolean).join(', ');
    if (where) parts.push(where);
    for (const [name, value] of Object.entries(fault.params ?? {})) parts.push(`${paramLabel({ name })}: ${value}`);
    parts.push(`for ${shortDuration(duration)}`);
  }
  if (load) parts.push(trafficText(load.params));
  return parts.join(' · ');
}

const units: Record<string, string> = {
  Ms: 'milliseconds',
  Sec: 'seconds',
  Seconds: 'seconds',
  Percent: 'percent',
  MB: 'megabytes',
  KBps: 'kilobytes per second',
  Bytes: 'bytes',
};

/** latencyMs → "Latency (milliseconds)" */
export function paramLabel(p: Pick<Param, 'name'>): string {
  const m = /^(.*?)(Ms|Sec|Seconds|Percent|MB|KBps|Bytes)$/.exec(p.name);
  const words = (m ? m[1] : p.name).replace(/([A-Z])/g, ' $1').toLowerCase();
  const label = words.charAt(0).toUpperCase() + words.slice(1);
  return m ? `${label} (${units[m[2]]})` : label;
}

export function formatValue(v: number | null | undefined, unit = ''): string {
  if (v === null || v === undefined || !Number.isFinite(v)) {
    return '–';
  }
  const n = (x: number) => String(Number(x.toPrecision(3)));
  switch (unit) {
    case 'ratio':
      return `${n(v * 100)} %`;
    case 'seconds':
      return Math.abs(v) < 1 ? `${n(v * 1000)} ms` : `${n(v)} s`;
    case 'perSecond':
      return `${n(v)} per second`;
    default:
      return n(v);
  }
}

export function limitText(c: { min?: number | null; max?: number | null }, unit = ''): string {
  const parts = [];
  if (typeof c.min === 'number') parts.push(`at least ${formatValue(c.min, unit)}`);
  if (typeof c.max === 'number') parts.push(`at most ${formatValue(c.max, unit)}`);
  return parts.join(' and ') || 'no limit';
}

const step: Record<string, number> = { ms: 0.001, s: 1, m: 60, h: 3600 };

/** Seconds of a duration such as "1m30s", or null if it is not one. */
export function seconds(d: string | undefined): number | null {
  const text = (d ?? '').trim();
  if (!/^(\d+(\.\d+)?(ms|s|m|h))+$/.test(text)) {
    return null;
  }
  let sum = 0;
  for (const [, n, , unit] of text.matchAll(/(\d+(\.\d+)?)(ms|s|m|h)/g)) {
    sum += Number(n) * step[unit];
  }
  return sum;
}

/** The server writes "2m0s" and "1h0m0s"; people write "2m" and "1h". */
export function shortDuration(d: string | undefined): string {
  return (d ?? '').replace(/([mh])0s$/, '$1').replace(/h0m$/, 'h');
}

/** 90 → "1m30s" */
export function timeText(s: number): string {
  const [m, rest] = [Math.floor(s / 60), Math.round(s % 60)];
  return (m ? `${m}m` : '') + (rest || !m ? `${rest}s` : '');
}
