import { DatePipe } from '@angular/common';
import { Component, computed, effect, inject } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { MatDialog } from '@angular/material/dialog';
import { Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { Api } from './core/api';
import { Session } from './core/session';
import { StopEverything } from './shared/kill-switch';
import { poll } from './shared/poll';

/** What every page has: navigation, "Stop everything" and the banner while it is on. */
@Component({
  selector: 'app-frame',
  imports: [DatePipe, MatButtonModule, RouterLink, RouterLinkActive, RouterOutlet],
  template: `
    <a class="skip" href="#content" (click)="skip($event)">Skip to content</a>
    <header>
      <div class="bar">
        <a class="brand" routerLink="/">Chaos</a>
        <nav aria-label="Main">
          <a routerLink="/" routerLinkActive="on" ariaCurrentWhenActive="page" [routerLinkActiveOptions]="{ exact: true }">Dashboard</a>
          <a routerLink="/experiments" routerLinkActive="on" ariaCurrentWhenActive="page">Experiments</a>
          <a routerLink="/schedules" routerLinkActive="on" ariaCurrentWhenActive="page">Schedules</a>
          <a routerLink="/results" routerLinkActive="on" ariaCurrentWhenActive="page">Results</a>
          <a routerLink="/attention" routerLinkActive="on" ariaCurrentWhenActive="page"
            >Needs attention{{ attention.data()?.length ? ' (' + attention.data()?.length + ')' : '' }}</a
          >
          <a routerLink="/approvals" routerLinkActive="on" ariaCurrentWhenActive="page">Approvals{{ mine() ? ' (' + mine() + ')' : '' }}</a>
          <a routerLink="/audit" routerLinkActive="on" ariaCurrentWhenActive="page">Audit log</a>
          @if (session.isAdmin()) {
            <a routerLink="/users" routerLinkActive="on" ariaCurrentWhenActive="page">Users</a>
            <a routerLink="/teams" routerLinkActive="on" ariaCurrentWhenActive="page">Teams</a>
            <a routerLink="/traffic-limits" routerLinkActive="on" ariaCurrentWhenActive="page">Traffic limits</a>
            <a routerLink="/safety-rules" routerLinkActive="on" ariaCurrentWhenActive="page">Safety rules</a>
          }
        </nav>
        <div class="me">
          <a routerLink="/account" [title]="'Role: ' + session.user()?.role">{{ session.user()?.name }}</a>
          <button mat-button type="button" (click)="signOut()">Sign out</button>
          @if (!stop.state().on) {
            <button mat-flat-button class="danger" type="button" (click)="stop.press()">Stop everything</button>
          }
        </div>
      </div>
      @if (stop.state(); as k) {
        @if (k.on) {
          <div class="stopped" role="alert">
            <span><strong>Everything is stopped.</strong> {{ k.by }}, {{ k.at | date: 'd MMM, HH:mm' }}: {{ k.reason }}</span>
            @if (session.isAdmin()) {
              <button mat-stroked-button type="button" (click)="stop.reset()">Allow runs again</button>
            } @else {
              <span>Only an admin can allow runs again.</span>
            }
          </div>
        }
      }
      @if (kill.error()) {
        <div class="offline" role="status">{{ kill.error() }} What you see may be out of date.</div>
      }
    </header>
    <main id="content" tabindex="-1"><router-outlet /></main>
  `,
  styles: `
    header {
      position: sticky;
      top: 0;
      z-index: 5;
      background: var(--mat-sys-surface-container);
      border-bottom: 1px solid var(--line);
    }
    .bar {
      max-width: 1100px;
      margin: 0 auto;
      padding: 0.5rem 1rem;
      display: flex;
      flex-wrap: wrap;
      gap: 0.25rem 1.25rem;
      align-items: center;
    }
    .brand {
      font-weight: 700;
      font-size: 1.1rem;
      text-decoration: none;
    }
    nav {
      display: flex;
      flex-wrap: wrap;
      gap: 0 1.1rem;
      margin-right: auto;
    }
    nav a {
      padding: 0.4rem 0;
      text-decoration: none;
      color: var(--mat-sys-on-surface-variant);
      border-bottom: 2px solid transparent;
    }
    nav a.on {
      color: var(--mat-sys-on-surface);
      border-color: var(--mat-sys-primary);
      font-weight: 600;
    }
    .me {
      display: flex;
      flex-wrap: wrap;
      gap: 0.5rem;
      align-items: center;
    }
    .stopped,
    .offline {
      padding: 0.6rem 1rem;
      display: flex;
      flex-wrap: wrap;
      gap: 0.5rem 1rem;
      align-items: center;
      justify-content: center;
    }
    .stopped {
      background: #b3261e;
      color: #fff;
      overflow-wrap: anywhere;
    }
    .stopped button {
      --mat-button-outlined-label-text-color: #fff;
      --mat-button-outlined-outline-color: #fff;
    }
    .offline {
      background: var(--mat-sys-surface-container-highest);
    }
    .skip {
      position: absolute;
      left: -999px;
    }
    .skip:focus {
      left: 1rem;
      top: 0.5rem;
      z-index: 10;
      background: var(--mat-sys-surface);
      padding: 0.5rem;
    }
    @media (max-width: 640px) {
      header {
        position: static;
      }
    }
    main:focus {
      outline: none;
    }
  `,
})
export class Frame {
  private readonly api = inject(Api);
  private readonly router = inject(Router);
  private readonly dialog = inject(MatDialog);
  protected readonly session = inject(Session);
  protected readonly stop = inject(StopEverything);
  protected readonly kill = poll(() => this.stop.load(), 5000);
  protected readonly attention = poll(() => this.api.runs({ state: 'attention' }), 15_000);

  private readonly waiting = poll(() => this.api.runs({ state: 'approval' }), 15_000);
  /** How many runs wait for an answer of the person signed in. */
  protected readonly mine = computed(() => this.waiting.data()?.filter((r) => r.mayAnswer?.length).length ?? 0);

  constructor() {
    // The session can end while a dialog is open; it must not stay on the sign-in page.
    effect(() => {
      if (!this.session.user()) this.dialog.closeAll();
    });
  }

  protected skip(e: Event): void {
    e.preventDefault(); // "#content" would resolve against <base href>, not this page
    document.getElementById('content')?.focus();
  }

  protected signOut(): void {
    void this.router.navigate(['/login'], { info: 'signOut' });
  }
}
