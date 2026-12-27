import { Component, computed, inject } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { EMPTY, catchError } from 'rxjs';
import { Api } from '../core/api';
import { Run } from '../core/model';
import { faultName, results, startedBy, statusOf } from '../core/words';
import { History, fileTime } from '../shared/history';
import { RunsTable } from '../shared/runs-table';

/** Every run that has ended, also old ones. */
@Component({
  selector: 'app-results',
  imports: [MatButtonModule, MatFormFieldModule, MatInputModule, RunsTable],
  template: `
    <div class="page">
      <div class="head">
        <h1>Results</h1>
        <button mat-stroked-button type="button" [disabled]="list.busy() || !list.rows()?.length" (click)="download()">
          Download (CSV)
        </button>
      </div>
      <div class="fields" role="search" aria-label="Results">
        <mat-form-field
          ><mat-label>Experiment</mat-label
          ><input
            #name
            matInput
            type="search"
            maxlength="200"
            [value]="list.filter()['name']"
            (change)="list.set('name', name.value)"
            (search)="list.set('name', name.value)"
        /></mat-form-field>
        <mat-form-field
          ><mat-label>Result</mat-label
          ><select #status matNativeControl [value]="list.filter()['status']" (change)="list.set('status', status.value)">
            <option value="">All</option>
            @for (r of words; track r.status) {
              <option [value]="r.status" [selected]="r.status === list.filter()['status']">{{ r.text }}</option>
            }
          </select></mat-form-field
        >
        <mat-form-field
          ><mat-label>Environment</mat-label
          ><select #env matNativeControl [value]="list.filter()['environment']" (change)="list.set('environment', env.value)">
            <option value="">All</option>
            @for (e of environments(); track e) {
              <option [value]="e" [selected]="e === list.filter()['environment']">{{ e }}</option>
            }
          </select></mat-form-field
        >
        <mat-form-field
          ><mat-label>Started by</mat-label
          ><input
            #by
            matInput
            type="search"
            maxlength="64"
            [value]="list.filter()['by']"
            (change)="list.set('by', by.value)"
            (search)="list.set('by', by.value)"
        /></mat-form-field>
        <mat-form-field
          ><mat-label>From</mat-label
          ><input #from matInput type="date" [value]="list.filter()['from']" (change)="list.set('from', from.value)"
        /></mat-form-field>
        <mat-form-field
          ><mat-label>To</mat-label><input #to matInput type="date" [value]="list.filter()['to']" (change)="list.set('to', to.value)"
        /></mat-form-field>
      </div>
      @if (list.message()) {
        <p class="note bad" role="alert">{{ list.message() }}</p>
      }
      @if (list.rows(); as rows) {
        @if (rows.length) {
          <app-runs-table [runs]="rows" />
        } @else {
          <p class="empty" role="status">{{ list.filtered() ? 'No result matches.' : 'There are no results yet.' }}</p>
        }
        <div class="row">
          @if (list.more()) {
            <button mat-stroked-button type="button" [disabled]="list.busy()" (click)="list.older()">Show older</button>
          }
          @if (list.filtered()) {
            <button mat-button type="button" (click)="list.clear()">Show all</button>
          }
        </div>
      } @else if (!list.message()) {
        <p class="muted" role="status">Loading…</p>
      }
    </div>
  `,
  styles: 'p { margin: 0; }',
})
export class Results {
  private readonly api = inject(Api);
  protected readonly words = results;
  protected readonly list = new History<Run>(
    ['name', 'status', 'environment', 'by', 'from', 'to'],
    (q) => this.api.runs({ state: 'finished', ...q }),
    (r) => r.runId,
  );
  private readonly settings = toSignal(this.api.environments().pipe(catchError(() => EMPTY)));
  /** Also the one in the address: old results can be of an environment that no longer exists. */
  protected readonly environments = computed(() => [
    ...new Set([...(this.settings()?.environments.map((e) => e.name) ?? []), this.list.filter()['environment']].filter(Boolean)),
  ]);

  protected download(): void {
    this.list.download(
      'chaos-results',
      ['Experiment', 'Result', 'Reason', 'Environment', 'Fault', 'Started by', 'Requested (your time)', 'Ended (your time)', 'Run'],
      (r) => [
        r.name,
        statusOf(r).text,
        r.reason ?? '',
        r.environment,
        faultName(r.fault),
        startedBy(r),
        fileTime(r.createdAt),
        fileTime(r.finishedAt),
        r.runId,
      ],
    );
  }
}
