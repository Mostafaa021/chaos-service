import { TestBed } from '@angular/core/testing';
import { Observable, delay, of, throwError } from 'rxjs';
import { poll } from './poll';

describe('poll', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());
  const start = <T>(load: () => Observable<T>) => TestBed.runInInjectionContext(() => poll(load, 1000));

  it('shows answers that take longer than the interval', async () => {
    let calls = 0;
    const p = start(() => of(++calls).pipe(delay(2500)));
    await vi.advanceTimersByTimeAsync(2600);
    expect(p.data()).toBe(1);
    await vi.advanceTimersByTimeAsync(3000);
    expect(p.data()).toBe(2);
  });

  it('keeps the last answer while the server is away, and recovers', async () => {
    let calls = 0;
    const p = start(() => (++calls === 2 ? throwError(() => 'away') : of(calls)));
    await vi.advanceTimersByTimeAsync(1100);
    expect([p.data(), p.error()]).toEqual([1, 'away']);
    await vi.advanceTimersByTimeAsync(1000);
    expect([p.data(), p.error()]).toEqual([3, '']);
  });
});
