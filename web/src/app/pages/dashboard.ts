import { Component, computed, inject } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { RouterLink } from '@angular/router';
import { forkJoin } from 'rxjs';
import { Api } from '../core/api';
import { Session } from '../core/session';
import { windowsText } from '../core/words';
import { poll } from '../shared/poll';
import { RunsTable } from '../shared/runs-table';

@Component({
  selector: 'app-dashboard',
  imports: [MatButtonModule, RouterLink, RunsTable],
  template: `
    <div class="page">
      <div class="head">
        <h1>Dashboard</h1>
        @if (session.canRun()) {
          <a mat-flat-button routerLink="/experiments/new">New experiment</a>
        }
      </div>
      @if (all.error(); as e) {
        <p class="note bad" role="alert">{{ e }}</p>
      }
      @if (all.data(); as d) {
        @if (d.attention.length) {
          <p class="note bad">
            <strong>{{ d.attention.length === 1 ? 'A run needs' : d.attention.length + ' runs need' }} attention:</strong> a fault may still
            be active. <a routerLink="/attention">See what to do</a>
          </p>
        }
        @for (env of d.environments.environments; track env.name) {
          @if (!env.agentConnected) {
            <p class="note warn">
              <strong>No agent is connected for {{ env.name }}.</strong> Runs and dry runs wait until one is.
            </p>
          }
          @if (env.windows && !env.windows.openNow) {
            <p class="note">{{ hours(env) }}</p>
          }
        }
        <section class="card">
          <h2>Now</h2>
          @if (d.active.length) {
            <app-runs-table [runs]="d.active" />
          } @else {
            <p class="empty">Nothing is running or waiting.</p>
          }
        </section>
        <section class="card">
          <h2>Recent results</h2>
          @if (done().length) {
            <app-runs-table [runs]="done()" />
            <p class="all"><a routerLink="/results">All results</a></p>
          } @else {
            <p class="empty">No results yet. <a routerLink="/experiments">Choose an experiment</a> to start one.</p>
          }
        </section>
      } @else if (!all.error()) {
        <p class="muted" role="status">Loading…</p>
      }
    </div>
  `,
  styles: 'p { margin: 0; } p.all { margin-top: .75rem; }',
})
export class Dashboard {
  private readonly api = inject(Api);
  protected readonly session = inject(Session);
  protected readonly hours = windowsText;
  protected readonly all = poll(
    () =>
      forkJoin({
        active: this.api.runs({ state: 'unfinished' }),
        recent: this.api.runs({ limit: 20 }),
        attention: this.api.runs({ state: 'attention' }),
        environments: this.api.environments(),
      }),
    4000,
  );
  protected readonly done = computed(() => this.all.data()?.recent.filter((r) => r.state === 'Done') ?? []);
}
