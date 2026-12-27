import { Component, inject, input, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { Router } from '@angular/router';
import { Api, asProblem } from '../core/api';
import { Session, safeNext } from '../core/session';

@Component({
  selector: 'app-login',
  imports: [FormsModule, MatButtonModule, MatFormFieldModule, MatInputModule],
  template: `
    <main class="page narrow">
      <h1>Sign in to Chaos</h1>
      @if (changed()) {
        <p class="note ok" role="status">Your password was changed. Sign in with the new one.</p>
      }
      <form (ngSubmit)="signIn()">
        <mat-form-field
          ><mat-label>Name</mat-label><input matInput name="name" [(ngModel)]="name" autocomplete="username" autocapitalize="none" required
        /></mat-form-field>
        <mat-form-field
          ><mat-label>Password</mat-label
          ><input matInput type="password" name="password" [(ngModel)]="password" autocomplete="current-password" required
        /></mat-form-field>
        @if (error()) {
          <p class="note bad" role="alert">{{ error() }}</p>
        }
        <button mat-flat-button type="submit" [disabled]="busy() || !name || !password">Sign in</button>
      </form>
      <p class="muted small">No account, or forgot the password? Ask an admin.</p>
    </main>
  `,
  styles: 'form { display: grid; gap: .75rem; } .page { padding-top: 12vh; } p { margin: 0; }',
})
export class Login {
  private readonly api = inject(Api);
  private readonly session = inject(Session);
  private readonly router = inject(Router);
  readonly next = input<string>();
  readonly changed = input<string>();
  protected name = '';
  protected password = '';
  protected readonly busy = signal(false);
  protected readonly error = signal('');

  constructor() {
    // Signing out happens here, after the page was left: an editor may still ask to stay.
    // As info, not state: the browser history would repeat a state on Back.
    if (this.router.currentNavigation()?.extras.info === 'signOut') {
      this.busy.set(true);
      this.api.logout().subscribe({
        next: () => this.signedOut(),
        error: (e) => {
          if (asProblem(e).status === 401) return this.signedOut();
          this.busy.set(false);
          this.error.set('Signing out failed: you are still signed in on this computer. ' + asProblem(e).detail);
        },
      });
    }
  }

  private signedOut(): void {
    this.session.user.set(null);
    this.busy.set(false);
  }

  protected signIn(): void {
    if (this.busy()) return;
    this.busy.set(true);
    this.error.set('');
    this.api.login(this.name.trim(), this.password).subscribe({
      next: (u) => {
        this.session.user.set(u);
        void this.router.navigateByUrl(safeNext(this.next()));
      },
      error: (e) => {
        const p = asProblem(e);
        const known: Record<string, string> = {
          BAD_LOGIN: 'The name or the password is wrong.',
          TOO_MANY_ATTEMPTS: 'Too many wrong tries for this name. Wait a minute, then try again.',
        };
        this.error.set(known[p.code] ?? p.detail);
        this.busy.set(false);
      },
    });
  }
}
