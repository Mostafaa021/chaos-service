import { Routes } from '@angular/router';
import { adminOnly, signedIn } from './core/session';
import { keepChanges } from './shared/keep-changes';

export const routes: Routes = [
  { path: 'login', title: 'Sign in · Chaos', loadComponent: () => import('./pages/login').then((m) => m.Login) },
  {
    path: '',
    canActivate: [signedIn],
    loadComponent: () => import('./frame').then((m) => m.Frame),
    children: [
      {
        path: '',
        pathMatch: 'full',
        title: 'Dashboard · Chaos',
        loadComponent: () => import('./pages/dashboard').then((m) => m.Dashboard),
      },
      { path: 'experiments', title: 'Experiments · Chaos', loadComponent: () => import('./pages/experiments').then((m) => m.Experiments) },
      {
        path: 'experiments/new',
        title: 'New experiment · Chaos',
        canDeactivate: [keepChanges],
        loadComponent: () => import('./pages/editor').then((m) => m.Editor),
      },
      {
        path: 'experiments/:id',
        title: 'Experiment · Chaos',
        canDeactivate: [keepChanges],
        loadComponent: () => import('./pages/editor').then((m) => m.Editor),
      },
      {
        path: 'schedules',
        title: 'Schedules · Chaos',
        canDeactivate: [keepChanges],
        loadComponent: () => import('./pages/schedules').then((m) => m.Schedules),
      },
      { path: 'results', title: 'Results · Chaos', loadComponent: () => import('./pages/results').then((m) => m.Results) },
      { path: 'runs/:id', title: 'Run · Chaos', loadComponent: () => import('./pages/run').then((m) => m.RunPage) },
      { path: 'attention', title: 'Needs attention · Chaos', loadComponent: () => import('./pages/attention').then((m) => m.Attention) },
      { path: 'approvals', title: 'Approvals · Chaos', loadComponent: () => import('./pages/approvals').then((m) => m.Approvals) },
      { path: 'account', title: 'Password · Chaos', loadComponent: () => import('./pages/account').then((m) => m.Account) },
      {
        path: 'users',
        title: 'Users · Chaos',
        canActivate: [adminOnly],
        loadComponent: () => import('./pages/users').then((m) => m.Users),
      },
      {
        path: 'teams',
        title: 'Teams · Chaos',
        canActivate: [adminOnly],
        loadComponent: () => import('./pages/teams').then((m) => m.TeamsPage),
      },
      {
        path: 'traffic-limits',
        title: 'Traffic limits · Chaos',
        canActivate: [adminOnly],
        loadComponent: () => import('./pages/traffic-limits').then((m) => m.TrafficLimits),
      },
      {
        path: 'safety-rules',
        title: 'Safety rules · Chaos',
        canActivate: [adminOnly],
        canDeactivate: [keepChanges],
        loadComponent: () => import('./pages/safety-rules').then((m) => m.SafetyRulesPage),
      },
      { path: 'audit', title: 'Audit log · Chaos', loadComponent: () => import('./pages/audit').then((m) => m.Audit) },
      { path: '**', title: 'Not found · Chaos', loadComponent: () => import('./pages/not-found').then((m) => m.NotFound) },
    ],
  },
];
