import { Component, inject } from '@angular/core';
import { RouterLink } from '@angular/router';
import { forkJoin, of, switchMap } from 'rxjs';
import { Api } from '../core/api';
import { poll } from '../shared/poll';
import { Undo } from '../shared/undo';

@Component({
  selector: 'app-attention',
  imports: [RouterLink, Undo],
  template: `
    <div class="page">
      <h1>Needs attention</h1>
      @if (runs.error(); as e) {
        <p class="note bad" role="alert">{{ e }}</p>
      }
      @if (runs.data(); as list) {
        @for (r of list; track r.runId) {
          <section class="card">
            <h2>
              <a [routerLink]="['/runs', r.runId]">{{ r.name }}</a>
            </h2>
            <app-undo [run]="r" (retried)="runs.refresh()" />
          </section>
        } @empty {
          <p class="empty">Nothing needs attention: every fault was undone.</p>
        }
      } @else if (!runs.error()) {
        <p class="muted" role="status">Loading…</p>
      }
    </div>
  `,
})
export class Attention {
  private readonly api = inject(Api);
  // The list has no undo steps, so each run is read on its own.
  protected readonly runs = poll(
    () => this.api.runs({ state: 'attention' }).pipe(switchMap((l) => (l.length ? forkJoin(l.map((r) => this.api.run(r.runId))) : of([])))),
    5000,
  );
}
