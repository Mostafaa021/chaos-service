import { Component, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { Router } from '@angular/router';
import { Api, asProblem } from '../core/api';
import { Session } from '../core/session';

@Component({
  selector: 'app-account',
  imports: [FormsModule, MatButtonModule, MatFormFieldModule, MatInputModule],
  template: `
    <div class="page narrow">
      <h1>Change your password</h1>
      <p class="muted">You are {{ session.user()?.name }}, role {{ session.user()?.role }}. Afterwards you sign in again everywhere.</p>
      <form (ngSubmit)="save()">
        <input
          class="hidden"
          type="text"
          name="username"
          autocomplete="username"
          [value]="session.user()?.name"
          readonly
          tabindex="-1"
          aria-hidden="true"
        />
        <mat-form-field
          ><mat-label>Current password</mat-label
          ><input matInput type="password" name="current" [(ngModel)]="current" autocomplete="current-password" required
        /></mat-form-field>
        <mat-form-field
          ><mat-label>New password</mat-label
          ><input matInput type="password" name="next" [(ngModel)]="next" autocomplete="new-password" required /><mat-hint
            >12 to 72 characters</mat-hint
          ></mat-form-field
        >
        <mat-form-field
          ><mat-label>New password again</mat-label
          ><input matInput type="password" name="again" [(ngModel)]="again" autocomplete="new-password" required
        /></mat-form-field>
        @if (error()) {
          <p class="note bad" role="alert">{{ error() }}</p>
        }
        <button mat-flat-button type="submit" [disabled]="busy() || !current || !next || !again">Change password</button>
      </form>
    </div>
  `,
  styles: 'form { display: grid; gap: .75rem; } p { margin: 0; } .hidden { display: none; }',
})
export class Account {
  private readonly api = inject(Api);
  private readonly router = inject(Router);
  protected readonly session = inject(Session);
  protected current = '';
  protected next = '';
  protected again = '';
  protected readonly busy = signal(false);
  protected readonly error = signal('');

  protected save(): void {
    if (this.busy()) return;
    if (this.next !== this.again) {
      this.error.set('The two new passwords are different.');
      return;
    }
    this.busy.set(true);
    this.error.set('');
    this.api.changePassword(this.current, this.next).subscribe({
      next: () => {
        this.session.user.set(null);
        void this.router.navigate(['/login'], { queryParams: { changed: 1 } });
      },
      error: (e) => {
        this.error.set(asProblem(e).detail);
        this.busy.set(false);
      },
    });
  }
}
