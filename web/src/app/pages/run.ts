import { DatePipe, DecimalPipe } from '@angular/common';
import { Component, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { MatButtonModule } from '@angular/material/button';
import { RouterLink } from '@angular/router';
import { timer } from 'rxjs';
import { Api, asProblem } from '../core/api';
import { LiveRun } from '../core/live-run';
import { CheckTemplate, Report, Run } from '../core/model';
import { Session } from '../core/session';
import {
  faultName,
  formatValue,
  limitText,
  planText,
  seconds,
  shortDuration,
  statusOf,
  stepResult,
  timeText,
  trafficText,
  startedBy,
} from '../core/words';
import { ApprovalBox } from '../shared/approval';
import { Ask } from '../shared/ask';
import { Chart } from '../shared/chart';
import { Status } from '../shared/status';
import { Undo } from '../shared/undo';

/** One run, live while it goes on and as a report afterwards. */
@Component({
  selector: 'app-run',
  imports: [ApprovalBox, Chart, DatePipe, DecimalPipe, MatButtonModule, RouterLink, Status, Undo],
  template: `
    <div class="page">
      @if (run(); as r) {
        <div class="head">
          <h1>{{ r.name }}</h1>
          @if (r.experimentId) {
            <a mat-button [routerLink]="['/experiments', r.experimentId]" [queryParams]="{ version: r.experimentVersion }"
              >Open experiment</a
            >
          }
          @if (session.canRun() && r.state !== 'Done' && !recovering()) {
            <button mat-flat-button class="danger" type="button" [disabled]="r.abortRequested || busy()" (click)="abort(r)">
              {{ r.abortRequested ? 'Stopping…' : notStarted(r) ? 'Cancel run' : 'Abort' }}
            </button>
          }
        </div>
        <section class="card verdict" aria-live="polite">
          <div class="row">
            <app-status class="big" [run]="r" /> <span class="muted">{{ words().meaning }}</span>
          </div>
          @if (r.state === 'Done' && r.reason) {
            <p>{{ r.reason }}</p>
          } @else if (r.abortRequested && r.state !== 'Done') {
            <p>{{ r.abortReason }}</p>
          }
          @if (report()?.notes; as notes) {
            <p>This also changed during the run:</p>
            <ul>
              @for (n of notes; track $index) {
                <li>{{ n }}</li>
              }
            </ul>
          }
          @if (r.approvals?.length) {
            <app-approval [run]="r" (answered)="refresh(r.runId)" />
          }
          @if (r.state === 'Pending') {
            <p>
              {{
                r.queuePosition
                  ? r.queuePosition === 1
                    ? 'One run is ahead of it.'
                    : r.queuePosition + ' runs are ahead of it.'
                  : 'It is next. If it does not start, check on the dashboard that an agent is connected.'
              }}
            </p>
          }
          @if (left(); as s) {
            <p>
              {{ r.fault ? 'The fault stays active for about' : 'The search takes at most' }}
              {{ r.fault ? s + ' more second' + (s === 1 ? '' : 's') : timeText(s) + ' more' }}.
            </p>
          }
          <dl>
            <div>
              <dt>Fault</dt>
              <dd>{{ fault(r.fault) }}</dd>
            </div>
            @if (r.document && notStarted(r)) {
              <div>
                <dt>Plan</dt>
                <dd>{{ plan(r.document) }}</dd>
              </div>
            }
            <div>
              <dt>Environment</dt>
              <dd>{{ r.environment }}</dd>
            </div>
            <div>
              <dt>Started by</dt>
              <dd>{{ startedBy(r) }}</dd>
            </div>
            @if (r.buildUrl) {
              <div>
                <dt>Build</dt>
                <dd><a [href]="r.buildUrl" target="_blank" rel="noopener noreferrer">Open the build</a></dd>
              </div>
            }
            <div>
              <dt>Requested</dt>
              <dd>{{ r.createdAt | date: 'd MMM y, HH:mm:ss' }}</dd>
            </div>
            @if (r.finishedAt) {
              <div>
                <dt>Finished</dt>
                <dd>{{ r.finishedAt | date: 'd MMM y, HH:mm:ss' }}</dd>
              </div>
            }
            @if (targets(); as t) {
              <div>
                <dt>Hit</dt>
                <dd>{{ t }}</dd>
              </div>
            }
          </dl>
        </section>
        @if (r.state === 'Done' && r.exitCode === 4) {
          <section class="card">
            <h2>What to do now</h2>
            <app-undo [run]="r" (retried)="watch(r.runId)" />
          </section>
        }
        @if (error()) {
          <p class="note bad" role="alert">{{ error() }}</p>
        }
        @if (r.state !== 'Done' && live() && !live()!.connected()) {
          <p class="note warn" role="status">Connecting… The run goes on without this page.</p>
        }
        @if (checks().length) {
          <section class="card">
            <h2>Health checks</h2>
            <div class="checks">
              @for (c of checks(); track c.name) {
                <article>
                  <h3>{{ c.name }}</h3>
                  <p class="small">
                    <strong [class.out]="c.out">{{ c.now }}{{ c.out ? ' – outside the limit' : '' }}</strong>
                    &#32;<span class="muted">Limit: {{ c.limit }}</span>
                  </p>
                  @if (c.points.length) {
                    <app-chart [name]="c.name" [points]="c.points" [unit]="c.unit" [min]="c.min" [max]="c.max" [fault]="faultTime()" />
                  } @else {
                    <p class="empty">No values yet.</p>
                  }
                </article>
              }
            </div>
            <p class="muted small">Dashed line: the limit. Shaded: the {{ r.fault ? 'fault was active' : 'traffic was growing' }}.</p>
          </section>
        }
        @if (r.document?.spec?.load; as load) {
          <section class="card">
            <h2>Extra traffic</h2>
            <p>{{ trafficText(load.params) }}</p>
            @if (steps().length) {
              <table class="stack steps">
                <thead>
                  <tr>
                    <th scope="col">Extra per second</th>
                    <th scope="col">Sent</th>
                    <th scope="col">Failed</th>
                    <th scope="col">Average</th>
                    <th scope="col">Result</th>
                  </tr>
                </thead>
                <tbody>
                  @for (s of steps(); track s.rate) {
                    <tr>
                      <td data-label="Extra per second">{{ s.rate }}</td>
                      <td data-label="Sent">{{ s.result === 'running' ? '–' : format(s.sent) }}</td>
                      <td data-label="Failed">{{ s.result === 'running' ? '–' : format(s.failed, 'ratio') }}</td>
                      <td data-label="Average">{{ s.result === 'running' ? '–' : format(s.averageMs / 1000, 'seconds') }}</td>
                      <td data-label="Result" [class.out]="s.result === 'broke'">{{ stepResult(s) }}</td>
                    </tr>
                  }
                </tbody>
              </table>
            }
            @if (report()?.traffic; as t) {
              <dl class="traffic">
                <div>
                  <dt>Sent</dt>
                  <dd>{{ t.sent | number }}</dd>
                </div>
                <div>
                  <dt>Failed</dt>
                  <dd>{{ t.failed | number }}{{ t.sent ? ' (' + format(t.failed / t.sent, 'ratio') + ')' : '' }}</dd>
                </div>
                <div>
                  <dt>Could not be sent</dt>
                  <dd>{{ t.dropped | number }}</dd>
                </div>
                <div>
                  <dt>Average response time</dt>
                  <dd>{{ format(t.averageMs / 1000, 'seconds') }}</dd>
                </div>
              </dl>
            } @else if (trafficNow(); as t) {
              <dl class="traffic">
                <div>
                  <dt>Asked for</dt>
                  <dd>{{ format(t.asked, 'perSecond') }}</dd>
                </div>
                <div>
                  <dt>Sent</dt>
                  <dd>{{ format(t.sent, 'perSecond') }}</dd>
                </div>
                <div>
                  <dt>Failed</dt>
                  <dd>{{ format(t.failed, 'ratio') }}</dd>
                </div>
                <div>
                  <dt>Average response time</dt>
                  <dd>{{ format(t.averageMs / 1000, 'seconds') }}</dd>
                </div>
              </dl>
            } @else {
              <p class="empty">{{ r.state === 'Done' ? 'Nothing was sent.' : 'Nothing has been sent yet.' }}</p>
            }
            @if (trafficPoints().length) {
              <app-chart name="requests sent" [points]="trafficPoints()" unit="perSecond" [fault]="faultTime()" />
            }
            <p class="muted small">These numbers explain the result. The health checks decide it.</p>
          </section>
        }
        <section class="card">
          <h2>Timeline</h2>
          @if (timeline().length) {
            <ol class="timeline">
              @for (e of timeline(); track $index) {
                <li [class.warned]="e.type === 'warn'">
                  <time class="muted small">{{ e.time | date: 'HH:mm:ss' }}</time><span
                    >{{ e.type === 'warn' ? 'Warning: ' : '' }}{{ e.message }}</span
                  >
                </li>
              }
            </ol>
          } @else {
            <p class="empty">Nothing has happened yet.</p>
          }
        </section>
      } @else if (error()) {
        <h1>This run can't be shown</h1>
        <p class="note bad" role="alert">{{ error() }}</p>
      } @else {
        <p class="muted" role="status">Loading…</p>
      }
    </div>
  `,
  styles: `
    p {
      margin: 0.5rem 0 0;
      overflow-wrap: anywhere;
    }
    p.note {
      margin: 0;
    }
    ul {
      margin: 0.25rem 0 0;
      padding-left: 1.25rem;
      overflow-wrap: anywhere;
    }
    .big {
      font-size: 1.2rem;
    }
    dl {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(11rem, 1fr));
      gap: 0.5rem 1rem;
      margin: 1rem 0 0;
    }
    dt {
      font-size: 0.85rem;
      color: var(--mat-sys-on-surface-variant);
    }
    dd {
      margin: 0;
      overflow-wrap: anywhere;
    }
    .checks {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(min(100%, 24rem), 1fr));
      gap: 1.25rem;
    }
    article {
      min-width: 0;
    }
    .out {
      color: var(--bad);
    }
    .timeline {
      list-style: none;
      margin: 0;
      padding: 0;
    }
    .timeline li {
      display: grid;
      grid-template-columns: 4.5rem 1fr;
      gap: 0.5rem;
      padding: 0.25rem 0;
      overflow-wrap: anywhere;
    }
    .warned {
      color: var(--warn);
    }
  `,
})
export class RunPage {
  private readonly api = inject(Api);
  private readonly ask = inject(Ask);
  protected readonly session = inject(Session);
  protected readonly fault = faultName;
  protected readonly startedBy = startedBy;
  protected readonly format = formatValue;
  protected readonly trafficText = trafficText;
  protected readonly stepResult = stepResult;
  protected readonly timeText = timeText;
  readonly id = input.required<string>();

  protected readonly live = signal<LiveRun | null>(null);
  /** Has what the stream leaves out: document, queue position, undo steps. */
  private readonly details = signal<Run | null>(null);
  private readonly report = signal<Report | null>(null);
  private readonly templates = signal<CheckTemplate[]>([]);
  protected readonly error = signal('');
  protected readonly busy = signal(false);
  protected readonly plan = planText;
  private readonly clock = toSignal(timer(0, 1000));

  protected readonly run = computed<Run | null>(() => {
    const d = this.details();
    return d && { ...d, ...this.live()?.run() };
  });
  protected readonly words = computed(() => statusOf(this.run()!));
  protected readonly recovering = computed(() => ['Recovering', 'RecoveryPending'].includes(this.run()?.state ?? ''));
  protected readonly timeline = computed(
    () =>
      this.live()
        ?.events()
        .filter((e) => e.type !== 'sample' && e.type !== 'traffic') ?? [],
  );

  protected readonly faultTime = computed(() => {
    let from: number | undefined;
    let to: number | undefined;
    for (const e of this.live()?.events() ?? []) {
      const t = Date.parse(e.time) / 1000;
      if (e.type === 'state' && e.status === 'Observing') from ??= t;
      if (e.type === 'state' && e.status === 'Verifying' && from !== undefined) to ??= t;
    }
    return from === undefined ? undefined : { from, to };
  });

  protected readonly left = computed(() => {
    this.clock();
    const r = this.run();
    const f = this.faultTime();
    const length = seconds(r?.document?.spec.duration);
    if (r?.state !== 'Running' || r.status !== 'Observing' || r.abortRequested || !f || length === null) return 0;
    return Math.min(length, Math.max(0, Math.ceil(f.from + length - Date.now() / 1000))); // clocks may differ
  });

  protected readonly trafficNow = computed(() => this.live()?.traffic().at(-1));
  protected readonly trafficPoints = computed(() =>
    (this.live()?.traffic() ?? []).map((t) => ({ t: Date.parse(t.time) / 1000, v: t.sent })),
  );

  protected readonly steps = computed(() => this.report()?.limit?.steps ?? this.live()?.steps() ?? []);

  protected readonly targets = computed(() => (this.report()?.selection?.selected ?? []).map((t) => t.name).join(', '));

  protected readonly checks = computed(() => {
    const samples = this.live()?.samples();
    const done = this.run()?.state === 'Done';
    return (this.run()?.document?.spec.steadyState ?? []).map((c) => {
      const unit = this.templates().find((t) => Object.values(t.queries).includes(c.query))?.unit ?? '';
      const points = samples?.get(c.name) ?? [];
      const now = points.at(-1)?.v;
      return {
        ...c,
        unit,
        points,
        now: points.length ? `${done ? 'Last' : 'Now'} ${formatValue(now, unit)}` : 'No value',
        out: now !== undefined && ((c.max !== undefined && now > c.max) || (c.min !== undefined && now < c.min)),
        limit: limitText(c, unit) + (c.for && c.for !== '0s' ? `, may be broken for ${shortDuration(c.for)}` : ''),
      };
    });
  });

  constructor() {
    effect((cleanup) => {
      const id = this.id();
      untracked(() => {
        this.details.set(null);
        this.watch(id);
      });
      cleanup(() => this.live()?.close());
    });
    // The queue position and who may answer are not in the stream.
    effect((cleanup) => {
      const r = this.run();
      if (r && this.notStarted(r)) {
        const again = setInterval(() => this.refresh(this.id()), 5000);
        cleanup(() => clearInterval(again));
      }
    });
    effect(() => {
      if (this.live()?.connected()) untracked(() => this.error.set('')); // a short outage is over
    });
    effect(() => {
      if (this.live()?.ended()) untracked(() => this.finished(this.id()));
    });
  }

  /** Follows the run from now on; also after a retried rollback. */
  protected watch(id: string): void {
    this.live()?.close();
    this.error.set('');
    this.report.set(null);
    this.live.set(new LiveRun(id, () => this.refresh(id)));
    this.refresh(id);
  }

  protected notStarted(r: Run): boolean {
    return r.state === 'Pending' || r.state === 'WaitingApproval';
  }

  protected refresh(id: string): void {
    this.api.run(id).subscribe({
      next: (r) => {
        if (id !== this.id()) return;
        const first = this.details() === null;
        this.details.set(r);
        this.error.set('');
        if (first) {
          this.api
            .checkTemplates(r.environment)
            .subscribe({ next: (t) => this.templates.set(t.templates), error: () => this.templates.set([]) });
        }
      },
      error: (e) => {
        const p = asProblem(e);
        if (p.status === 404) {
          this.live()?.close();
          this.error.set('There is no run with this address. If it was an old one, it may have been removed.');
        } else {
          this.error.set(p.detail);
        }
      },
    });
  }

  private finished(id: string): void {
    this.refresh(id); // now with the undo steps, if any
    this.api.report(id).subscribe({ next: (r) => id === this.id() && this.report.set(r), error: () => undefined }); // cancelled runs have none
  }

  protected abort(r: Run): void {
    this.ask
      .reason({
        title: this.notStarted(r) ? 'Cancel this run?' : 'Abort this run?',
        text: this.notStarted(r)
          ? 'It has not started yet.'
          : r.fault
            ? 'The fault is undone right away and the run ends without a verdict.'
            : 'The extra traffic stops right away. What held until now stays in the report.',
        yes: this.notStarted(r) ? 'Cancel run' : 'Abort',
        danger: true,
        reason: 'optional',
      })
      .subscribe((reason) => {
        if (reason === undefined) return;
        this.busy.set(true);
        this.api.abort(r.runId, reason).subscribe({
          next: () => {
            this.busy.set(false);
            this.refresh(r.runId);
          },
          error: (e) => {
            this.busy.set(false);
            this.error.set(asProblem(e).detail);
          },
        });
      });
  }
}
