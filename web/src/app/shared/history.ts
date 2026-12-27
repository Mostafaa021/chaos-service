import { formatDate } from '@angular/common';
import { DestroyRef, inject, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { ActivatedRoute, Router } from '@angular/router';
import { EMPTY, Observable, Subject, catchError, expand, finalize, map, reduce, switchMap } from 'rxjs';
import { asProblem } from '../core/api';
import { csv, save } from './csv';

const page = 50;
const big = 500; // the most the server gives at once
const pages = 20;

type Filter = Record<string, string>;

/** Midnight at the beginning of a day; null for no date, or a year that is still being typed (0002, 0020, …). */
function midnight(value: string): Date | null {
  const day = new Date(value + 'T00:00');
  return day.getFullYear() >= 2000 ? day : null;
}

const isDay = (name: string) => name === 'from' || name === 'to';

/** The days of the filter are those of the person's clock; "to" is still part of the period. */
function query(filter: Filter): Filter {
  const out: Filter = {};
  for (const [name, value] of Object.entries(filter)) {
    if (!value) continue;
    if (!isDay(name)) {
      out[name] = value;
      continue;
    }
    const day = midnight(value);
    if (!day) continue;
    if (name === 'to') day.setDate(day.getDate() + 1);
    out[name] = day.toISOString();
  }
  return out;
}

/**
 * A list that can be long: newest first, a page at a time. The filter is part of
 * the address, so "Back" and a link that somebody sends show the same list.
 */
export class History<T> {
  readonly rows = signal<T[] | null>(null);
  readonly more = signal(false);
  readonly busy = signal(false);
  readonly message = signal('');
  readonly filter = signal<Filter>({});
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);
  private readonly destroyed = inject(DestroyRef);
  private readonly ask = new Subject<string | undefined>();

  constructor(
    names: string[],
    private readonly load: (query: Filter & { limit: number }) => Observable<T[]>,
    /** What "older than this one" is called on the server. */
    private readonly key: (row: T) => string,
  ) {
    this.ask
      .pipe(
        // A new filter makes the answer to the old one worthless.
        switchMap((before) => {
          this.busy.set(true);
          return this.get(this.filter(), page, before).pipe(
            map((rows) => ({ rows, before })),
            catchError((e: unknown) => {
              this.message.set(asProblem(e).detail);
              this.busy.set(false);
              if (!before) this.rows.set(null); // what is on screen belongs to another filter
              return EMPTY;
            }),
          );
        }),
        takeUntilDestroyed(),
      )
      .subscribe(({ rows, before }) => {
        this.busy.set(false);
        this.message.set('');
        this.more.set(rows.length === page);
        this.rows.update((old) => (before ? [...(old ?? []), ...rows] : rows));
      });
    this.route.queryParamMap.pipe(takeUntilDestroyed()).subscribe((q) => {
      this.filter.set(Object.fromEntries(names.map((n) => [n, q.get(n) ?? ''])));
      this.ask.next(undefined);
    });
  }

  set(name: string, value: string): void {
    if (isDay(name) && value && !midnight(value)) return;
    void this.router.navigate([], {
      relativeTo: this.route,
      queryParams: { [name]: value.trim() || null },
      queryParamsHandling: 'merge',
      replaceUrl: true,
    });
  }

  filtered(): boolean {
    return Object.values(this.filter()).some(Boolean);
  }

  clear(): void {
    void this.router.navigate([], { relativeTo: this.route, replaceUrl: true });
  }

  older(): void {
    const last = this.rows()?.at(-1);
    if (last) this.ask.next(this.key(last));
  }

  /** Everything the filter finds, not only what is on screen. */
  download(name: string, titles: string[], cells: (row: T) => string[]): void {
    const filter = this.filter();
    this.busy.set(true);
    this.message.set('');
    this.get(filter, big)
      .pipe(
        expand((rows, i) => (rows.length < big || i === pages - 1 ? EMPTY : this.get(filter, big, this.key(rows[big - 1])))),
        reduce((all, rows) => all.concat(rows), [] as T[]),
        takeUntilDestroyed(this.destroyed),
        finalize(() => this.busy.set(false)),
      )
      .subscribe({
        next: (all) => {
          save(`${name}-${formatDate(new Date(), 'yyyy-MM-dd', 'en-US')}.csv`, csv([titles, ...all.map(cells)]));
          if (all.length === big * pages) {
            this.message.set(`The file holds the newest ${big * pages} rows only. Choose a shorter period to get the others.`);
          }
        },
        error: (e: unknown) => this.message.set(asProblem(e).detail),
      });
  }

  private get(filter: Filter, limit: number, before?: string): Observable<T[]> {
    return this.load({ ...query(filter), ...(before ? { before } : {}), limit } as Filter & { limit: number });
  }
}

/** For the file: a form that Excel reads as a time. */
export function fileTime(at: string | undefined): string {
  return at ? formatDate(at, 'yyyy-MM-dd HH:mm:ss', 'en-US') : '';
}
