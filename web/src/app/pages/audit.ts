import { DatePipe } from '@angular/common';
import { Component, inject } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { RouterLink } from '@angular/router';
import { Api } from '../core/api';
import { AuditEntry } from '../core/model';
import { actionName, actions } from '../core/words';
import { History, fileTime } from '../shared/history';

/** Who did what. The server writes it; nobody can change it here. */
@Component({
  selector: 'app-audit',
  imports: [DatePipe, MatButtonModule, MatFormFieldModule, MatInputModule, RouterLink],
  template: `
    <div class="page">
      <div class="head">
        <h1>Audit log</h1>
        <button mat-stroked-button type="button" [disabled]="list.busy() || !list.rows()?.length" (click)="download()">
          Download (CSV)
        </button>
      </div>
      <div class="fields" role="search" aria-label="Audit log">
        <mat-form-field
          ><mat-label>Who</mat-label
          ><input
            #user
            matInput
            type="search"
            maxlength="64"
            [value]="list.filter()['user']"
            (change)="list.set('user', user.value)"
            (search)="list.set('user', user.value)"
        /></mat-form-field>
        <mat-form-field
          ><mat-label>What</mat-label
          ><select #action matNativeControl [value]="list.filter()['action']" (change)="list.set('action', action.value)">
            <option value="">Everything</option>
            @for (a of actions; track a) {
              <option [value]="a" [selected]="a === list.filter()['action']">{{ words(a) }}</option>
            }
          </select></mat-form-field
        >
        <mat-form-field
          ><mat-label>About</mat-label
          ><input
            #about
            matInput
            type="search"
            maxlength="200"
            [value]="list.filter()['about']"
            (change)="list.set('about', about.value)"
            (search)="list.set('about', about.value)"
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
          <table class="stack">
            <thead>
              <tr>
                <th scope="col">When</th>
                <th scope="col">Who</th>
                <th scope="col">What</th>
                <th scope="col">About</th>
                <th scope="col">Details</th>
              </tr>
            </thead>
            <tbody>
              @for (a of rows; track a.seq) {
                <tr>
                  <td data-label="When">{{ a.at | date: 'd MMM y, HH:mm:ss' }}</td>
                  <td data-label="Who">{{ a.user }}</td>
                  <td data-label="What">{{ words(a.action) }}</td>
                  <td data-label="About">
                    @if (link(a); as l) {
                      <a [routerLink]="l">{{ a.object }}</a>
                    } @else {
                      {{ a.object }}
                    }
                  </td>
                  <td data-label="Details">{{ a.detail || '–' }}</td>
                </tr>
              }
            </tbody>
          </table>
        } @else {
          <p class="empty" role="status">{{ list.filtered() ? 'No entry matches.' : 'The log is empty.' }}</p>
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
  styles: 'p { margin: 0; } td { overflow-wrap: anywhere; }',
})
export class Audit {
  private readonly api = inject(Api);
  protected readonly actions = Object.keys(actions);
  protected readonly words = actionName;
  protected readonly list = new History<AuditEntry>(
    ['user', 'action', 'about', 'from', 'to'],
    (q) => this.api.audit(q),
    (a) => String(a.seq),
  );

  protected link(a: AuditEntry): string[] | null {
    if (a.action.startsWith('run.')) return ['/runs', a.object];
    if (a.action.startsWith('experiment.')) return ['/experiments', a.object];
    if (a.action.startsWith('schedule.')) return ['/schedules'];
    return null;
  }

  protected download(): void {
    this.list.download('chaos-audit-log', ['When (your time)', 'Who', 'What', 'About', 'Details'], (a) => [
      fileTime(a.at),
      a.user,
      actionName(a.action),
      a.object,
      a.detail ?? '',
    ]);
  }
}
