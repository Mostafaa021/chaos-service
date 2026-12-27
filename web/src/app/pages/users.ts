import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { Observable, tap } from 'rxjs';
import { Api, asProblem } from '../core/api';
import { Role, User } from '../core/model';
import { Session } from '../core/session';
import { Ask } from '../shared/ask';

@Component({
  selector: 'app-users',
  imports: [DatePipe, FormsModule, MatButtonModule, MatFormFieldModule, MatInputModule],
  template: `
    <div class="page">
      <h1>Users</h1>
      @if (message(); as m) {
        <p class="note" [class.bad]="m.bad" [class.ok]="!m.bad" [attr.role]="m.bad ? 'alert' : 'status'">{{ m.text }}</p>
      }
      @if (fresh(); as f) {
        <section class="card">
          <h2>The new token of {{ f.name }}</h2>
          <p>Copy it now: it is never shown again. Save it as a secret in the pipeline, which gives it to chaosctl as CHAOS_TOKEN.</p>
          <div class="row">
            <input #box class="token" readonly [value]="f.token" [attr.aria-label]="'Token of ' + f.name" (focus)="box.select()" />
            <button mat-flat-button type="button" (click)="copy(f.token, box)">Copy</button>
            <button mat-button type="button" (click)="fresh.set(null)">Done</button>
            <span class="muted" role="status">{{ copied() }}</span>
          </div>
        </section>
      }
      <section class="card">
        <table class="stack">
          <thead>
            <tr>
              <th scope="col">Name</th>
              <th scope="col">Role</th>
              <th scope="col">Access</th>
              <th scope="col">Since</th>
              <th scope="col">Actions</th>
            </tr>
          </thead>
          <tbody>
            @for (u of users(); track u.name) {
              <tr>
                <td data-label="Name">{{ u.name }}{{ me(u) ? ' (you)' : '' }}</td>
                <td data-label="Role">
                  @if (u.role === 'pipeline') {
                    pipeline
                  } @else {
                    <select #role (change)="setRole(u, role)" [disabled]="busy() || me(u)" [attr.aria-label]="'Role of ' + u.name">
                      @for (r of people; track r) {
                        <option [value]="r" [selected]="r === u.role">{{ r }}</option>
                      }
                    </select>
                  }
                </td>
                <td data-label="Access">
                  @if (u.disabled) {
                    Disabled
                  } @else if (u.role !== 'pipeline') {
                    Can sign in
                  } @else if (u.tokenUntil) {
                    Token until {{ u.tokenUntil | date: 'd MMM y' }}
                  } @else {
                    No token
                  }
                </td>
                <td data-label="Since">{{ u.createdAt | date: 'd MMM y' }}</td>
                <td data-label="Actions">
                  <span class="row">
                    @if (!me(u)) {
                      <button
                        mat-button
                        type="button"
                        [disabled]="busy()"
                        (click)="setDisabled(u)"
                        [attr.aria-label]="(u.disabled ? 'Enable ' : 'Disable ') + u.name"
                      >
                        {{ u.disabled ? 'Enable' : 'Disable' }}
                      </button>
                      @if (u.role !== 'pipeline') {
                        <button
                          mat-button
                          type="button"
                          [disabled]="busy()"
                          (click)="open(u.name)"
                          [attr.aria-label]="'New password for ' + u.name"
                        >
                          New password
                        </button>
                      } @else if (!u.disabled) {
                        <button
                          mat-button
                          type="button"
                          [disabled]="busy()"
                          (click)="open(u.name)"
                          [attr.aria-label]="'New token for ' + u.name"
                        >
                          New token
                        </button>
                      }
                    }
                  </span>
                </td>
              </tr>
              @if (opened() === u.name && u.role === 'pipeline') {
                <tr>
                  <td colspan="5" data-label="New token">
                    <form class="row" (ngSubmit)="newToken(u)">
                      <mat-form-field>
                        <mat-label>The token works for</mat-label>
                        <select matNativeControl name="days" [(ngModel)]="days">
                          <option [ngValue]="90">90 days</option>
                          <option [ngValue]="365">1 year</option>
                        </select>
                      </mat-form-field>
                      <button mat-flat-button type="submit" [disabled]="busy()">Create token</button>
                      <button mat-button type="button" (click)="opened.set(null)">Cancel</button>
                      @if (u.tokenUntil) {
                        <span class="muted">The token that {{ u.name }} has now stops working at once.</span>
                      }
                    </form>
                  </td>
                </tr>
              } @else if (opened() === u.name) {
                <tr>
                  <td colspan="5" data-label="New password">
                    <form class="row" (ngSubmit)="setPassword(u)">
                      <mat-form-field
                        ><mat-label>New password for {{ u.name }}</mat-label
                        ><input matInput type="password" name="reset" [(ngModel)]="resetPassword" autocomplete="new-password" /><mat-hint
                          >12 to 72 characters</mat-hint
                        ></mat-form-field
                      >
                      <button mat-flat-button type="submit" [disabled]="busy() || !resetPassword">Set</button>
                      <button mat-button type="button" (click)="opened.set(null)">Cancel</button>
                    </form>
                  </td>
                </tr>
              }
            }
          </tbody>
        </table>
      </section>
      <section class="card">
        <h2>Add a user</h2>
        <form (ngSubmit)="add()">
          <div class="fields">
            <mat-form-field
              ><mat-label>Name</mat-label><input matInput name="name" [(ngModel)]="name" autocomplete="off" autocapitalize="none"
            /></mat-form-field>
            <mat-form-field>
              <mat-label>Role</mat-label>
              <select matNativeControl name="role" [(ngModel)]="role">
                @for (r of roles; track r) {
                  <option [value]="r">{{ r }}</option>
                }
              </select>
            </mat-form-field>
            @if (role !== 'pipeline') {
              <mat-form-field
                ><mat-label>First password</mat-label
                ><input matInput type="password" name="password" [(ngModel)]="password" autocomplete="new-password" /><mat-hint
                  >12 to 72 characters</mat-hint
                ></mat-form-field
              >
            }
          </div>
          <p class="muted small">
            A viewer can look and stop everything. An engineer can also create and start experiments. An admin can also manage users and
            allow runs again after a stop. A pipeline is not a person but a machine such as Jenkins: it can only start saved experiments,
            and watch and end its own runs. It has a token instead of a password.
          </p>
          <button mat-flat-button type="submit" [disabled]="busy() || !name.trim() || (role !== 'pipeline' && !password)">Add user</button>
        </form>
      </section>
    </div>
  `,
  styles:
    'select:not([matNativeControl]) { font: inherit; padding: .3rem; } .token { flex: 1 1 24rem; min-width: 0; font-family: monospace; padding: .5rem; } p { margin: 0 0 .75rem; } .fields { margin-bottom: .75rem; }',
})
export class Users {
  private readonly api = inject(Api);
  private readonly ask = inject(Ask);
  private readonly session = inject(Session);
  protected readonly people: Role[] = ['viewer', 'engineer', 'admin'];
  protected readonly roles: Role[] = [...this.people, 'pipeline'];
  protected readonly users = signal<User[]>([]);
  protected readonly busy = signal(false);
  protected readonly message = signal<{ text: string; bad: boolean } | null>(null);
  /** The user whose new password or token is being asked for. */
  protected readonly opened = signal<string | null>(null);
  protected resetPassword = '';
  protected days = 90;
  /** The only time that the token is on screen. */
  protected readonly fresh = signal<{ name: string; token: string } | null>(null);
  protected readonly copied = signal('');
  protected name = '';
  protected role: Role = 'viewer';
  protected password = '';

