import { DatePipe } from '@angular/common';
import { Component, ElementRef, Injector, afterNextRender, computed, inject, signal, viewChild } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { RouterLink } from '@angular/router';
import { Api, asProblem } from '../core/api';
import { Schedule } from '../core/model';
import { ScheduleForm, scheduleMistakes, toForm, toInput, whenText } from '../core/schedule';
import { Session } from '../core/session';
import { dayName, faultName, week, zones } from '../core/words';
import { Ask } from '../shared/ask';
import { poll } from '../shared/poll';

/** Experiments that start by themselves. */
@Component({
  selector: 'app-schedules',
  imports: [DatePipe, FormsModule, MatButtonModule, MatFormFieldModule, MatInputModule, RouterLink],
  host: { '(window:beforeunload)': 'leaving($event)' },
  template: `
    <div class="page">
      <div class="head">
        <h1>Schedules</h1>
        @if (session.canRun() && !form()) {
          <button mat-flat-button type="button" (click)="open()">New schedule</button>
        }
      </div>
      <p class="muted">
        A schedule starts a saved experiment by itself, with the same checks as a start by hand. It runs in the name of the person who saved
        the schedule last.
      </p>
      @if (message(); as m) {
        <p class="note" [class.bad]="m.bad" [class.ok]="!m.bad" [attr.role]="m.bad ? 'alert' : 'status'">{{ m.text }}</p>
      }
      @if (list.error(); as e) {
        <p class="note bad" role="alert">{{ e }}</p>
      }
      @if (form(); as f) {
        <section class="card" #card aria-label="Schedule">
          <h2>{{ f.id ? 'Change the schedule' : 'New schedule' }}</h2>
          <form (ngSubmit)="save(f)">
            <fieldset [disabled]="busy()">
              <mat-form-field
                ><mat-label>Name</mat-label><input matInput name="name" [(ngModel)]="f.name" maxlength="100" autocomplete="off" /><mat-hint
                  >Such as "Orders every Monday"</mat-hint
                ></mat-form-field
              >
              <div role="group" aria-label="Experiments">
                <h3>What it starts</h3>
                <p class="muted small">Choose one experiment. With several, one of them is picked at random each time.</p>
                @if ((experiments.data()?.length ?? 0) > 8) {
                  <mat-form-field
                    ><mat-label>Search</mat-label
                    ><input
                      matInput
                      type="search"
                      name="search"
                      [ngModel]="search()"
                      (ngModelChange)="search.set($event)"
                      (keydown.enter)="$event.preventDefault()"
                  /></mat-form-field>
                }
                <div class="choices">
                  @for (e of found(); track e.id) {
                    <label
                      ><input type="checkbox" [checked]="f.experiments.includes(e.id)" (change)="choose(f, e.id)" />
                      <span
                        >{{ e.name }} <span class="muted small">{{ fault(e.fault) }} in {{ e.environment }}</span></span
                      ></label
                    >
                  } @empty {
                    <p class="muted">
                      {{
                        experiments.error() ||
                          (!experiments.data() ? 'Loading…' : search() ? 'No experiment matches.' : 'Save an experiment first.')
                      }}
                    </p>
                  }
                </div>
                @if (f.experiments.length > 1) {
                  <p class="small">{{ f.experiments.length }} chosen: one of them each time.</p>
                }
              </div>
              <div role="group" aria-label="Days">
                <h3>When</h3>
                <div class="ticks">
                  @for (d of week; track d) {
                    <label><input type="checkbox" [(ngModel)]="f.days[d]" [ngModelOptions]="alone" /> {{ day(d) }}</label>
                  }
                </div>
              </div>
              <div class="row">
                <label>{{ f.surprise ? 'Between' : 'At' }} <input type="time" name="from" [(ngModel)]="f.from" /></label>
                @if (f.surprise) {
                  <label>and <input type="time" name="to" [(ngModel)]="f.to" /></label>
                }
                <label>Time zone <input name="timezone" [(ngModel)]="f.timezone" list="zones" autocomplete="off" /></label>
              </div>
              <div class="ticks">
                <label
                  ><input type="checkbox" name="surprise" [(ngModel)]="f.surprise" /> Surprise: at a random moment of a time span</label
                >
                <label><input type="checkbox" name="on" [(ngModel)]="f.on" /> Switched on</label>
              </div>
            </fieldset>
            @if (wrong().length) {
              <div class="note bad" role="alert">
                @for (l of wrong(); track $index) {
                  <p>{{ l }}</p>
                }
              </div>
            }
            <div class="row">
              <button mat-flat-button type="submit" [disabled]="busy()">Save</button>
              <button mat-button type="button" [disabled]="busy()" (click)="close()">Cancel</button>
            </div>
          </form>
          <datalist id="zones">
            @for (z of zones; track z) {
              <option [value]="z"></option>
            }
          </datalist>
        </section>
      }
      @if (list.data(); as all) {
        @if (all.length) {
          <table class="stack">
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Starts</th>
                <th scope="col">When</th>
                <th scope="col">Next (your time)</th>
                <th scope="col">Last time</th>
                @if (session.canRun()) {
                  <th scope="col">Actions</th>
                }
              </tr>
            </thead>
            <tbody>
              @for (s of all; track s.id) {
                <tr>
                  <td data-label="Name">
                    <div>
                      {{ s.name }}
                      <div class="muted small">by {{ s.savedBy }}</div>
                    </div>
                  </td>
                  <td data-label="Starts">
                    <div>
                      {{ s.plan.experiments.length > 1 ? 'One of ' : '' }}
                      @for (id of s.plan.experiments; track id; let last = $last) {
                        <a [routerLink]="['/experiments', id]">{{ names().get(id) ?? id }}</a>{{ last ? '' : ', ' }}
                      }
                    </div>
                  </td>
                  <td data-label="When">{{ when(s.plan) }}</td>
                  <td data-label="Next">
                    @if (s.nextFrom === s.nextTo) {
                      {{ (s.nextFrom | date: 'EEE d MMM, HH:mm') ?? 'Switched off' }}
                    } @else {
                      {{ s.nextFrom | date: 'EEE d MMM, HH:mm' }} to {{ s.nextTo | date: 'HH:mm' }}
                    }
                  </td>
                  <td data-label="Last time">
                    <div>
                      @if (s.last; as l) {
                        {{ l.at | date: 'd MMM, HH:mm' }}:
                        @if (l.runId) {
                          <a [routerLink]="['/runs', l.runId]">see the run</a>
                        } @else {
                          <span class="skipped">did not start: {{ l.note }}</span>
                        }
                      } @else {
                        –
                      }
                    </div>
                  </td>
                  @if (session.canRun()) {
                    <td data-label="Actions">
                      <div>
                        <button mat-button type="button" [disabled]="busy()" (click)="open(s)" [attr.aria-label]="'Change ' + s.name">
                          Change
                        </button>
                        <button
                          mat-button
                          type="button"
                          [disabled]="busy()"
                          (click)="turn(s)"
                          [attr.aria-label]="(s.on ? 'Switch off ' : 'Switch on ') + s.name"
                        >
                          {{ s.on ? 'Switch off' : 'Switch on' }}
                        </button>
                        <button mat-button type="button" [disabled]="busy()" (click)="remove(s)" [attr.aria-label]="'Delete ' + s.name">
                          Delete
                        </button>
                      </div>
                    </td>
                  }
                </tr>
              }
            </tbody>
          </table>
        } @else if (!form()) {
          <p class="empty">Nothing starts by itself yet.</p>
        }
      } @else if (!list.error()) {
        <p class="muted" role="status">Loading…</p>
      }
    </div>
  `,
  styles: `
    p {
      margin: 0;
    }
    td {
      overflow-wrap: anywhere;
    }
    form,
    fieldset,
    [role='group'] {
      display: grid;
      gap: 0.75rem;
    }
    form,
    fieldset {
      gap: 1.25rem;
    }
    .ticks {
      display: flex;
      flex-wrap: wrap;
      gap: 0.25rem 1.25rem;
    }
    .choices {
      display: grid;
      gap: 0.35rem;
      max-height: 16rem;
      overflow-y: auto;
    }
    label {
      display: inline-flex;
      align-items: center;
      gap: 0.4rem;
    }
    .skipped {
      color: var(--warn);
    }
    input[type='time'],
    input[name='timezone'] {
      font: inherit;
      padding: 0.35rem;
    }
  `,
})
export class Schedules {
  private readonly api = inject(Api);
  private readonly ask = inject(Ask);
  private readonly injector = inject(Injector);
  private readonly card = viewChild<ElementRef<HTMLElement>>('card');
  protected readonly session = inject(Session);
  protected readonly list = poll(() => this.api.schedules(), 10_000);
  protected readonly experiments = poll(() => this.api.experiments(), 60_000);
  protected readonly names = computed(() => new Map(this.experiments.data()?.map((e) => [e.id, e.name])));
  protected readonly search = signal('');
  /** What matches the search, and what is chosen already: that must not be hidden. */
  protected readonly found = computed(() => {
    const text = this.search().trim().toLowerCase();
    return (this.experiments.data() ?? []).filter(
      (e) => !text || e.name.toLowerCase().includes(text) || this.form()?.experiments.includes(e.id),
    );
  });
  protected readonly form = signal<ScheduleForm | null>(null);
  /** How the form was when it was opened. */
  private before = '';
  protected readonly wrong = signal<string[]>([]);
  protected readonly message = signal<{ bad: boolean; text: string } | null>(null);
  protected readonly busy = signal(false);
  protected readonly week = week;
  protected readonly zones = zones;
  protected readonly alone = { standalone: true };
  protected readonly day = dayName;
  protected readonly fault = faultName;
  protected readonly when = whenText;

