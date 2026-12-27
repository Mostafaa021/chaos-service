import { Component, computed, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { Observable } from 'rxjs';
import { Api, asProblem } from '../core/api';
import { OwnedService, Teams, User } from '../core/model';

/** Teams, who is in them, and the services they own. */
@Component({
  selector: 'app-teams',
  imports: [FormsModule, MatButtonModule, MatFormFieldModule, MatInputModule],
  template: `
    <div class="page">
      <h1>Teams</h1>
      @if (message(); as m) {
        <p class="note" [class.bad]="m.bad" [class.ok]="!m.bad" [attr.role]="m.bad ? 'alert' : 'status'">{{ m.text }}</p>
      }
      @if (data(); as d) {
        <section class="card">
          <h2>Teams</h2>
          <p class="muted">
            A service can belong to a team. When someone from outside the team starts an experiment on it, an engineer of the team must
            approve it first. Services without a team can be tested by every engineer.
          </p>
          @if (teams().length) {
            <table class="stack">
              <thead>
                <tr>
                  <th scope="col">Team</th>
                  <th scope="col">Members</th>
                  <th scope="col">Services</th>
                  <th scope="col">Actions</th>
                </tr>
              </thead>
              <tbody>
                @for (t of teams(); track t.name) {
                  <tr>
                    <td data-label="Team">{{ t.name }}</td>
                    <td data-label="Members">{{ t.members.join(', ') || 'Nobody' }}</td>
                    <td data-label="Services">{{ t.services.join(', ') || 'None' }}</td>
                    <td data-label="Actions">
                      <button
                        mat-button
                        type="button"
                        [disabled]="busy() || t.members.length > 0 || t.services.length > 0"
                        [title]="t.members.length || t.services.length ? 'Only a team without members and services can be deleted' : ''"
                        (click)="remove(t.name)"
                        [attr.aria-label]="'Delete team ' + t.name"
                      >
                        Delete
                      </button>
                    </td>
                  </tr>
                  @if (t.services.length && !t.canApprove) {
                    <tr>
                      <td colspan="4">
                        <p class="note warn">Nobody in {{ t.name }} can approve: it needs an engineer. Until then only an admin can.</p>
                      </td>
                    </tr>
                  }
                }
              </tbody>
            </table>
          }
          <form class="row" (ngSubmit)="add()">
            <mat-form-field
              ><mat-label>New team</mat-label><input matInput name="team" [(ngModel)]="name" maxlength="64" autocomplete="off"
            /></mat-form-field>
            <button mat-flat-button type="submit" [disabled]="busy() || !name.trim()">Add team</button>
          </form>
        </section>
        @if (teams().length) {
          <section class="card">
            <h2>Members</h2>
            <table class="stack">
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Role</th>
                  <th scope="col">Team</th>
                </tr>
              </thead>
              <tbody>
                @for (u of d.users; track u.name) {
                  <tr>
                    <td data-label="Name">{{ u.name }}{{ u.disabled ? ' (disabled)' : '' }}</td>
                    <td data-label="Role">{{ u.role }}</td>
                    <td data-label="Team">
                      <select #team (change)="join(u, team)" [disabled]="busy()" [attr.aria-label]="'Team of ' + u.name">
                        <option value="" [selected]="!u.team">No team</option>
                        @for (t of d.teams; track t) {
                          <option [value]="t" [selected]="t === u.team">{{ t }}</option>
                        }
                      </select>
                    </td>
                  </tr>
                }
              </tbody>
            </table>
          </section>
          <section class="card">
            <h2>Services</h2>
            <table class="stack">
              <thead>
                <tr>
                  <th scope="col">Environment</th>
                  <th scope="col">Service</th>
                  <th scope="col">Belongs to</th>
                </tr>
              </thead>
              <tbody>
                @for (s of d.services; track s.environment + '/' + s.service) {
                  <tr>
                    <td data-label="Environment">{{ s.environment }}</td>
                    <td data-label="Service">{{ s.service }}{{ s.known ? '' : ' (no longer in the settings)' }}</td>
                    <td data-label="Belongs to">
                      <select
                        #owner
                        (change)="own(s, owner)"
                        [disabled]="busy()"
                        [attr.aria-label]="'Owner of ' + s.service + ' in ' + s.environment"
                      >
                        <option value="" [selected]="!s.team">Nobody</option>
                        @for (t of s.known ? d.teams : [s.team]; track t) {
                          <option [value]="t" [selected]="t === s.team">{{ t }}</option>
                        }
                      </select>
                    </td>
                  </tr>
                }
              </tbody>
            </table>
          </section>
        }
      } @else if (!message()) {
        <p class="muted" role="status">Loading…</p>
      }
    </div>
  `,
  styles: 'select { font: inherit; padding: .3rem; } p { margin: 0 0 .75rem; } p.note { margin: 0; } form { margin-top: 1rem; }',
})
export class TeamsPage {
  private readonly api = inject(Api);
  protected readonly data = signal<Teams | null>(null);
  protected readonly busy = signal(false);
  protected readonly message = signal<{ text: string; bad: boolean } | null>(null);
  protected name = '';

  protected readonly teams = computed(() => {
    const d = this.data();
    return (d?.teams ?? []).map((name) => {
      const members = d!.users.filter((u) => u.team === name);
      return {
        name,
        members: members.map((u) => u.name),
        services: d!.services.filter((s) => s.team === name).map((s) => `${s.service} (${s.environment})`),
        canApprove: members.some((u) => !u.disabled && (u.role === 'engineer' || u.role === 'admin')),
      };
    });
  });

  constructor() {
    this.load();
  }

  private load(): void {
    this.api.teams().subscribe({
      next: (d) => this.data.set(d),
      error: (e) => this.message.set({ text: asProblem(e).detail, bad: true }),
    });
  }

  private act(what: Observable<unknown>, done: string, failed?: () => void): void {
    this.busy.set(true);
    this.message.set(null);
    what.subscribe({
      next: () => {
        this.busy.set(false);
        this.message.set({ text: done, bad: false });
        this.load();
      },
      error: (e) => {
        this.busy.set(false);
        const p = asProblem(e);
        this.message.set({ text: p.detail, bad: true });
        failed?.();
        this.load();
      },
    });
  }

  protected add(): void {
    const name = this.name.trim();
    if (!name || this.busy()) return;
    this.name = '';
    this.act(this.api.createTeam(name), `Team ${name} was added.`, () => (this.name = name));
  }

  protected remove(name: string): void {
    this.act(this.api.deleteTeam(name), `Team ${name} was deleted.`);
  }

  protected join(u: User, select: HTMLSelectElement): void {
    const team = select.value;
    this.act(
      this.api.setTeam(u.name, team),
      team ? `${u.name} is now in ${team}.` : `${u.name} is in no team now.`,
      () => (select.value = u.team),
    );
  }

  protected own(s: OwnedService, select: HTMLSelectElement): void {
    const team = select.value;
    this.act(
      this.api.setOwner(s.environment, s.service, s.team, team),
      team ? `${s.service} in ${s.environment} belongs to ${team} now.` : `${s.service} in ${s.environment} belongs to nobody now.`,
      () => (select.value = s.team),
    );
  }
}
