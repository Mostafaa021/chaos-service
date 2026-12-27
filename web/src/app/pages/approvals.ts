import { DatePipe } from '@angular/common';
import { Component, inject } from '@angular/core';
import { RouterLink } from '@angular/router';
import { Api } from '../core/api';
import { faultName } from '../core/words';
import { ApprovalBox } from '../shared/approval';
import { poll } from '../shared/poll';

/** Runs that wait for the team that owns the service. */
@Component({
  selector: 'app-approvals',
  imports: [ApprovalBox, DatePipe, RouterLink],
  template: `
    <div class="page">
      <h1>Approvals</h1>
      <p class="muted">
        A run on a service of another team waits here until that team approves it. Without an answer it is cancelled after a day.
      </p>
      @if (runs.error(); as e) {
        <p class="note bad" role="alert">{{ e }}</p>
      }
      @if (runs.data(); as list) {
        @for (r of list; track r.runId) {
          <section class="card">
            <h2>
              <a [routerLink]="['/runs', r.runId]">{{ r.name }}</a>
            </h2>
            <p>{{ fault(r.fault) }} in {{ r.environment }}, started by {{ r.requestedBy }}, {{ r.createdAt | date: 'd MMM, HH:mm' }}</p>
            <app-approval [run]="r" (answered)="runs.refresh()" />
          </section>
        } @empty {
          <p class="empty">No run waits for an approval.</p>
        }
      } @else if (!runs.error()) {
        <p class="muted" role="status">Loading…</p>
      }
    </div>
  `,
  styles: 'p { margin: 0 0 .75rem; } p.muted { margin: 0; }',
})
export class Approvals {
  private readonly api = inject(Api);
  protected readonly fault = faultName;
  protected readonly runs = poll(() => this.api.runs({ state: 'approval' }), 5000);
}
