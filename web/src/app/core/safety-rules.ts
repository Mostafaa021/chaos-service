import { EnvironmentRules, Hours, Limits, SafetyRules } from './model';
import { isTimeZone, seconds, shortDuration, week } from './words';

/** The safety rules of one environment, as the page edits them. Empty = as in the settings file. */
export interface RulesForm {
  longest: string;
  share: number | null;
  targets: number | null;
  faults: { name: string; on: boolean }[];
  limited: boolean;
  timezone: string;
  open: { days: Record<string, boolean>; from: string; to: string }[];
}

export function newHours(days: string[] = [], from = '08:00', to = '18:00'): RulesForm['open'][number] {
  // A time field has no 24:00. To 00:00 means the same: it closes on the next day.
  return { days: Object.fromEntries(week.map((d) => [d, days.includes(d)])), from, to: to === '24:00' ? '00:00' : to };
}

export function toForm({ file, rules }: Pick<EnvironmentRules, 'file' | 'rules'>): RulesForm {
  const hours = file.windows ? undefined : rules.windows;
  return {
    longest: shortDuration(rules.maxDuration),
    share: rules.maxBlastRadiusPercent ?? null,
    targets: rules.maxTargets ?? null,
    faults: file.allowedFaults.map((name) => ({ name, on: !rules.blockedFaults?.includes(name) })),
    limited: !!hours,
    timezone: hours?.timezone ?? Intl.DateTimeFormat().resolvedOptions().timeZone,
    open: hours?.open.map((o) => newHours(o.days, o.from, o.to)) ?? [],
  };
}

export function toRules(f: RulesForm): SafetyRules {
  const blocked = f.faults.filter((x) => !x.on).map((x) => x.name);
  const windows: Hours = {
    timezone: f.timezone.trim(),
    open: f.open.map((o) => ({ days: week.filter((d) => o.days[d]), from: o.from, to: o.to })),
  };
  return {
    ...(f.longest.trim() && { maxDuration: f.longest.trim() }),
    ...(f.share !== null && { maxBlastRadiusPercent: f.share }),
    ...(f.targets !== null && { maxTargets: f.targets }),
    ...(blocked.length && { blockedFaults: blocked }),
    ...(f.limited && { windows }),
  };
}

export function changed(f: RulesForm, stored: Pick<EnvironmentRules, 'file' | 'rules'>): boolean {
  return JSON.stringify(toRules(f)) !== JSON.stringify(toRules(toForm(stored)));
}

/** What has to be corrected before the rules can be saved. */
export function ruleMistakes(f: RulesForm, file: Limits): string[] {
  const out: string[] = [];
  if (f.longest.trim()) {
    const length = seconds(f.longest);
    if (!length) out.push('Longest run: write a time such as 30s, 2m or 1m30s, or leave it empty.');
    else if (length > (seconds(file.maxDuration) ?? 0)) out.push(`Longest run: at most ${shortDuration(file.maxDuration)}.`);
  }
  const number = (what: string, n: number | null, most: number) => {
    if (n !== null && !(Number.isInteger(n) && n >= 1 && n <= most)) {
      out.push(`${what}: write a whole number from 1 to ${most}, or leave it empty.`);
    }
  };
  number('Largest share of a service', f.share, file.maxBlastRadiusPercent);
  number('Most targets at once', f.targets, file.maxTargets);
  if (f.limited) {
    if (!isTimeZone(f.timezone.trim())) out.push('Hours: choose a time zone from the list, such as Africa/Cairo.');
    if (!f.open.length) out.push('Hours: add at least one time, or allow every hour.');
    if (f.open.some((o) => !week.some((d) => o.days[d]))) out.push('Hours: choose at least one day.');
    if (f.open.some((o) => !o.from || !o.to)) out.push('Hours: write when it opens and when it closes.');
  }
  return out;
}
