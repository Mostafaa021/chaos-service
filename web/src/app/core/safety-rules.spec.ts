import { EnvironmentRules } from './model';
import { changed, newHours, ruleMistakes, toForm, toRules } from './safety-rules';

const file = { maxDuration: '10m0s', maxBlastRadiusPercent: 50, maxTargets: 3, allowedFaults: ['a.slow', 'b.stop'] };
const stored = (rules: EnvironmentRules['rules']) => ({ file, rules });

describe('safety rules', () => {
  it('leaves out what is as in the settings file', () => {
    const f = toForm(stored({}));
    expect(toRules(f)).toEqual({});
    expect(changed(f, stored({}))).toBe(false);
    expect(ruleMistakes(f, file)).toEqual([]);
  });

  it('shows what was set, and gives it back unchanged', () => {
    const rules = {
      maxDuration: '1m30s',
      maxBlastRadiusPercent: 20,
      maxTargets: 1,
      blockedFaults: ['b.stop'],
      windows: { timezone: 'Africa/Cairo', open: [{ days: ['sun', 'mon'], from: '08:00', to: '18:00' }] },
    };
    const f = toForm(stored(rules));
    expect(f.faults).toEqual([
      { name: 'a.slow', on: true },
      { name: 'b.stop', on: false },
    ]);
    expect(toRules(f)).toEqual(rules);
    f.limited = false;
    expect(toRules(f).windows).toBeUndefined();
    expect(changed(f, stored(rules))).toBe(true);
  });

  it('forgets what the settings file does not allow or fixes by now', () => {
    const windows = { timezone: 'UTC', open: [{ days: ['mon'], from: '08:00', to: '18:00' }] };
    const f = toForm({ file: { ...file, windows }, rules: { blockedFaults: ['gone.fault'], windows } });
    expect(toRules(f)).toEqual({});
  });

  it('writes midnight as a time field can', () => {
    const windows = { timezone: 'UTC', open: [{ days: ['mon'], from: '00:00', to: '24:00' }] };
    const f = toForm(stored({ windows }));
    expect(toRules(f).windows!.open[0].to).toBe('00:00'); // closes on the next day at 00:00
    expect(changed(f, stored({ windows }))).toBe(false);
  });

  it('says what is wrong', () => {
    const f = toForm(stored({}));
    const wrong = (change: Partial<typeof f>) => ruleMistakes({ ...f, ...change }, file).join(' ');
    expect(wrong({ longest: 'ten minutes' })).toContain('Longest run: write a time');
    expect(wrong({ longest: '0s' })).toContain('Longest run: write a time');
    expect(wrong({ longest: '11m' })).toBe('Longest run: at most 10m.');
    expect(wrong({ longest: '10m' })).toBe('');
    expect(wrong({ share: 51 })).toContain('from 1 to 50');
    expect(wrong({ share: 0 })).toContain('from 1 to 50');
    expect(wrong({ targets: 1.5 })).toContain('from 1 to 3');
    expect(wrong({ limited: true })).toBe('Hours: add at least one time, or allow every hour.');
    for (const timezone of ['', 'Cairo']) {
      expect(wrong({ limited: true, timezone, open: [newHours(['mon'])] })).toContain('choose a time zone from the list');
    }
    expect(wrong({ limited: true, open: [newHours()] })).toBe('Hours: choose at least one day.');
    expect(wrong({ limited: true, open: [newHours(['mon'], '')] })).toContain('when it opens');
    expect(wrong({ limited: true, open: [newHours(['mon'])] })).toBe('');
  });
});
