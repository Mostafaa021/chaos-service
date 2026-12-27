import {
  Component,
  DestroyRef,
  ElementRef,
  computed,
  effect,
  inject,
  input,
  numberAttribute,
  signal,
  untracked,
  viewChild,
} from '@angular/core';
import { FormGroup, FormsModule, ReactiveFormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { Router, RouterLink } from '@angular/router';
import { FormlyFieldConfig, FormlyForm } from '@ngx-formly/core';
import { forkJoin, map, of, switchMap } from 'rxjs';
import { Api, Problem, asProblem } from '../core/api';
import {
  CheckRow,
  ExperimentForm,
  emptyForm,
  mistakes,
  sameDocument,
  newCheck,
  stepRates,
  toDocument,
  toForm,
  useService,
  useTemplate,
  serviceOf,
} from '../core/experiment-form';
import { Drafts } from '../core/draft';
import { faultFields } from '../core/fault-fields';
import { CheckTemplates, Environment, Experiment, ExperimentDocument, Limits, Plugin, Run } from '../core/model';
import { Session } from '../core/session';
import { faultName, seconds, shortDuration, teamNames, timeText, trafficText, windowsText } from '../core/words';
import { Ask } from '../shared/ask';
import { DryRun } from '../shared/dry-run';
import { RunsTable } from '../shared/runs-table';

const composeService = 'com.docker.compose.service';
/** Not a service name: those have no spaces. */
const otherPods = 'other pods';

@Component({
  selector: 'app-editor',
  imports: [
    DryRun,
    FormlyForm,
    FormsModule,
    MatButtonModule,
    MatFormFieldModule,
    MatInputModule,
    ReactiveFormsModule,
    RouterLink,
    RunsTable,
  ],
  host: { '(window:beforeunload)': 'leaving($event)' },
  template: `
    <div class="page">
      @if (form(); as f) {
        <div class="head">
          <h1>{{ saved() ? saved()!.name : 'New experiment' }}</h1>
          @if (saved(); as e) {
            @if (latest() > 1) {
              <label class="row small"
                >Version
                <select #v (change)="$event.stopPropagation(); openVersion(+v.value, v)" name="version">
                  @for (v of versions(); track v) {
                    <option [value]="v" [selected]="v === e.version">{{ v }}{{ v === latest() ? ' (latest)' : '' }}</option>
                  }
                </select>
              </label>
            }
          }
        </div>
        @if (saved()?.archived) {
          <p class="note warn">This experiment is archived. Restore it in the list before you change or start it.</p>
        } @else if (saved() && saved()!.version < latest()) {
          <p class="note">You are looking at an old version. Saving it makes it the newest one.</p>
        }
        @if (!session.canRun()) {
          <p class="note">You can look at this experiment. To change or start it you need the role engineer.</p>
        }

        <form (ngSubmit)="save()" (input)="touched()" (change)="touched()" novalidate>
          <fieldset [disabled]="readonly() || busy()">
            <section class="card">
              <h2>What it is</h2>
              <div class="fields">
                <mat-form-field
                  ><mat-label>Name</mat-label><input matInput name="name" [(ngModel)]="f.name" maxlength="256"
                /></mat-form-field>
                <mat-form-field
                  ><mat-label>Team (optional)</mat-label><input matInput name="team" [(ngModel)]="f.team" maxlength="256"
                /></mat-form-field>
                <mat-form-field>
                  <mat-label>Environment</mat-label>
                  <select matNativeControl name="environment" [(ngModel)]="f.environment" (ngModelChange)="environmentChanged()">
                    @for (e of environments(); track e.name) {
                      <option [value]="e.name">{{ e.name }}</option>
                    }
                    @if (!environment()) {
                      <option [value]="f.environment">{{ f.environment }} (not configured)</option>
                    }
                  </select>
                </mat-form-field>
              </div>
              @if (environment()?.windows) {
                <p class="muted">{{ hours(environment()!) }}</p>
              }
              @if (environment()?.traffic || f.search) {
                <div role="radiogroup" aria-labelledby="question" class="question">
                  <h3 id="question">What do you want to test?</h3>
                  <label
                    ><input type="radio" name="search" [value]="false" [(ngModel)]="f.search" (ngModelChange)="searchChanged()" /> What
                    happens when something breaks</label
                  >
                  <label
                    ><input type="radio" name="search" [value]="true" [(ngModel)]="f.search" (ngModelChange)="searchChanged()" /> How much
                    traffic it can take</label
                  >
                </div>
              }
            </section>

            @if (f.search) {
              <section class="card">
                <h2>How much traffic</h2>
                <p class="muted">
                  Nothing is broken. The traffic grows step by step and stops at the first step where a health check breaks.
                </p>
                <div class="fields">
                  <mat-form-field>
                    <mat-label>Send requests to</mat-label>
                    <select matNativeControl name="searchTarget" [(ngModel)]="f.steps.target">
                      @if (!f.steps.target) {
                        <option value="">Choose…</option>
                      }
                      @for (t of environment()?.traffic?.targets; track t) {
                        <option [value]="t">{{ t }}</option>
                      }
                      @if (f.steps.target && !environment()?.traffic?.targets?.includes(f.steps.target)) {
                        <option [value]="f.steps.target">{{ f.steps.target }} (not allowed here)</option>
                      }
                    </select>
                  </mat-form-field>
                  <mat-form-field
                    ><mat-label>First step</mat-label
                    ><input matInput type="number" min="1" name="stepFirst" [(ngModel)]="f.steps.rate" /><mat-hint
                      >Requests per second, on top of what is there already</mat-hint
                    ></mat-form-field
                  >
                  <mat-form-field
                    ><mat-label>Added each time</mat-label
                    ><input matInput type="number" min="1" name="stepMore" [(ngModel)]="f.steps.step" /><mat-hint
                      >Smaller steps give a more exact number</mat-hint
                    ></mat-form-field
                  >
                  <mat-form-field
                    ><mat-label>Last step</mat-label
                    ><input matInput type="number" min="1" name="stepLast" [(ngModel)]="f.steps.peak" /><mat-hint
                      >At most {{ environment()?.traffic?.limit ?? 0 }} here. An admin can change that</mat-hint
                    ></mat-form-field
                  >
                  <mat-form-field
                    ><mat-label>Each step lasts</mat-label><input matInput name="stepFor" [(ngModel)]="f.steps.stepFor" /><mat-hint
                      >At least 40s: the first 30s don't count</mat-hint
                    ></mat-form-field
                  >
                  <mat-form-field
                    ><mat-label>Must hold at least (optional)</mat-label
                    ><input matInput type="number" min="1" name="stepGoal" [(ngModel)]="f.steps.goal" /><mat-hint
                      >One of the steps. Empty: just measure</mat-hint
                    ></mat-form-field
                  >
                </div>
                @if (plan(); as p) {
                  <p class="sum" role="status">{{ p }}</p>
                }
              </section>
            } @else {
              <section class="card">
                <h2>What to break</h2>
                <div class="fields">
                  <mat-form-field class="wide">
                    <mat-label>Fault</mat-label>
                    <select matNativeControl name="fault" [(ngModel)]="f.fault" (ngModelChange)="faultChanged()">
                      @for (p of plugins(); track p.info.name) {
                        @if (allowed(p) || p.info.name === f.fault) {
                          <option [value]="p.info.name" [disabled]="!allowed(p)">
                            {{ fault(p.info.name) }}{{ allowed(p) ? '' : ' (not allowed here)' }}
                          </option>
                        }
                      }
                      @if (!plugin()) {
                        <option [value]="f.fault">{{ f.fault }} (unknown)</option>
                      }
                    </select>
                    <mat-hint>{{ plugin()?.info?.description }}</mat-hint>
                  </mat-form-field>
                  @if (plugin()?.info?.targetKind === 'kubernetes' && environment()?.services?.length) {
                    <mat-form-field class="wide">
                      <mat-label>Service</mat-label>
                      <select matNativeControl name="target" [ngModel]="target()" (ngModelChange)="targetChanged($event)">
                        @if (!target()) {
                          <option value="">Choose…</option>
                        }
                        @for (s of environment()!.services; track s.name) {
                          <option [value]="s.name">{{ s.name }}</option>
                        }
                        <option [value]="otherPods">Other pods, by namespace and labels</option>
                      </select>
                    </mat-form-field>
                  }
                  @if (plugin()?.info?.targetKind === 'kubernetes' && byLabels()) {
                    <mat-form-field class="wide"
                      ><mat-label>Namespace</mat-label><input matInput name="namespace" [(ngModel)]="f.namespace"
                    /></mat-form-field>
                  }
                </div>
                @if (byLabels()) {
                  <h3>Targets with these labels</h3>
                  @for (l of f.labels; track l) {
                    <div class="fields labels">
                      <mat-form-field
                        ><mat-label>Label</mat-label><input matInput [name]="'key' + $index" [(ngModel)]="l.key" list="label-names"
                      /></mat-form-field>
                      <mat-form-field
                        ><mat-label>Value</mat-label
                        ><input
                          matInput
                          [name]="'value' + $index"
                          [(ngModel)]="l.value"
                          [attr.list]="l.key === composeService ? 'services' : null"
                      /></mat-form-field>
                      <button mat-button type="button" (click)="remove(f.labels, l)" [attr.aria-label]="'Remove label ' + ($index + 1)">
                        Remove
                      </button>
                    </div>
                  }
                  <button mat-button type="button" (click)="f.labels.push({ key: '', value: '' })">Add label</button>
                  <datalist id="label-names"><option [value]="composeService"></option></datalist>
                  <datalist id="services">
                    @for (s of ready().services; track s) {
                      <option [value]="s"></option>
                    }
                  </datalist>
                }
                @if (fields(); as x) {
                  <div [formGroup]="x.group" class="params">
                    <formly-form [form]="x.group" [fields]="x.fields" [model]="f.params" (modelChange)="paramsChanged($event)" />
                  </div>
                }
                @if (plugin()?.info?.usesBlastRadius) {
                  <h3>How many</h3>
                  <div class="fields">
                    <mat-form-field>
                      <mat-label>Counted as</mat-label>
                      <select matNativeControl name="mode" [(ngModel)]="f.blast.mode">
                        <option value="count">Number of targets</option>
                        <option value="percent">Percent of targets</option>
                      </select>
                    </mat-form-field>
                    <mat-form-field
                      ><mat-label>{{ f.blast.mode === 'percent' ? 'Percent' : 'Number' }}</mat-label
                      ><input matInput type="number" min="1" name="value" [(ngModel)]="f.blast.value" /><mat-hint
                        >At most {{ f.blast.mode === 'percent' ? limits()?.maxBlastRadiusPercent + ' %, and never more than ' : ''
                        }}{{ limits()?.maxTargets }} targets</mat-hint
                      ></mat-form-field
                    >
                    <mat-form-field
                      ><mat-label>Must stay healthy</mat-label
                      ><input matInput type="number" min="0" name="healthy" [(ngModel)]="f.blast.minHealthyRemaining" /><mat-hint
                        >With fewer, the run is skipped</mat-hint
                      ></mat-form-field
                    >
                  </div>
                }
              </section>
            }

            <section class="card">
              <h2>{{ f.search ? 'Recovery and measuring' : 'For how long' }}</h2>
              <div class="fields">
                @if (!f.search) {
                  <mat-form-field
                    ><mat-label>How long</mat-label><input matInput name="duration" [(ngModel)]="f.duration" /><mat-hint
                      >Such as 45s or 2m; at most {{ short(limits()?.maxDuration) }}</mat-hint
                    ></mat-form-field
                  >
                }
                <mat-form-field
                  ><mat-label>Time to recover</mat-label><input matInput name="within" [(ngModel)]="f.within" /><mat-hint
                    >Healthy again this long after the {{ f.search ? 'traffic has stopped' : 'fault is gone' }}</mat-hint
                  ></mat-form-field
                >
              </div>
              <details>
                <summary>Measuring</summary>
                <div class="fields">
                  <mat-form-field
                    ><mat-label>Measure every</mat-label><input matInput name="interval" [(ngModel)]="f.interval"
                  /></mat-form-field>
                  <mat-form-field
                    ><mat-label>Missing values allowed in a row</mat-label
                    ><input matInput type="number" min="1" name="gaps" [(ngModel)]="f.maxGaps" /><mat-hint
                      >With more, the run stops: it would be blind</mat-hint
                    ></mat-form-field
                  >
                </div>
              </details>
            </section>

            @if (!f.search && (environment()?.traffic || f.traffic.target)) {
              <section class="card">
                <h2>Extra traffic</h2>
                <p class="muted">Sends requests while the fault is active, to see whether the system copes with both at once.</p>
                <div class="fields">
                  <mat-form-field>
                    <mat-label>Send requests to</mat-label>
                    <select matNativeControl name="trafficTarget" [(ngModel)]="f.traffic.target">
                      <option value="">Nowhere: no extra traffic</option>
                      @for (t of environment()?.traffic?.targets; track t) {
                        <option [value]="t">{{ t }}</option>
                      }
                      @if (f.traffic.target && !environment()?.traffic?.targets?.includes(f.traffic.target)) {
                        <option [value]="f.traffic.target">{{ f.traffic.target }} (not allowed here)</option>
                      }
                    </select>
                  </mat-form-field>
                  @if (f.traffic.target) {
                    <mat-form-field>
                      <mat-label>Pattern</mat-label>
                      <select matNativeControl name="trafficPattern" [(ngModel)]="f.traffic.pattern">
                        <option value="steady">Always the same</option>
                        <option value="ramp">Grows while the fault is active</option>
                        <option value="spike">Sudden rush while the fault is active</option>
                      </select>
                    </mat-form-field>
                    <mat-form-field
                      ><mat-label>Requests per second</mat-label
                      ><input matInput type="number" min="1" name="trafficRate" [(ngModel)]="f.traffic.rate" /><mat-hint
                        >At most {{ environment()?.traffic?.limit ?? 0 }}, on top of what is there already</mat-hint
                      ></mat-form-field
                    >
                    @if (f.traffic.pattern !== 'steady') {
                      <mat-form-field
                        ><mat-label>Highest, per second</mat-label
                        ><input matInput type="number" min="1" name="trafficPeak" [(ngModel)]="f.traffic.peak" /><mat-hint
                          >At most {{ environment()?.traffic?.limit ?? 0 }}</mat-hint
                        ></mat-form-field
                      >
                    }
                    @if (f.traffic.pattern === 'spike') {
                      <mat-form-field
                        ><mat-label>Length of the rush</mat-label
                        ><input matInput name="trafficPeakFor" [(ngModel)]="f.traffic.peakFor" /><mat-hint
                          >Such as 20s. It starts after a third of the fault</mat-hint
                        ></mat-form-field
                      >
                    }
                  }
                </div>
              </section>
            }

            <section class="card">
              <h2>Health checks</h2>
              <p class="muted">
                {{
                  f.search
                    ? 'A step holds if every check stays within its limits. Add checks for more services to see which one gives way first.'
                    : 'The run passes if every check stays within its limits while the fault is active, and recovers afterwards.'
                }}
              </p>
              @for (c of f.checks; track c.uid) {
                <div class="item" role="group" [attr.aria-label]="'Health check ' + ($index + 1)">
                  <div class="fields">
                    <mat-form-field>
                      <mat-label>Check</mat-label>
                      <select matNativeControl [name]="'template' + c.uid" [ngModel]="c.template" (ngModelChange)="pick(c, $event)">
                        @for (t of ready().templates; track t.id) {
                          <option [value]="t.id">{{ t.name }}</option>
                        }
                        <option value="">Own query</option>
                      </select>
                      <mat-hint>{{ template(c)?.description }}</mat-hint>
                    </mat-form-field>
                    @if (c.template) {
                      <mat-form-field>
                        <mat-label>Of service</mat-label>
                        <select matNativeControl [name]="'service' + c.uid" [ngModel]="c.service" (ngModelChange)="service(c, $event)">
                          @for (s of ready().services; track s) {
                            <option [value]="s">{{ s }}</option>
                          }
                        </select>
                      </mat-form-field>
                    }
                    <mat-form-field
                      ><mat-label>Name</mat-label><input matInput [name]="'name' + c.uid" [(ngModel)]="c.name"
                    /></mat-form-field>
                    @if (!c.template) {
                      <mat-form-field class="wide"
                        ><mat-label>Prometheus query</mat-label
                        ><textarea
                          matInput
                          rows="3"
                          class="query"
                          [name]="'query' + c.uid"
                          [(ngModel)]="c.query"
                          spellcheck="false"
                        ></textarea
                        ><mat-hint>{{
                          f.search
                            ? 'Must return one number. If it looks back more than 30s, it still sees the step before'
                            : 'Must return one number'
                        }}</mat-hint></mat-form-field
                      >
                    }
                    <mat-form-field
                      ><mat-label>At least</mat-label
                      ><input matInput type="number" step="any" [name]="'min' + c.uid" [(ngModel)]="c.min" /><mat-hint>{{
                        unitHint(c)
                      }}</mat-hint></mat-form-field
                    >
                    <mat-form-field
                      ><mat-label>At most</mat-label
                      ><input matInput type="number" step="any" [name]="'max' + c.uid" [(ngModel)]="c.max" /><mat-hint>{{
                        unitHint(c)
                      }}</mat-hint></mat-form-field
                    >
                    <mat-form-field
                      ><mat-label>May be broken for (optional)</mat-label
                      ><input matInput [name]="'for' + c.uid" [(ngModel)]="c.for" /><mat-hint>Empty: not at all</mat-hint></mat-form-field
                    >
                  </div>
                  <button mat-button type="button" (click)="removeCheck(c)" [attr.aria-label]="'Remove check ' + c.name">
                    Remove check
                  </button>
                </div>
              }
              <button mat-stroked-button type="button" (click)="addCheck()">Add health check</button>
            </section>

            <section class="card">
              <h2>Stop early (recommended)</h2>
              <p class="muted">
                {{ f.search ? 'Stops the traffic at once' : 'Ends the run and undoes the fault as soon as' }}
                {{
                  f.search
                    ? 'when things get much worse than expected, also at the start of a step.'
                    : 'things get much worse than expected.'
                }}
                Use wider limits than above.
              </p>
              @for (s of f.stops; track s) {
                <div class="item" role="group" [attr.aria-label]="'Early stop ' + ($index + 1)">
                  <div class="fields">
                    <mat-form-field>
                      <mat-label>If this check</mat-label>
                      <select matNativeControl [name]="'stop' + $index" [(ngModel)]="s.check">
                        @if (s.check === null) {
                          <option [ngValue]="null">{{ s.missing ? s.missing + ' (does not exist)' : 'Choose…' }}</option>
                        }
                        @for (c of f.checks; track c.uid) {
                          <option [ngValue]="c.uid">{{ c.name || 'Health check ' + ($index + 1) }}</option>
                        }
                      </select>
                    </mat-form-field>
                    <mat-form-field
                      ><mat-label>Is below</mat-label
                      ><input matInput type="number" step="any" [name]="'stopmin' + $index" [(ngModel)]="s.min"
                    /></mat-form-field>
                    <mat-form-field
                      ><mat-label>Is above</mat-label
                      ><input matInput type="number" step="any" [name]="'stopmax' + $index" [(ngModel)]="s.max"
                    /></mat-form-field>
                    <mat-form-field
                      ><mat-label>For this long</mat-label><input matInput [name]="'stopfor' + $index" [(ngModel)]="s.for"
                    /></mat-form-field>
                  </div>
                  <button mat-button type="button" (click)="remove(f.stops, s)" [attr.aria-label]="'Remove early stop ' + ($index + 1)">
                    Remove
                  </button>
                </div>
              }
              <button mat-stroked-button type="button" (click)="addStop()">Add early stop</button>
            </section>
          </fieldset>

          @if (problem(); as p) {
            <div #refusal class="note bad" role="alert">
              <p>{{ p.detail }}</p>
              @if (p.problems.length) {
                <ul>
                  @for (x of p.problems; track $index) {
                    <li>{{ x }}</li>
                  }
                </ul>
              }
              @if (p.code === 'CONFLICT' && conflict()) {
                <div class="row">
                  <button mat-stroked-button type="button" [disabled]="busy()" (click)="reload()">Open the newest version</button>
                  <button mat-stroked-button type="button" [disabled]="busy()" (click)="saveCopy()">Save mine as a copy</button>
                </div>
              }
            </div>
          }
          @if (!readonly()) {
            <div class="actions row">
              <button mat-stroked-button type="button" [disabled]="busy()" (click)="dry()">Dry run</button>
              <button mat-stroked-button type="submit" [disabled]="busy() || !unsaved()">Save</button>
              <button mat-flat-button type="button" [disabled]="busy()" (click)="start()">
                {{ unsaved() ? 'Save and start' : 'Start' }}
              </button>
              <span class="muted small" role="status">{{ message() || (unsaved() ? 'Not saved yet' : '') }}</span>
            </div>
          }
        </form>
        @if (dryRun(); as d) {
          <app-dry-run [runId]="d.id" [document]="d.document" [templates]="d.templates" [outdated]="dryRunOutdated()" />
        }
        @if (history().length) {
          <section class="card">
            <h2>Last runs of this experiment</h2>
            <app-runs-table [runs]="history()" />
          </section>
        }
      } @else if (problem()) {
        <h1>This experiment can't be shown</h1>
        <p class="note bad" role="alert">{{ problem()!.detail }}</p>
        <p><a routerLink="/experiments">All experiments</a></p>
      } @else {
        <p class="muted" role="status">Loading…</p>
      }
    </div>
  `,
  styles: `
    form,
    fieldset {
      display: grid;
      grid-template-columns: minmax(0, 1fr);
      gap: 1.5rem;
    }
    .params {
      margin-top: 1rem;
    }
    .question label {
      display: block;
      padding: 0.25rem 0;
    }
    p.sum {
      margin: 1rem 0 0;
    }
    h3 {
      margin: 1rem 0 0.5rem;
    }
    p {
      margin: 0 0 0.75rem;
    }
    p.note,
    .note p {
      margin: 0;
    }
    .fields {
      row-gap: 1rem;
    }
    .labels {
      margin-bottom: 0.5rem;
    }
    .labels button {
      justify-self: start;
      align-self: center;
    }
    .item {
      border-top: 1px solid var(--line);
      padding: 1rem 0 0.5rem;
    }
    .query {
      font:
        0.85rem/1.5 ui-monospace,
        Consolas,
        monospace;
    }
    details {
      margin-top: 1rem;
    }
    summary {
      cursor: pointer;
      margin-bottom: 0.75rem;
    }
    .actions {
      position: sticky;
      bottom: 0;
      background: var(--mat-sys-surface);
      padding: 0.75rem 0;
      border-top: 1px solid var(--line);
      z-index: 2;
    }
  `,
})
export class Editor {
  private readonly api = inject(Api);
  private readonly ask = inject(Ask);
  private readonly drafts = inject(Drafts);
  private readonly router = inject(Router);
  protected readonly session = inject(Session);
  protected readonly fault = faultName;
  protected readonly composeService = composeService;
  protected readonly otherPods = otherPods;
  /** The target is written as namespace and labels, although services are listed. */
  private readonly ownTarget = signal(false);

  readonly id = input<string>();
  readonly version = input(0, { transform: (v: unknown) => numberAttribute(v, 0) });

  /** Edited in place by the template; a new object only when another one is opened. */
  protected readonly form = signal<ExperimentForm | null>(null);
  /** Goes up with every change, for what is calculated from the form. */
  private readonly changes = signal(0);
  protected readonly saved = signal<Experiment | null>(null);
  protected readonly latest = signal(0);
  private readonly before = signal('');
  protected readonly plugins = signal<Plugin[]>([]);
  protected readonly environments = signal<Environment[]>([]);
  private readonly guardrails = signal<Limits | undefined>(undefined);
  protected readonly ready = signal<CheckTemplates>({ services: [], templates: [] });
  protected readonly history = signal<Run[]>([]);
  protected readonly fields = signal<{ group: FormGroup; fields: FormlyFieldConfig[] } | null>(null);
  protected readonly dryRun = signal<{ id: string; document: ExperimentDocument; templates: CheckTemplates['templates'] } | null>(null);
  protected readonly problem = signal<Problem | null>(null);
  protected readonly conflict = signal(false);
  protected readonly busy = signal(false);
  protected readonly message = signal('');
  /** Repeating a start whose answer got lost must not start a second run. */
  private startKey = '';

  protected readonly readonly = computed(() => !this.session.canRun() || this.saved()?.archived === true);
  protected readonly versions = computed(() => Array.from({ length: this.latest() }, (_, i) => this.latest() - i));

  private readonly refusal = viewChild<ElementRef<HTMLElement>>('refusal');

  constructor() {
    // The buttons stay on the screen, the reason below the long form may not be.
    effect(() => {
      if (this.problem()) this.refusal()?.nativeElement.scrollIntoView({ block: 'center' });
    });
    effect(() => {
      const id = this.id();
      const version = this.version();
      untracked(() => this.load(id, version));
    });
    // After the first save this is a new page: it goes on showing what the old one said.
    const said = this.router.currentNavigation()?.extras.info;
    if (typeof said === 'string') this.message.set(said);
    // Without a session nobody can be asked whether to stay, so the work waits for its owner.
    const user = this.session.user()?.name;
    inject(DestroyRef).onDestroy(() => {
      if (user && !this.session.user() && this.changed()) {
        this.drafts.keep({
          user,
          id: this.id(),
          version: this.version(),
          form: this.form()!,
          saved: this.saved(),
          latest: this.latest(),
          before: this.before(),
        });
      }
    });
  }

  protected readonly hours = windowsText;
  protected readonly short = shortDuration;
  protected plugin(): Plugin | undefined {
    return this.plugins().find((p) => p.info.name === this.form()?.fault);
  }
  /** The most that counts in the chosen environment. */
  protected limits(): Limits | undefined {
    return this.environment()?.limits ?? this.guardrails();
  }

  protected environment(): Environment | undefined {
    return this.environments().find((e) => e.name === this.form()?.environment);
  }
  protected template(c: CheckRow) {
    return this.ready().templates.find((t) => t.id === c.template);
  }
  protected unitHint(c: CheckRow): string {
    return { ratio: '0.01 is 1 %', seconds: 'In seconds', perSecond: 'Per second' }[this.template(c)?.unit ?? ''] ?? '';
  }

  private document(): ExperimentDocument {
    return toDocument(this.form()!, this.plugin(), this.saved()?.document);
  }

  private readonly changed = computed(() => {
    this.changes();
    return this.form() !== null && JSON.stringify(this.document()) !== this.before();
  });
  readonly unsaved = computed(() => !this.readonly() && this.changed());

  protected readonly dryRunOutdated = computed(() => {
    this.changes();
    return this.form() !== null && !sameDocument(this.document(), this.dryRun()?.document);
  });

  protected touched(): void {
    this.changes.update((n) => n + 1);
  }

  protected leaving(e: BeforeUnloadEvent): void {
    if (this.unsaved()) e.preventDefault();
  }

  // ---- opening ----

  private load(id: string | undefined, version: number): void {
    this.problem.set(null);
    this.form.set(null);
    const experiment = id
      ? this.api
          .experiment(id)
          .pipe(
            switchMap((newest) =>
              (version && version !== newest.version ? this.api.experiment(id, version) : of(newest)).pipe(
                map((shown) => ({ shown, latest: newest.version })),
              ),
            ),
          )
      : of(null);
    forkJoin({ experiment, plugins: this.api.plugins(), env: this.api.environments() })
      .pipe(
        switchMap((x) => {
          const name = x.experiment?.shown.document?.spec.environment ?? x.env.environments[0]?.name ?? '';
          const known = x.env.environments.some((e) => e.name === name);
          return (known ? this.api.checkTemplates(name) : of({ services: [], templates: [] })).pipe(
            map((ready) => ({ ...x, ready, name })),
          );
        }),
      )
      .subscribe({
        next: (x) => {
          if (id !== this.id() || version !== this.version()) return;
          this.plugins.set([...x.plugins].sort((a, b) => Number(b.allowed) - Number(a.allowed)));
          this.environments.set(x.env.environments);
          this.guardrails.set(x.env.guardrails);
          this.ready.set(x.ready);
          this.latest.set(x.experiment?.latest ?? 0);
          if (x.experiment) {
            this.show(x.experiment.shown);
          } else {
            const f = emptyForm(
              x.name,
              this.plugins().find((p) => x.env.environments.find((e) => e.name === x.name)?.allowedFaults.includes(p.info.name))?.info
                .name ?? '',
            );
            f.checks = x.ready.templates.length ? [newCheck(x.ready)] : [];
            this.form.set(f);
            this.faultChanged();
            this.before.set(JSON.stringify(this.document()));
          }
          this.restore(id, version);
        },
        error: (e) => {
          const p = asProblem(e);
          this.problem.set(p.status === 404 ? { ...p, detail: 'There is no experiment (or version) with this address.' } : p);
        },
      });
    if (id) {
      this.api
        .runs({ experimentId: id, limit: 10 })
        .subscribe({ next: (l) => id === this.id() && this.history.set(l), error: () => undefined });
    }
  }

  /** Brings back what was not saved when the session ended. A save still notices what others saved meanwhile. */
  private restore(id: string | undefined, version: number): void {
    const d = this.drafts.take(this.session.user()?.name, id, version);
    if (!d) return;
    const loaded = this.form()!.environment;
    this.saved.set(d.saved);
    this.latest.set(d.latest);
    this.form.set(d.form);
    this.targetShown();
    this.buildFields();
    this.before.set(d.before);
    this.touched();
    if (d.form.environment !== loaded) this.loadChecks();
    this.message.set('Your changes from before the sign-in are back. They are not saved yet.');
  }

  private show(e: Experiment): void {
    this.startKey = ''; // another version is another start
    this.saved.set(e);
    this.form.set(toForm(e.document!, this.ready()));
    this.targetShown();
    this.buildFields();
    this.before.set(JSON.stringify(this.document()));
    this.touched();
  }

  protected openVersion(v: number, select: HTMLSelectElement): void {
    const go = this.unsaved()
      ? this.ask.confirm({ title: 'Leave without saving?', text: 'Your changes to this version will be lost.', yes: 'Leave', danger: true })
      : of(true);
    go.subscribe((yes) => {
      if (yes) this.open(v === this.latest() ? 0 : v);
      else select.value = String(this.saved()!.version);
    });
  }

  /**
   * Opens a version of the saved experiment (0: the newest) without asking. The
   * address can still be /new or an older version, when a start failed after a save.
   */
  private open(version: number): void {
    const id = this.saved()!.id;
    if (id === this.id() && version === this.version()) {
      this.load(id, version);
      return;
    }
    this.before.set(JSON.stringify(this.document()));
    this.touched();
    void this.router.navigate(['/experiments', id], { queryParams: { version: version || null } });
  }

  // ---- changing ----

  protected allowed(p: Plugin): boolean {
    return this.environment()?.allowedFaults.includes(p.info.name) ?? p.allowed;
  }

  /** The chosen service, otherPods, or '' while nothing is chosen. */
  protected target(): string {
    if (this.ownTarget()) return otherPods;
    return serviceOf(this.form()!, this.environment()?.services ?? [])?.name ?? '';
  }

  /** Whether the target is shown as labels (and a namespace). */
  protected byLabels(): boolean {
    const kind = this.plugin()?.info.targetKind;
    return kind === 'docker' || (kind === 'kubernetes' && (this.ownTarget() || !this.environment()?.services.length));
  }

  protected targetChanged(name: string): void {
    const s = this.environment()?.services.find((x) => x.name === name);
    this.ownTarget.set(!s);
    if (s) {
      const f = this.form()!;
      f.namespace = s.namespace;
      f.labels = Object.entries(s.selector).map(([key, value]) => ({ key, value }));
    }
    this.touched();
  }

  /** Pods that are no listed service are shown as they are. */
  private targetShown(): void {
    const f = this.form()!;
    const written = !!f.namespace.trim() || f.labels.some((l) => l.key.trim());
    this.ownTarget.set(written && !serviceOf(f, this.environment()?.services ?? []));
  }

  private buildFields(): void {
    const p = this.plugin();
    this.fields.set(
      p?.info.params.length
        ? {
            group: new FormGroup({}),
            fields: [{ fieldGroupClassName: 'fields', fieldGroup: faultFields(p, this.environment(), this.readonly()) }],
          }
        : null,
    );
  }

  protected paramsChanged(params: Record<string, unknown>): void {
    this.form()!.params = params;
    this.touched();
  }

  protected faultChanged(): void {
    const f = this.form()!;
    f.params = {};
    const kind = this.plugin()?.info.targetKind;
    // Containers and pods have nothing in common: a target of the other kind goes.
    if (kind === 'docker' && (f.namespace || !f.labels.some((l) => l.key))) {
      f.namespace = '';
      f.labels = [{ key: composeService, value: '' }];
    }
    if (kind === 'kubernetes' && f.labels.some((l) => l.key === composeService)) {
      f.labels = [{ key: '', value: '' }];
    }
    this.targetShown();
    this.buildFields();
    this.touched();
  }

  protected searchChanged(): void {
    const f = this.form()!;
    if (f.search) {
      f.steps.target ||= this.environment()?.traffic?.targets[0] ?? '';
      // An overload can get bad quickly, so an early stop is there from the start.
      const c = f.checks.find((x) => this.template(x)?.unit === 'ratio' && x.max);
      if (c && !f.stops.length) f.stops.push({ check: c.uid, min: null, max: Math.min(1, c.max! * 10), for: '10s' });
    } else {
      // The environment may have changed meanwhile.
      const p = this.plugin();
      const usable = this.plugins().find((x) => this.allowed(x));
      if (usable && (!p || !this.allowed(p))) {
        f.fault = usable.info.name;
        this.faultChanged();
      }
    }
    this.touched();
  }

  /** "5 steps: 25, 50 … 125 requests per second. At most 5m." */
  protected plan(): string {
    const s = this.form()!.steps;
    const [rates, each] = [stepRates(s), seconds(s.stepFor)];
    if (!rates.length || each === null) return '';
    return `${rates.length} steps: ${rates[0]}, ${rates[1]}${rates.length > 3 ? ' … ' : rates.length > 2 ? ', ' : ''}${rates.length > 2 ? rates.at(-1) : ''} requests per second. Takes at most ${timeText(each * rates.length)}, plus the recovery.`;
  }

  protected environmentChanged(): void {
    const p = this.plugin();
    const usable = this.plugins().find((x) => this.allowed(x));
    if (!this.form()!.search && usable && (!p || !this.allowed(p))) {
      this.form()!.fault = usable.info.name;
      this.faultChanged();
    } else {
      this.targetShown();
      this.buildFields();
    }
    this.loadChecks();
  }

  /** The ready-made checks of the environment on screen; none if they can't be had. */
  private loadChecks(): void {
    const name = this.form()!.environment;
    const use = (t: CheckTemplates) => {
      this.ready.set(t);
      for (const c of this.form()!.checks) {
        const same = t.templates.find((x) => x.id === c.template);
        const service = same?.queries[c.service] ? c.service : t.services.find((s) => same?.queries[s]);
        // A service that is only in the other environment has no data here.
        if (service) useService(c, service, t);
        // Without such a check, the query stays as one of its own.
        else c.template = '';
      }
      this.touched();
    };
    if (!this.environment()) {
      use({ services: [], templates: [] });
      return;
    }
    this.api.checkTemplates(name).subscribe({
      next: (t) => {
        if (this.form()?.environment === name) use(t);
      },
      error: (e) => {
        if (this.form()?.environment !== name) return;
        use({ services: [], templates: [] });
        this.problem.set(asProblem(e));
      },
    });
  }

  protected pick(c: CheckRow, id: string): void {
    useTemplate(c, id, this.ready());
    this.touched();
  }
  protected service(c: CheckRow, s: string): void {
    useService(c, s, this.ready());
    this.touched();
  }
  protected addCheck(): void {
    this.form()!.checks.push(newCheck(this.ready()));
    this.touched();
  }
  protected removeCheck(c: CheckRow): void {
    const f = this.form()!;
    f.stops = f.stops.filter((s) => s.check !== c.uid);
    this.remove(f.checks, c);
  }
  protected addStop(): void {
    const f = this.form()!;
    f.stops.push({ check: f.checks[0]?.uid ?? null, min: null, max: null, for: '10s' });
    this.touched();
  }
  protected remove<T>(list: T[], x: T): void {
    list.splice(list.indexOf(x), 1);
    this.touched();
  }

  // ---- saving and running ----

  private usable(): boolean {
    this.message.set('');
    this.conflict.set(false);
    const p = this.plugin();
    const found = mistakes(this.form()!, p && { ...p, allowed: this.allowed(p) }, this.limits(), this.environment()?.traffic);
    const group = this.fields()?.group;
    if (group?.invalid && !this.form()!.search) {
      group.markAllAsTouched();
      found.unshift('Correct the marked settings of the fault.');
    }
    this.problem.set(found.length ? { status: 0, code: 'FORM', detail: 'Something is missing:', problems: found } : null);
    return !found.length;
  }

  private failed(e: unknown): void {
    this.busy.set(false);
    this.message.set('');
    const p = asProblem(e);
    const words: Record<string, string> = {
      KILL_SWITCH_ACTIVE: 'Everything is stopped right now, so nothing can start.',
      TARGET_BUSY: `Another run uses this target: ${p.detail}`,
    };
    this.problem.set({ ...p, detail: words[p.code] ?? p.detail });
  }

  private store(then: (e: Experiment) => void): void {
    this.busy.set(true);
    this.message.set('Saving…');
    const e = this.saved();
    const what = e ? this.api.updateExperiment(e.id, this.latest(), this.document()) : this.api.createExperiment(this.document());
    what.subscribe({
      next: (x) => {
        this.busy.set(false);
        this.message.set('');
        this.latest.set(x.version);
        this.show(x);
        then(x);
      },
      error: (err) => {
        this.failed(err);
        if (this.problem()?.code === 'CONFLICT') {
          this.conflict.set(true);
          this.problem.update(
            (p) => p && { ...p, detail: 'Someone else saved this experiment while you were editing it. Your changes are still here.' },
          );
        }
      },
    });
  }

  protected save(): void {
    if (this.busy() || !this.unsaved() || !this.usable()) return;
    this.store((e) => {
      const info = `Saved as version ${e.version}`;
      this.message.set(info);
      if (this.id() !== e.id || this.version()) void this.router.navigate(['/experiments', e.id], { replaceUrl: true, info });
    });
  }

  protected saveCopy(): void {
    if (this.busy()) return;
    const mine = this.document();
    const document = { ...mine, metadata: { ...mine.metadata, name: mine.metadata.name + '-copy' } };
    this.busy.set(true);
    this.api.createExperiment(document).subscribe({
      next: (x) => {
        this.busy.set(false);
        this.before.set(JSON.stringify(this.document())); // saved, only under another name
        this.touched();
        void this.router.navigate(['/experiments', x.id]);
      },
      error: (e) => this.failed(e),
    });
  }

  protected reload(): void {
    this.conflict.set(false);
    this.open(0);
  }

  protected dry(): void {
    if (!this.usable()) return;
    const document = this.document();
    this.busy.set(true);
    this.dryRun.set(null);
    this.api.dryRun(document).subscribe({
      next: (r) => {
        this.busy.set(false);
        this.dryRun.set({ id: r.runId, document, templates: this.ready().templates });
      },
      error: (e) => this.failed(e),
    });
  }

  protected start(): void {
    if (!this.usable()) return;
    const document = this.document();
    this.busy.set(true);
    this.api.approvers(document).subscribe({
      next: ({ teams }) => {
        this.busy.set(false);
        this.confirmStart(document.spec.load, teams);
      },
      error: (e) => this.failed(e),
    });
  }

  private confirmStart(load: ExperimentDocument['spec']['load'], teams: string[]): void {
    const asks = teams.length ? ` It waits until ${teamNames(teams)} ${teams.length > 1 ? 'have' : 'has'} approved it.` : '';
    this.ask
      .confirm({
        title: 'Start this experiment?',
        text:
          (this.form()!.search
            ? `This sends real traffic in ${this.form()!.environment}, ${trafficText(load!.params)}, until a health check breaks. The services may give errors to everyone while it does. You can abort it at any time.`
            : `This breaks something for real in ${this.form()!.environment}: ${faultName(this.form()!.fault)}, for ${this.form()!.duration}.${load ? ` It also sends ${trafficText(load.params)}.` : ''} You can abort it at any time.`) +
          asks,
        yes: 'Start',
      })
      .subscribe((yes) => {
        if (!yes) return;
        if (this.unsaved() || !this.saved()) this.store((e) => this.run(e));
        else this.run(this.saved()!);
      });
  }

  private run(e: Experiment): void {
    this.busy.set(true);
    this.message.set('Starting…');
    this.startKey ||= crypto.randomUUID();
    this.api.start(e.id, e.version, this.startKey).subscribe({
      next: (r) => {
        this.startKey = '';
        void this.router.navigate(['/runs', r.runId]);
      },
      error: (err) => {
        // Without a clear answer the run may have started: the next try sends the same key.
        const { status } = asProblem(err);
        if (status >= 400 && status < 500) this.startKey = '';
        this.failed(err);
      },
    });
  }
}