  unsaved(): boolean {
    const f = this.form();
    return f !== null && JSON.stringify(f) !== this.before;
  }

  protected leaving(e: BeforeUnloadEvent): void {
    if (this.unsaved()) e.preventDefault();
  }

  protected open(s?: Schedule): void {
    this.leave(() => {
      this.message.set(null);
      this.edit(s);
    });
  }

  protected close(): void {
    this.leave(() => this.form.set(null));
  }

  /** Asks first if there are changes that were not saved. */
  private leave(then: () => void): void {
    if (!this.unsaved()) return then();
    this.ask
      .confirm({ title: 'Close without saving?', text: 'Your changes to the schedule will be lost.', yes: 'Close', danger: true })
      .subscribe((yes) => yes && then());
  }

  private edit(s?: Schedule): void {
    const f = toForm(s);
    this.before = JSON.stringify(f);
    this.wrong.set([]);
    this.search.set('');
    this.form.set(f);
    afterNextRender(() => this.card()?.nativeElement.scrollIntoView({ block: 'nearest' }), { injector: this.injector });
  }

  protected choose(f: ScheduleForm, id: string): void {
    f.experiments = f.experiments.includes(id) ? f.experiments.filter((x) => x !== id) : [...f.experiments, id];
  }

  protected save(f: ScheduleForm): void {
    if (this.busy()) return;
    this.wrong.set(scheduleMistakes(f));
    if (this.wrong().length) return;
    this.busy.set(true);
    this.message.set(null);
    this.api.saveSchedule(f.id, toInput(f)).subscribe({
      next: () => {
        this.form.set(null);
        this.done(f.on ? 'Saved. It starts by itself from now on.' : 'Saved. It is switched off.');
      },
      error: (e) => {
        const p = asProblem(e);
        this.busy.set(false);
        if (p.code !== 'CONFLICT') {
          this.wrong.set([p.detail, ...p.problems]);
          return;
        }
        this.wrong.set(['Someone else changed this schedule meanwhile. Close the form, look at the new version, and change that one.']);
        this.list.refresh();
      },
    });
  }

