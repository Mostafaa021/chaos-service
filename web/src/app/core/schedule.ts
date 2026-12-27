import { Plan, Schedule, ScheduleInput } from './model';
import { daysText, isTimeZone, week } from './words';

/** One schedule, as the page edits it. */
export interface ScheduleForm {
  /** '' = a new one. */
  id: string;
  version: number;
  name: string;
  on: boolean;
  experiments: string[];
  days: Record<string, boolean>;
  from: string;
  /** Somewhere between from and to, instead of exactly at from. */
  surprise: boolean;
  to: string;
  timezone: string;
}

export function toForm(s?: Schedule): ScheduleForm {
  return {
    id: s?.id ?? '',
    version: s?.version ?? 0,
    name: s?.name ?? '',
    on: s?.on ?? true,
    experiments: [...(s?.plan.experiments ?? [])],
    days: Object.fromEntries(week.map((d) => [d, s?.plan.days.includes(d) ?? false])),
    from: s?.plan.from ?? '10:00',
    surprise: !!s?.plan.to,
    to: s?.plan.to ?? '',
    timezone: s?.plan.timezone ?? Intl.DateTimeFormat().resolvedOptions().timeZone,
  };
}

export function toInput(f: ScheduleForm): ScheduleInput {
  const plan: Plan = {
    experiments: f.experiments,
    days: week.filter((d) => f.days[d]),
    from: f.from,
    ...(f.surprise && { to: f.to }),
    timezone: f.timezone.trim(),
  };
  return { name: f.name.trim(), on: f.on, plan, version: f.version };
}

/** What has to be corrected before it can be saved. */
export function scheduleMistakes(f: ScheduleForm): string[] {
  const out: string[] = [];
  if (!f.name.trim()) out.push('Give the schedule a name.');
  if (!f.experiments.length) out.push('Choose at least one experiment.');
  if (!week.some((d) => f.days[d])) out.push('Choose at least one day.');
  if (!f.from || (f.surprise && !f.to)) out.push('Write the time.');
  else if (f.surprise && f.to <= f.from) out.push('The latest time must be after the earliest one, on the same day.');
  if (!isTimeZone(f.timezone.trim())) out.push('Choose a time zone from the list, such as Africa/Cairo.');
  return out;
}

/** "Mon, Wed at 10:00 (Africa/Cairo)" */
export function whenText(p: Plan): string {
  const at = p.to ? `at a random moment between ${p.from} and ${p.to}` : `at ${p.from}`;
  return `${p.days.length === 7 ? 'Every day' : daysText(week.filter((d) => p.days.includes(d)))} ${at} (${p.timezone})`;
}
