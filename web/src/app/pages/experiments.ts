import { DatePipe } from '@angular/common';
import { Component, computed, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { Router, RouterLink } from '@angular/router';
import { Observable } from 'rxjs';
import { Api, Problem, asProblem } from '../core/api';
import { Experiment } from '../core/model';
import { Session } from '../core/session';
import { faultName } from '../core/words';

@Component({
  selector: 'app-experiments',
  imports: [DatePipe, FormsModule, MatButtonModule, MatFormFieldModule, MatInputModule, RouterLink],
  template: `
    <div class="page">
      <div class="head">
        <h1>{{ archived() ? 'Archived experiments' : 'Experiments' }}</h1>
        @if (session.canRun()) {
          <input #file type="file" accept=".yaml,.yml" hidden (change)="importFile(file)" aria-label="YAML file" />
          <button mat-stroked-button type="button" [disabled]="busy()" (click)="file.click()">Import YAML</button>
          <a mat-flat-button routerLink="/experiments/new">New experiment</a>
        }
      </div>
      <div class="row">
        <mat-form-field class="search"
          ><mat-label>Search by name, team or fault</mat-label
          ><input matInput type="search" [ngModel]="search()" (ngModelChange)="search.set($event)"
        /></mat-form-field>
        <button mat-button type="button" (click)="show(!archived())">{{ archived() ? 'Show active' : 'Show archived' }}</button>
      </div>
      @if (error(); as p) {
        <div class="note bad" role="alert">
          <p>{{ p.detail }}</p>
          @if (p.problems.length) {
            <ul>
              @for (x of p.problems; track $index) {
                <li>{{ x }}</li>
              }
            </ul>
          }
        </div>
      }
      @if (list(); as all) {
        @if (found().length) {
          <table class="stack">
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Team</th>
                <th scope="col">Fault</th>
                <th scope="col">Last change</th>
                <th scope="col">Actions</th>
              </tr>
            </thead>
            <tbody>
              @for (e of found(); track e.id) {
                <tr>
                  <td data-label="Name">
                    <a [routerLink]="['/experiments', e.id]">{{ e.name }}</a>
                  </td>
                  <td data-label="Team">{{ e.team || '–' }}</td>
                  <td data-label="Fault">{{ fault(e.fault) }}</td>
                  <td data-label="Last change">{{ e.updatedAt | date: 'd MMM y, HH:mm' }}, {{ e.updatedBy }}</td>
                  <td data-label="Actions">
                    <span class="row">
                      <a mat-button [href]="api.exportUrl(e.id)" download [attr.aria-label]="'Export ' + e.name">Export</a>
                      @if (session.canRun()) {
                        @if (!archived()) {
                          <button mat-button type="button" [disabled]="busy()" (click)="clone(e)" [attr.aria-label]="'Copy ' + e.name">
                            Copy
                          </button>
                        }
                        <button
                          mat-button
                          type="button"
                          [disabled]="busy()"
                          (click)="archive(e)"
                          [attr.aria-label]="(archived() ? 'Restore ' : 'Archive ') + e.name"
                        >
                          {{ archived() ? 'Restore' : 'Archive' }}
                        </button>
                      }
                    </span>
                  </td>
                </tr>
              }
            </tbody>
          </table>
        } @else if (all.length) {
          <p class="empty">No experiment matches “{{ search() }}”.</p>
        } @else {
          <p class="empty">{{ archived() ? 'Nothing is archived.' : 'There are no experiments yet.' }}</p>
        }
      } @else if (!error()) {
        <p class="muted" role="status">Loading…</p>
      }
    </div>
  `,
  styles: '.search { flex: 1 1 16rem; max-width: 28rem; } p { margin: 0; }',
})
export class Experiments {
  private readonly router = inject(Router);
  protected readonly api = inject(Api);
  protected readonly session = inject(Session);
  protected readonly fault = faultName;
  protected readonly archived = signal(false);
  protected readonly search = signal('');
  protected readonly busy = signal(false);
  protected readonly error = signal<Problem | null>(null);
  protected readonly list = signal<Experiment[] | null>(null);
  protected readonly found = computed(() => {
    const words = this.search().toLowerCase().split(/\s+/).filter(Boolean);
    return (this.list() ?? []).filter((e) => {
      const text = `${e.name} ${e.team} ${e.fault} ${faultName(e.fault)}`.toLowerCase();
      return words.every((w) => text.includes(w));
    });
  });

  constructor() {
    this.load();
  }

  protected show(archived: boolean): void {
    this.archived.set(archived);
    this.list.set(null);
    this.load();
  }

  private load(): void {
    const archived = this.archived();
    this.api.experiments(archived).subscribe({
      next: (l) => {
        if (archived !== this.archived()) return; // a late answer to the other list
        this.error.set(null);
        this.list.set(l);
      },
      error: (e) => this.error.set(asProblem(e)),
    });
  }

  private act<T>(what: Observable<T>, then: (v: T) => void): void {
    this.busy.set(true);
    this.error.set(null);
    what.subscribe({
      next: (v) => {
        this.busy.set(false);
        then(v);
      },
      error: (e) => {
        this.busy.set(false);
        this.error.set(asProblem(e));
      },
    });
  }

  protected clone(e: Experiment): void {
    this.act(this.api.cloneExperiment(e.id), (n) => void this.router.navigate(['/experiments', n.id]));
  }

  protected archive(e: Experiment): void {
    this.act(this.api.archiveExperiment(e.id, !this.archived()), () => this.load());
  }

  protected async importFile(input: HTMLInputElement): Promise<void> {
    const file = input.files?.[0];
    if (!file) return;
    const text = await file.text();
    input.value = ''; // the same file can be chosen again after a correction
    this.act(this.api.importExperiment(text), (n) => void this.router.navigate(['/experiments', n.id]));
  }
}
