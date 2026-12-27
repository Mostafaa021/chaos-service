import { provideHttpClient, withInterceptors } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { Api, asProblem } from './api';
import { Role } from './model';
import { Session, adminOnly, safeNext, sessionEnded, signedIn } from './session';

@Component({ template: '' })
class Blank {}

describe('Session', () => {
  let http: HttpTestingController;
  let router: Router;
  let session: Session;
  const as = (role: Role) => session.user.set({ name: 'x', role, team: '', disabled: false, createdAt: '' });

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(withInterceptors([sessionEnded])),
        provideHttpClientTesting(),
        provideRouter([
          { path: 'login', component: Blank },
          { path: 'users', component: Blank, canActivate: [signedIn, adminOnly] },
          { path: '**', component: Blank, canActivate: [signedIn] },
        ]),
      ],
    });
    http = TestBed.inject(HttpTestingController);
    router = TestBed.inject(Router);
    session = TestBed.inject(Session);
  });

  it('knows what each role may do', () => {
    expect([session.canRun(), session.isAdmin()]).toEqual([false, false]);
    as('viewer');
    expect([session.canRun(), session.isAdmin()]).toEqual([false, false]);
    as('engineer');
    expect([session.canRun(), session.isAdmin()]).toEqual([true, false]);
    as('admin');
    expect([session.canRun(), session.isAdmin()]).toEqual([true, true]);
  });

  it('asks for a sign-in and remembers where the person was going', async () => {
    const going = router.navigateByUrl('/runs/7?x=1');
    const asked = await vi.waitFor(() => http.expectOne('/api/me'));
    asked.flush({ code: 'NOT_SIGNED_IN' }, { status: 401, statusText: '' });
    await going;
    expect(router.parseUrl(router.url).queryParams).toEqual({ next: '/runs/7?x=1' });
  });

  it('goes to the sign-in page when the session ends, but not when a password is wrong', async () => {
    as('admin');
    await router.navigateByUrl('/runs/7');
    const api = TestBed.inject(Api);
    api.changePassword('a', 'b').subscribe({ error: () => undefined });
    http.expectOne('/api/me/password').flush({ code: 'BAD_LOGIN' }, { status: 422, statusText: '' });
    expect(session.user()).not.toBeNull();
    api.runs().subscribe({ error: () => undefined });
    http.expectOne('/api/runs').flush({ code: 'NOT_SIGNED_IN' }, { status: 401, statusText: '' });
    await vi.waitFor(() => expect(router.url).toBe('/login?next=%2Fruns%2F7'));
    expect(session.user()).toBeNull();
  });

  it('keeps everyone but admins off the users page', async () => {
    as('engineer');
    await router.navigateByUrl('/users');
    expect(router.url).toBe('/');
  });

  it('never leads to another site after the sign-in', () => {
    expect(safeNext('/runs/7')).toBe('/runs/7');
    for (const bad of [undefined, '', '//evil.example', '/\\evil.example', 'https://evil.example', '/login?next=/']) {
      expect(safeNext(bad)).toBe('/');
    }
  });

  it('explains a server that does not answer', () => {
    const said: string[] = [];
    TestBed.inject(Api)
      .me()
      .subscribe({ error: (e) => said.push(asProblem(e).code, asProblem(e).detail) });
    http.expectOne('/api/me').flush('<html>', { status: 502, statusText: '' });
    expect(said).toEqual(['UNREACHABLE', expect.stringContaining("can't be reached")]);
  });
});
