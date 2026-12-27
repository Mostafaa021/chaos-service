import { DatePipe } from '@angular/common';
import { Component, inject, input, output, signal } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { Api, asProblem } from '../core/api';
import { Run } from '../core/model';
import { faultName, teamName } from '../core/words';
import { Ask } from './ask';

/** Which teams were asked about a run and what they said, with the buttons for whoever may answer. */
@Component({
  selector: 'app-approval',
  imports: [DatePipe, MatButtonModule],
  template: `
    @if (error()) {
      <p class="note bad" role="alert">{{ error() }}</p>
    }
    <ul>
      @for (a of run().approvals; track a.team) {
        <li class="row">
          <span>
            {{ upper(name(a.team)) }}:
            @if (a.by) {
              {{ a.approved ? 'approved by' : 'declined by' }} {{ a.by }}, {{ a.at | date: 'd MMM, HH:mm'
              }}{{ a.reason ? ': ' + a.reason : '' }}
            } @else {
              {{ run().state === 'WaitingApproval' ? 'no answer yet' : 'was not needed any more' }}
            }
          </span>
          @if (run().state === 'WaitingApproval' && run().mayAnswer?.includes(a.team)) {
            <button
              mat-flat-button
              type="button"
              [disabled]="busy()"
              (click)="answer(a.team, true)"
              [attr.aria-label]="'Approve for ' + name(a.team)"
            >
              Approve
            </button>
            <button
              mat-stroked-button
              type="button"
              [disabled]="busy()"
              (click)="answer(a.team, false)"
              [attr.aria-label]="'Decline for ' + name(a.team)"
            >
              Decline
            </button>
          }
        </li>
      }
    </ul>
  `,
  styles: 'ul { list-style: none; margin: 0; padding: 0; display: grid; gap: .5rem; } p { margin: 0 0 .5rem; }',
})
export class ApprovalBox {
  private readonly api = inject(Api);
  private readonly ask = inject(Ask);
  readonly run = input.required<Run>();
  readonly answered = output<void>();
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly name = teamName;

  protected upper(s: string): string {
    return s.charAt(0).toUpperCase() + s.slice(1);
  }

  protected answer(team: string, approved: boolean): void {
    const r = this.run();
    this.ask
      .reason(
        approved
          ? {
              title: 'Approve this run?',
              text: `${r.name}: ${faultName(r.fault)} in ${r.environment}, started by ${r.requestedBy}. It breaks something for real, as soon as it is its turn.`,
              yes: 'Approve',
              reason: 'optional',
            }
          : {
              title: 'Decline this run?',
              text: `${r.requestedBy} sees your reason. The run ends without breaking anything.`,
              yes: 'Decline',
              danger: true,
              reason: 'required',
            },
      )
      .subscribe((reason) => {
        if (reason === undefined) return;
        this.busy.set(true);
        this.error.set('');
        this.api.answer(r.runId, team, approved, reason).subscribe({
          next: () => {
            this.busy.set(false);
            this.answered.emit();
          },
          error: (e) => {
            this.busy.set(false);
            this.error.set(asProblem(e).detail);
            this.answered.emit(); // someone else may have answered
          },
        });
      });
  }
}
