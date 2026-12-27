import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { Api, asProblem } from '../core/api';
import { EnvironmentRules } from '../core/model';
import { RulesForm, changed, newHours, ruleMistakes, toForm, toRules } from '../core/safety-rules';
import { dayName, faultName, hoursText, shortDuration, week, zones } from '../core/words';

interface Row extends EnvironmentRules {
  form: RulesForm;
  /** What the last attempt to save said. */
  said?: { bad: boolean; lines: string[] };
}

/** What an administrator makes stricter than the settings file, per environment. */
@Component({
  selector: 'app-safety-rules',
  imports: [DatePipe, FormsModule, MatButtonModule, MatFormFieldModule, MatInputModule],
  host: { '(window:beforeunload)': 'leaving($event)' },
  template: `
    <div class="page">
      <h1>Safety rules</h1>
      <p class="muted intro">
        What an experiment may do at most. The settings file has the outer limits: here you can only make them stricter. New rules count for
        every run that has not started yet. A run that is active goes on.
      </p>
      @if (problem(); as p) {
        <p class="note bad" role="alert">{{ p }}</p>
      }
      @for (r of rows(); track r.environment) {
        <section class="card" [attr.aria-label]="r.environment">
          <h2>{{ r.environment }}</h2>
          <form (ngSubmit)="save(r)">
            <fieldset [disabled]="busy()">
              <div class="fields">
                <mat-form-field
                  ><mat-label>Longest run</mat-label
                  ><input matInput name="longest" [(ngModel)]="r.form.longest" autocomplete="off" /><mat-hint
                    >Such as 45s or 2m. Empty: {{ short(r.file.maxDuration) }}, the most possible</mat-hint
                  ></mat-form-field
                >
                <mat-form-field
                  ><mat-label>Largest share of a service (percent)</mat-label
                  ><input
                    matInput
                    type="number"
                    min="1"
                    [max]="r.file.maxBlastRadiusPercent"
                    name="share"
                    [(ngModel)]="r.form.share"
                  /><mat-hint>Empty: {{ r.file.maxBlastRadiusPercent }} %, the most possible</mat-hint></mat-form-field
                >
                <mat-form-field
                  ><mat-label>Most targets at once</mat-label
                  ><input matInput type="number" min="1" [max]="r.file.maxTargets" name="targets" [(ngModel)]="r.form.targets" /><mat-hint
                    >Empty: {{ r.file.maxTargets }}, the most possible</mat-hint
                  ></mat-form-field
                >
              </div>
              <div role="group" aria-label="Faults">
                <h3>Faults that testers may use</h3>
                <div class="ticks">
                  @for (f of r.form.faults; track f.name) {
                    <label><input type="checkbox" [(ngModel)]="f.on" [ngModelOptions]="alone" /> {{ fault(f.name) }}</label>
                  } @empty {
                    <p class="muted">The settings file allows no fault here.</p>
                  }
                </div>
                @if (r.form.faults.length && !someFault(r)) {
                  <p class="note warn">Nobody can break anything in {{ r.environment }} with these rules.</p>
                }
              </div>
              <div role="group" aria-label="Hours">
                <h3>When experiments may run</h3>
                @if (r.file.windows; as w) {
                  <p class="muted">{{ hours(w) }}. This is in the settings file, so it can't be changed here.</p>
                } @else {
                  <div class="ticks">
                    <label
                      ><input type="checkbox" name="limited" [(ngModel)]="r.form.limited" (ngModelChange)="limit(r)" /> Only at certain
                      hours</label
                    >
                  </div>
                  @if (r.form.limited) {
                    @for (o of r.form.open; track o; let i = $index) {
                      <div class="hours" role="group" [attr.aria-label]="'Time ' + (i + 1)">
                        <div class="ticks">
                          @for (d of week; track d) {
                            <label><input type="checkbox" [(ngModel)]="o.days[d]" [ngModelOptions]="alone" /> {{ day(d) }}</label>
                          }
                        </div>
                        <div class="row">
                          <label>From <input type="time" [(ngModel)]="o.from" [ngModelOptions]="alone" /></label>
                          <label>to <input type="time" [(ngModel)]="o.to" [ngModelOptions]="alone" /></label>
                          @if (o.from && o.to && o.to <= o.from) {
                            <span class="muted small">on the next day</span>
                          }
                          @if (r.form.open.length > 1) {
                            <button mat-button type="button" (click)="r.form.open.splice(i, 1)">Remove</button>
                          }
                        </div>
                      </div>
                    }
                    <div class="row">
                      <label>Time zone <input name="timezone" [(ngModel)]="r.form.timezone" list="zones" autocomplete="off" /></label>
                      <button mat-button type="button" (click)="add(r)">Add another time</button>
                    </div>
                    <p class="muted small">A run must start and end within these hours, including the time to recover.</p>
                  }
                }
              </div>
            </fieldset>
            @if (r.said; as s) {
              <div class="note" [class.bad]="s.bad" [class.ok]="!s.bad" [attr.role]="s.bad ? 'alert' : 'status'">
                @for (l of s.lines; track $index) {
                  <p>{{ l }}</p>
                }
              </div>
            }
            <div class="row">
              <button
                mat-flat-button
                type="submit"
                [disabled]="busy() || !changed(r.form, r)"
                [attr.aria-label]="'Save the rules of ' + r.environment"
              >
                Save
              </button>
              <span class="muted small">{{
                r.version ? 'Last change: ' + r.updatedBy + ', ' + (r.updatedAt | date: 'd MMM y, HH:mm') : 'Never changed'
              }}</span>
            </div>
          </form>
        </section>
      } @empty {
        @if (!problem()) {
          <p class="muted" role="status">Loading…</p>
        }
      }
      <datalist id="zones">
        @for (z of zones; track z) {
          <option [value]="z"></option>
        }
      </datalist>
    </div>
  `,
  styles: `
    p {
      margin: 0;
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
    label {
      display: inline-flex;
      align-items: center;
      gap: 0.4rem;
    }
    .hours {
      border-left: 2px solid var(--line);
      padding-left: 0.75rem;
    }
    input[type='time'],
    input[name='timezone'] {
      font: inherit;
      padding: 0.35rem;
    }
  `,
})
export class SafetyRulesPage {
  private readonly api = inject(Api);
  protected readonly rows = signal<Row[]>([]);
  protected readonly busy = signal(false);
  protected readonly problem = signal('');
  protected readonly week = week;
  protected readonly zones = zones;
  /** A line of a list has no name that stays the same when another line is removed. */
  protected readonly alone = { standalone: true };
  protected readonly short = shortDuration;
  protected readonly fault = faultName;
  protected readonly day = dayName;
  protected readonly hours = hoursText;
  protected readonly changed = changed;

