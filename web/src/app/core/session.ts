import { HttpInterceptorFn } from '@angular/common/http';
import { Injectable, computed, inject, signal } from '@angular/core';
import { CanActivateFn, Router } from '@angular/router';
import { catchError, map, of, tap, throwError } from 'rxjs';
import { Api, asProblem } from './api';
import { Role, User } from './model';

const rank: Record<Role, number> = { pipeline: 0, viewer: 1, engineer: 2, admin: 3 };

/**
 * Who is signed in. The cookie itself is invisible to scripts, so the server is
 * asked once per page load. Roles only hide buttons: the server decides.
 */
@Injectable({ providedIn: 'root' })
export class Session {
  private readonly api = inject(Api);
  readonly user = signal<User | null>(null);
  readonly canRun = computed(() => this.atLeast('engineer'));
  readonly isAdmin = computed(() => this.atLeast('admin'));

  private atLeast(role: Role): boolean {
    const u = this.user();
    return u !== null && rank[u.role] >= rank[role];
  }

  load() {
    return this.api.me().pipe(
      tap((u) => this.user.set(u)),
      map(() => true),
    );
  }
}

/** Sends people without a session to the sign-in page and back afterwards. */
export const signedIn: CanActivateFn = (_route, state) => {
  const session = inject(Session);
  const router = inject(Router);
  if (session.user()) {
    return true;
  }
  const signIn = router.createUrlTree(['/login'], { queryParams: { next: state.url } });
  return session.load().pipe(catchError(() => of(signIn)));
};

export const adminOnly: CanActivateFn = () => inject(Session).isAdmin() || inject(Router).createUrlTree(['/']);

/** A session that ended (12 hours, or the account was disabled) leads to the sign-in page. */
export const sessionEnded: HttpInterceptorFn = (req, next) => {
  const router = inject(Router);
  const session = inject(Session);
  return next(req).pipe(
    catchError((e: unknown) => {
      if (asProblem(e).code === 'NOT_SIGNED_IN' && session.user()) {
        session.user.set(null);
        void router.navigate(['/login'], { queryParams: { next: router.url } });
      }
      return throwError(() => e);
    }),
  );
};

/** Only paths of this app: a link from elsewhere must not redirect after sign-in. */
export function safeNext(next: string | undefined): string {
  return next && /^\/(?![/\\])/.test(next) && !next.startsWith('/login') ? next : '/';
}