  constructor() {
    this.load();
  }

  protected me(u: User): boolean {
    return u.name === this.session.user()?.name;
  }

  protected open(name: string): void {
    this.opened.set(name);
    this.resetPassword = '';
    this.days = 90;
  }

  private load(): void {
    this.api
      .users()
      .subscribe({ next: (l) => this.users.set(l), error: (e) => this.message.set({ text: asProblem(e).detail, bad: true }) });
  }

  private act(what: Observable<unknown>, done: string, then?: () => void, failed?: () => void): void {
    this.busy.set(true);
    this.message.set(null);
    what.subscribe({
      next: () => {
        this.busy.set(false);
        this.message.set({ text: done, bad: false });
        then?.();
        this.load();
      },
      error: (e) => {
        this.busy.set(false);
        this.message.set({ text: asProblem(e).detail, bad: true });
        failed?.();
        this.load();
      },
    });
  }

  protected setRole(u: User, select: HTMLSelectElement): void {
    const role = select.value as Role;
    this.act(this.api.changeUser(u.name, { role }), `${u.name} is now ${role}.`, undefined, () => (select.value = u.role));
  }

  protected setDisabled(u: User): void {
    const machine = u.role === 'pipeline';
    if (u.disabled) {
      const done = machine ? `${u.name} is enabled. Create a new token for it.` : `${u.name} can sign in again.`;
      this.act(this.api.changeUser(u.name, { disabled: false }), done, () => machine && this.open(u.name));
      return;
    }
    this.ask
      .confirm({
        title: `Disable ${u.name}?`,
        text: machine
          ? 'Its token stops working at once. A run that it started goes on and ends as planned.'
          : 'They are signed out at once and can no longer sign in. Their experiments and runs stay.',
        yes: 'Disable',
        danger: true,
      })
      .subscribe((yes) => yes && this.act(this.api.changeUser(u.name, { disabled: true }), `${u.name} is disabled.`));
  }

  protected setPassword(u: User): void {
    this.act(
      this.api.changeUser(u.name, { password: this.resetPassword }),
      `${u.name} has a new password and is signed out everywhere.`,
      () => {
        this.opened.set(null);
        this.resetPassword = '';
      },
    );
  }

  protected newToken(u: User): void {
    const made = this.api.newToken(u.name, this.days).pipe(
      tap((t) => {
        this.copied.set('');
        this.fresh.set({ name: u.name, token: t.token });
      }),
    );
    this.act(made, `${u.name} has a new token.`, () => this.opened.set(null));
  }

  /** Browsers only copy for pages on https or on this computer. */
  protected copy(token: string, box: HTMLInputElement): void {
    const byHand = () => {
      box.focus();
      this.copied.set('Press Ctrl+C to copy it.');
    };
    if (!navigator.clipboard) {
      byHand();
      return;
    }
    navigator.clipboard.writeText(token).then(() => this.copied.set('Copied.'), byHand);
  }

  protected add(): void {
    const name = this.name.trim();
    const machine = this.role === 'pipeline';
    const done = machine ? `${name} was added. Create its token now.` : `${name} was added.`;
    this.act(this.api.createUser(name, this.role, machine ? '' : this.password), done, () => {
      if (machine) {
        this.open(name);
      }
      this.name = this.password = '';
      this.role = 'viewer';
    });
  }
}