  constructor() {
    this.load();
  }

  unsaved(): boolean {
    return this.rows().some((r) => changed(r.form, r));
  }

  protected leaving(e: BeforeUnloadEvent): void {
    if (this.unsaved()) e.preventDefault();
  }

  /** Reads the rules again; what was typed for the other environments stays. */
  private load(saved?: string, said?: Row['said']): void {
    this.api.rules().subscribe({
      next: (all) => {
        this.busy.set(false);
        this.problem.set('');
        const before = this.rows();
        this.rows.set(
          all.map((e) => {
            const old = before.find((r) => r.environment === e.environment);
            if (e.environment === saved) return { ...e, form: toForm(e), said };
            return old && changed(old.form, old) ? old : { ...e, form: toForm(e) };
          }),
        );
      },
      error: (e) => {
        this.busy.set(false);
        this.problem.set(asProblem(e).detail);
      },
    });
  }

  protected someFault(r: Row): boolean {
    return r.form.faults.some((f) => f.on);
  }

  protected limit(r: Row): void {
    if (r.form.limited && !r.form.open.length) this.add(r);
  }

  protected add(r: Row): void {
    r.form.open.push(newHours());
  }

  protected save(r: Row): void {
    if (this.busy() || !changed(r.form, r)) return;
    const wrong = ruleMistakes(r.form, r.file);
    if (wrong.length) {
      r.said = { bad: true, lines: wrong };
      return;
    }
    r.said = undefined;
    this.busy.set(true);
    this.api.setRules(r.environment, toRules(r.form), r.version).subscribe({
      next: () => this.load(r.environment, { bad: false, lines: ['Saved. The rules count for every run that has not started yet.'] }),
      error: (e) => {
        const p = asProblem(e);
        if (p.code === 'CONFLICT') {
          const text = `Someone else changed the rules of ${r.environment} meanwhile. Look at the new ones before you change them.`;
          this.load(r.environment, { bad: true, lines: [text] });
          return;
        }
        this.busy.set(false);
        r.said = { bad: true, lines: [p.detail] };
      },
    });
  }
}
