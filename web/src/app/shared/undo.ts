import { Component, inject, input, output, signal } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { Api, asProblem } from '../core/api';
import { Run } from '../core/model';
import { Session } from '../core/session';

/** What to do about a run whose fault may still be active. */
@Component({
  selector: 'app-undo',
  imports: [MatButtonModule],
  template: `
    <div class="note bad">
      <p><strong>The fault may still be active.</strong> {{ run().reason }}</p>
      <p>No other run can use this target until this is solved.</p>
    </div>
    <ol>
      <li>Repair what stopped the rollback, for example a service that is not reachable.</li>
      @if (run().manualSteps?.length) {
        <li>
          Or undo the fault by hand:
          @for (s of run().manualSteps; track $index) {
            <pre>{{ s }}</pre>
          }
        </li>
      }
      <li>Then choose <strong>Retry rollback</strong>. It also closes a run that you repaired by hand.</li>
    </ol>
    @if (error()) {
      <p class="note bad" role="alert">{{ error() }}</p>
    }
    @if (session.canRun()) {
      <button mat-flat-button type="button" [disabled]="busy()" (click)="retry()">Retry rollback</button>
    } @else {
      <p class="muted">An engineer or an admin can retry the rollback.</p>
    }
  `,
  styles:
    'pre { background: var(--mat-sys-surface-container); padding: .5rem .75rem; border-radius: 6px; margin: .35rem 0; } li { margin: .35rem 0; }',
})
export class Undo {
  private readonly api = inject(Api);
  protected readonly session = inject(Session);
  readonly run = input.required<Run>();
  readonly retried = output<Run>();
  protected readonly busy = signal(false);
  protected readonly error = signal('');

  protected retry(): void {
    this.busy.set(true);
    this.error.set('');
    this.api.retryRollback(this.run().runId).subscribe({
      next: (r) => {
        this.busy.set(false);
        this.retried.emit(r);
      },
      error: (e) => {
        this.busy.set(false);
        this.error.set(
          asProblem(e).code === 'CONFLICT' ? 'A rollback is already on its way, or this was solved meanwhile.' : asProblem(e).detail,
        );
      },
    });
  }
}
