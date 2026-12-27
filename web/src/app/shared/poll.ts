import { DestroyRef, Signal, inject, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { EMPTY, Observable, Subject, catchError, exhaustMap, merge, tap, timer } from 'rxjs';
import { asProblem } from '../core/api';

export interface Polled<T> {
  readonly data: Signal<T | undefined>;
  /** Set while the last try failed; data keeps its last value. */
  readonly error: Signal<string>;
  refresh(): void;
}

/** Loads now and then every ms, for as long as the component lives. */
export function poll<T>(load: () => Observable<T>, ms: number): Polled<T> {
  const data = signal<T | undefined>(undefined);
  const error = signal('');
  const again = new Subject<void>();
  merge(timer(0, ms), again)
    .pipe(
      // Not switchMap: answers slower than ms would be cancelled for ever.
      exhaustMap(() =>
        load().pipe(
          tap((v) => {
            data.set(v);
            error.set('');
          }),
          catchError((e: unknown) => {
            error.set(asProblem(e).detail);
            return EMPTY;
          }),
        ),
      ),
      takeUntilDestroyed(inject(DestroyRef)),
    )
    .subscribe();
  return { data: data.asReadonly(), error: error.asReadonly(), refresh: () => again.next() };
}
