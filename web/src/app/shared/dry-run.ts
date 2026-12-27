import { Component, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { Api, asProblem } from '../core/api';
import { LiveRun } from '../core/live-run';
import { CheckTemplate, ExperimentDocument, Report } from '../core/model';
import { formatValue, limitText, trafficText } from '../core/words';

/** What a run would hit and what the health checks show now. */
@Component({
  selector: 'app-dry-run',
  template: `
    <section class="card" aria-live="polite">
      <h2>Dry run</h2>
      @if (outdated()) {
        <p class="note warn">You changed the experiment since this dry run. Run it again to see what would happen now.</p>
      }
      @if (error()) {
        <p class="note bad">{{ error() }}</p>
      } @else if (!report()) {
        <p class="muted">{{ waiting() }}</p>
      } @else {
        @if (good()) {
          <p class="note ok">{{ search() ? 'No traffic was sent.' : 'Nothing was broken.' }} This is what a real run would do.</p>
        } @else {
          <p class="note warn"><strong>A real run would not work now.</strong> {{ report()?.reason }}</p>
        }
        @if (!search()) {
          <h3>Would hit</h3>
        }
        @if (search()) {
          <!-- nothing is hit on purpose -->
        } @else if (selected().length) {
          <ul>
            @for (t of selected(); track t.id) {
              <li>{{ t.name }}</li>
            }
          </ul>
        } @else {
          <p class="empty">Nothing.</p>
        }
        @if (report()?.selection?.cappedBy; as why) {
          <p class="muted small">Fewer than asked for: {{ why }}</p>
        }
        @if (document().spec.load; as load) {
          <h3>Would send</h3>
          <p>{{ traffic(load.params) }}. A dry run sends nothing.</p>
        }
        @if (left().length) {
          <h3>Would leave alone</h3>
          <ul>
            @for (t of left(); track t.id) {
              <li>{{ t.name }}{{ t.reason ? ': ' + t.reason : '' }}</li>
            }
          </ul>
        }
        @if (values().length) {
          <h3>Health checks now</h3>
          <ul>
            @for (c of values(); track c.name) {
              <li>
                <span aria-hidden="true">{{ c.ok ? '✓' : '✕' }}</span> {{ c.name }}: <strong>{{ c.now }}</strong>, limit {{ c.limit
                }}{{ c.ok ? '' : ' – ' + c.problem }}
              </li>
            }
          </ul>
        }
      }
    </section>
  `,
  styles:
    'h3 { margin-top: 1rem; } p { margin: 0; overflow-wrap: anywhere; } ul { margin: .25rem 0 0; padding-left: 1.2rem; } li { overflow-wrap: anywhere; }',
})
export class DryRun {
  private readonly api = inject(Api);
  readonly runId = input.required<string>();
  readonly document = input.required<ExperimentDocument>();
  /** The experiment on screen is no longer the one that was tried. */
  readonly outdated = input(false);
  readonly templates = input<CheckTemplate[]>([]);
  protected readonly traffic = trafficText;
  private readonly live = signal<LiveRun | null>(null);
  protected readonly report = signal<Report | null>(null);
  protected readonly error = signal('');

  protected readonly waiting = computed(() =>
    this.live()?.run()?.state === 'Running'
      ? 'Looking at the targets and the health checks…'
      : 'Waiting for an agent. If this takes long, check on the dashboard that one is connected.',
  );
  protected readonly search = computed(() => this.document().spec.load?.params.pattern === 'steps');
  protected readonly good = computed(() => this.report()?.status === 'DryRun');
  protected readonly selected = computed(() => this.report()?.selection?.selected ?? []);
  protected readonly left = computed(() => this.report()?.selection?.excluded ?? []);
  protected readonly values = computed(() => {
    const stats = this.report()?.checks?.['precheck'];
    return !stats
      ? []
      : this.document().spec.steadyState.map((c) => {
          const unit = this.templates().find((t) => Object.values(t.queries).includes(c.query))?.unit ?? '';
          const s = stats[c.name];
          const measured = (s?.samples ?? 0) > 0;
          const inside = measured && (c.max === undefined || s.last <= c.max) && (c.min === undefined || s.last >= c.min);
          return {
            name: c.name,
            ok: inside,
            now: measured ? formatValue(s.last, unit) : 'no value',
            limit: limitText(c, unit),
            problem: measured ? 'outside the limit' : 'the query returned nothing',
          };
        });
  });

  constructor() {
    effect((cleanup) => {
      const id = this.runId();
      const live = new LiveRun(id, () => this.api.run(id).subscribe({ error: (e) => this.error.set(asProblem(e).detail) }));
      untracked(() => {
        this.report.set(null);
        this.error.set('');
        this.live.set(live);
      });
      cleanup(() => live.close());
    });
    effect(() => {
      const live = this.live();
      if (live?.connected()) untracked(() => this.error.set('')); // a short outage is over
      if (!live?.ended()) return;
      untracked(() => {
        const r = live.run();
        this.api.report(this.runId()).subscribe({
          next: (x) => live === this.live() && this.report.set(x),
          error: () => this.error.set(`The dry run ended without a result: ${r?.reason || r?.status || 'unknown reason'}`),
        });
      });
    });
  }
}
