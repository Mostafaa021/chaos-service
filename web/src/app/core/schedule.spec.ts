import { Schedule } from './model';
import { ScheduleForm, scheduleMistakes, toForm, toInput, whenText } from './schedule';

const stored: Schedule = {
  id: 's-1',
  version: 3,
  name: 'Weekly orders',
  on: false,
  plan: { experiments: ['e1', 'e2'], days: ['mon', 'wed'], from: '10:00', to: '16:00', timezone: 'Africa/Cairo' },
  savedBy: 'emil',
  savedAt: '',
};

describe('schedules', () => {
  it('shows what was saved, and gives it back unchanged', () => {
    const { name, on, plan, version } = stored;
    expect(toInput(toForm(stored))).toEqual({ name, on, plan, version });
  });

  it('forgets the latest time when it is no surprise any more', () => {
    expect(toInput({ ...toForm(stored), surprise: false }).plan.to).toBeUndefined();
  });

  it('does not change the stored one while someone edits', () => {
    const f = toForm(stored);
    f.experiments.push('e3');
    f.days['fri'] = true;
    expect(stored.plan.experiments).toEqual(['e1', 'e2']);
    expect(stored.plan.days).toEqual(['mon', 'wed']);
  });

  it('says what is wrong', () => {
    const wrong = (change: Partial<ScheduleForm>) => scheduleMistakes({ ...toForm(stored), ...change }).join(' ');
    expect(wrong({})).toBe('');
    expect(wrong({ name: ' ' })).toBe('Give the schedule a name.');
    expect(wrong({ experiments: [] })).toBe('Choose at least one experiment.');
    expect(wrong({ days: {} })).toBe('Choose at least one day.');
    expect(wrong({ from: '' })).toBe('Write the time.');
    expect(wrong({ to: '' })).toBe('Write the time.');
    expect(wrong({ to: '10:00' })).toContain('must be after the earliest one');
    expect(wrong({ to: '09:00', surprise: false })).toBe('');
    expect(wrong({ timezone: 'Cairo' })).toContain('Choose a time zone from the list');
  });

  it('says when it starts', () => {
    const plan = stored.plan;
    expect(whenText(plan)).toBe('Mon, Wed at a random moment between 10:00 and 16:00 (Africa/Cairo)');
    expect(whenText({ ...plan, to: undefined })).toBe('Mon, Wed at 10:00 (Africa/Cairo)');
    expect(whenText({ ...plan, to: undefined, days: ['wed', 'mon', 'tue'] })).toBe('Mon to Wed at 10:00 (Africa/Cairo)');
    expect(whenText({ ...plan, to: undefined, days: ['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat'] })).toBe(
      'Every day at 10:00 (Africa/Cairo)',
    );
  });
});
