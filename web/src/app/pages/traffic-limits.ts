import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { Api, asProblem } from '../core/api';
import { TrafficRules } from '../core/model';

interface Row extends TrafficRules {
  environment: string;
  wanted: number | null;
}

/** How much extra traffic testers may ask for, per environment. */
@Component({
  selector: 'app-traffic-limits',
  imports: [DatePipe, FormsModule, MatButtonModule],
  template: `
    <div class="page">
      <h1>Traffic limits</h1>
      @if (message(); as m) {
        <p class="note" [class.bad]="m.bad" [class.ok]="!m.bad" [attr.role]="m.bad ? 'alert' : 'status'">{{ m.text }}</p>
      }
      <section class="card">
        <p class="muted">
          The most requests per second that one experiment may send. A new limit counts for every run that has not started yet. 0 switches
          extra traffic off.
        </p>
        @if (rows(); as list) {
          @if (list.length) {
            <table class="stack">
              <thead>
                <tr>
                  <th scope="col">Environment</th>
                  <th scope="col">Limit (requests per second)</th>
                  <th scope="col">Hard limit</th>
                  <th scope="col">Last change</th>
                </tr>
              </thead>
              <tbody>
                @for (r of list; track r.environment) {
                  <tr>
                    <td data-label="Environment">{{ r.environment }}</td>
                    <td data-label="Limit">
                      <form class="row" (ngSubmit)="save(r)">
                        <input
                          type="number"
                          min="0"
                          [max]="r.hardLimit"
                          name="limit"
                          [(ngModel)]="r.wanted"
                          [attr.aria-label]="'Limit of ' + r.environment"
                        />
                        <button
                          mat-stroked-button
                          type="submit"
                          [disabled]="busy() || r.wanted === null || r.wanted === r.limit"
                          [attr.aria-label]="'Save the limit of ' + r.environment"
                        >
                          Save
                        </button>
                      </form>
                    </td>
                    <td data-label="Hard limit">{{ r.hardLimit }}</td>
                    <td data-label="Last change">
                      {{
                        r.version ? r.updatedBy + ', ' + (r.updatedAt | date: 'd MMM y, HH:mm') + ', was ' + r.previous : 'Never changed'
                      }}
                    </td>
                  </tr>
                }
              </tbody>
            </table>
            <p class="muted small">
              The hard limit is in the settings file of the server and the agent. Real servers: raise the limit in steps, and only with the
              agreement of whoever runs them.
            </p>
          } @else {
            <p class="empty">No environment allows extra traffic. That is switched on in the settings file.</p>
          }
        } @else if (!message()) {
          <p class="muted" role="status">Loading…</p>
        }
      </section>
    </div>
  `,
  styles:
    'p { margin: 0 0 .75rem; } p.note { margin: 0; } input { font: inherit; padding: .4rem; width: 7rem; } p.small { margin: 1rem 0 0; }',
})
export class TrafficLimits {
  private readonly api = inject(Api);
  protected readonly rows = signal<Row[] | null>(null);
  protected readonly busy = signal(false);
  protected readonly message = signal<{ text: string; bad: boolean } | null>(null);

  constructor() {
    this.load();
  }

  /** Reads the limits again; numbers typed for the other environments stay. */
  private load(saved = ''): void {
    this.api.environments().subscribe({
      next: ({ environments }) => {
        const before = this.rows() ?? [];
        this.rows.set(
          environments.flatMap((e) => {
            if (!e.traffic) return [];
            const old = before.find((r) => r.environment === e.name && r.environment !== saved);
            const typed = old && old.wanted !== old.limit;
            return [{ ...e.traffic, environment: e.name, wanted: typed ? old.wanted : e.traffic.limit }];
          }),
        );
      },
      error: (e) => this.message.set({ text: asProblem(e).detail, bad: true }),
    });
  }

  protected save(r: Row): void {
    if (this.busy() || r.wanted === null || r.wanted === r.limit) return;
    const limit = r.wanted;
    this.busy.set(true);
    this.message.set(null);
    this.api.setTrafficLimit(r.environment, limit, r.version).subscribe({
      next: () => {
        this.busy.set(false);
        this.message.set({
          text: limit
            ? `${r.environment}: at most ${limit} requests per second from now on.`
            : `${r.environment}: no extra traffic from now on.`,
          bad: false,
        });
        this.load(r.environment);
      },
      error: (e) => {
        this.busy.set(false);
        const p = asProblem(e);
        const conflict = p.code === 'CONFLICT';
        this.message.set({
          text: conflict
            ? `Someone else changed the limit of ${r.environment} meanwhile. Look at the new one before you change it.`
            : p.detail,
          bad: true,
        });
        if (conflict) this.load(r.environment);
      },
    });
  }
}