  protected turn(s: Schedule): void {
    this.busy.set(true);
    this.message.set(null);
    this.api.saveSchedule(s.id, { ...toInput(toForm(s)), on: !s.on }).subscribe({
      next: () => this.done(s.on ? `${s.name} is switched off.` : `${s.name} is switched on. It starts in your name from now on.`),
      error: (e) => this.failed(e),
    });
  }

  protected remove(s: Schedule): void {
    this.ask
      .confirm({
        title: `Delete ${s.name}?`,
        text: 'It starts nothing any more. The experiments and their results stay.',
        yes: 'Delete',
        danger: true,
      })
      .subscribe((yes) => {
        if (!yes) return;
        this.busy.set(true);
        this.message.set(null);
        this.api.deleteSchedule(s.id).subscribe({
          next: () => {
            if (this.form()?.id === s.id) this.form.set(null);
            this.done(`${s.name} is deleted.`);
          },
          error: (e) => this.failed(e),
        });
      });
  }

  private done(text: string): void {
    this.busy.set(false);
    this.message.set({ bad: false, text });
    this.list.refresh();
  }

  private failed(e: unknown): void {
    const p = asProblem(e);
    this.busy.set(false);
    this.message.set({
      bad: true,
      text: p.code === 'CONFLICT' ? 'Someone else changed this schedule meanwhile. Look at it again.' : p.detail,
    });
    this.list.refresh();
  }
}
