import { Injectable, inject, signal } from '@angular/core';
import { MatSnackBar } from '@angular/material/snack-bar';
import { Observable, defer, filter, tap } from 'rxjs';
import { Api, asProblem } from '../core/api';
import { KillSwitch } from '../core/model';
import { Ask } from './ask';

/** "Stop everything". The frame polls it; the button and the banner use it. */
@Injectable({ providedIn: 'root' })
export class StopEverything {
  private readonly api = inject(Api);
  private readonly ask = inject(Ask);
  private readonly snack = inject(MatSnackBar);
  readonly state = signal<KillSwitch>({ on: false });
  /** Goes up with every change made here. */
  private changes = 0;

  /** Asks the server. An answer from before a change made here is out of date and ignored. */
  load(): Observable<KillSwitch> {
    return defer(() => {
      const asked = this.changes;
      return this.api.killSwitch().pipe(
        filter(() => asked === this.changes),
        tap((k) => this.state.set(k)),
      );
    });
  }

  private changed(k: KillSwitch): void {
    this.changes++;
    this.state.set(k);
  }

  press(): void {
    this.ask
      .reason({
        title: 'Stop everything?',
        text: 'Every running experiment is stopped and its fault undone. Waiting runs are cancelled. Nobody can start a run until an admin allows it again.',
        yes: 'Stop everything',
        danger: true,
        reason: 'required',
      })
      .subscribe((reason) => {
        if (reason) {
          this.api.stopEverything(reason).subscribe({ next: (k) => this.changed(k), error: (e) => this.fail(e) });
        }
      });
  }

  reset(): void {
    this.ask
      .confirm({
        title: 'Allow runs again?',
        text: 'People can start experiments again. Make sure the reason for the stop is solved.',
        yes: 'Allow runs',
      })
      .subscribe((yes) => {
        if (yes) {
          this.api.resetKillSwitch().subscribe({ next: () => this.changed({ on: false }), error: (e) => this.fail(e) });
        }
      });
  }

  private fail(e: unknown): void {
    const p = asProblem(e);
    const text = p.code === 'CONFLICT' ? 'Not yet: a run is still being rolled back. Try again in a moment.' : p.detail;
    this.snack.open(text, 'Close', { duration: 10_000 });
  }
}
