import { HttpClient, HttpErrorResponse } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { Observable } from 'rxjs';
import {
  AuditEntry,
  CheckTemplates,
  EnvironmentRules,
  Environments,
  Experiment,
  ExperimentDocument,
  KillSwitch,
  Plugin,
  Report,
  Role,
  Run,
  SafetyRules,
  Schedule,
  ScheduleInput,
  Teams,
  TrafficRules,
  User,
} from './model';

/** What went wrong, in words for the person in front of the screen. */
export interface Problem {
  status: number;
  code: string;
  detail: string;
  problems: string[];
}

export function asProblem(e: unknown): Problem {
  if (e instanceof HttpErrorResponse) {
    const body = (typeof e.error === 'object' && e.error !== null ? e.error : {}) as Partial<Problem>;
    if (body.code) {
      return { status: e.status, code: body.code, detail: body.detail ?? '', problems: body.problems ?? [] };
    }
    const detail =
      e.status === 0 || e.status >= 500
        ? "The server can't be reached right now. Try again in a moment."
        : `The server answered ${e.status}.`;
    return { status: e.status, code: 'UNREACHABLE', detail, problems: [] };
  }
  return { status: 0, code: 'UNKNOWN', detail: String(e), problems: [] };
}

/** One method per server call; no logic. */
@Injectable({ providedIn: 'root' })
export class Api {
  private readonly http = inject(HttpClient);

  login(name: string, password: string): Observable<User> {
    return this.http.post<User>('/api/login', { name, password });
  }
  logout(): Observable<void> {
    return this.http.post<void>('/api/logout', {});
  }
  me(): Observable<User> {
    return this.http.get<User>('/api/me');
  }
  changePassword(current: string, next: string): Observable<void> {
    return this.http.post<void>('/api/me/password', { current, new: next });
  }

  users(): Observable<User[]> {
    return this.http.get<User[]>('/api/users');
  }
  createUser(name: string, role: Role, password: string): Observable<User> {
    return this.http.post<User>('/api/users', { name, role, password });
  }
  changeUser(name: string, change: { role?: Role; disabled?: boolean; password?: string }): Observable<User> {
    return this.http.patch<User>(`/api/users/${encodeURIComponent(name)}`, change);
  }

  /** The answer is the only time that anybody sees the token. */
  newToken(name: string, days: number): Observable<{ token: string; until: string }> {
    return this.http.post<{ token: string; until: string }>(`/api/users/${encodeURIComponent(name)}/token`, { days });
  }

  teams(): Observable<Teams> {
    return this.http.get<Teams>('/api/teams');
  }
  createTeam(name: string): Observable<unknown> {
    return this.http.post('/api/teams', { name });
  }
  deleteTeam(name: string): Observable<void> {
    return this.http.delete<void>(`/api/teams/${encodeURIComponent(name)}`);
  }
  setTeam(user: string, team: string): Observable<User> {
    return this.http.put<User>(`/api/users/${encodeURIComponent(user)}/team`, { team });
  }
  /** from is the team on screen, so that nobody overwrites a change they did not see. */
  setOwner(environment: string, service: string, from: string, team: string): Observable<void> {
    return this.http.put<void>('/api/owners', { environment, service, from, team });
  }

  plugins(): Observable<Plugin[]> {
    return this.http.get<Plugin[]>('/api/plugins');
  }
  environments(): Observable<Environments> {
    return this.http.get<Environments>('/api/environments');
  }
  /** version is the one on screen, so that nobody overwrites a change they did not see. */
  setTrafficLimit(environment: string, limit: number, version: number): Observable<Partial<TrafficRules>> {
    return this.http.put<Partial<TrafficRules>>(`/api/environments/${encodeURIComponent(environment)}/traffic-limit`, { limit, version });
  }
  rules(): Observable<EnvironmentRules[]> {
    return this.http.get<EnvironmentRules[]>('/api/rules');
  }
  /** version is the one on screen, as above. */
  setRules(environment: string, rules: SafetyRules, version: number): Observable<unknown> {
    return this.http.put(`/api/environments/${encodeURIComponent(environment)}/rules`, { rules, version });
  }
  schedules(): Observable<Schedule[]> {
    return this.http.get<Schedule[]>('/api/schedules');
  }
  /** id '' creates one. s.version is the one on screen, as above. */
  saveSchedule(id: string, s: ScheduleInput): Observable<Schedule> {
    return id ? this.http.put<Schedule>(`/api/schedules/${encodeURIComponent(id)}`, s) : this.http.post<Schedule>('/api/schedules', s);
  }
  deleteSchedule(id: string): Observable<void> {
    return this.http.delete<void>(`/api/schedules/${encodeURIComponent(id)}`);
  }

  checkTemplates(environment: string): Observable<CheckTemplates> {
    return this.http.get<CheckTemplates>('/api/check-templates', { params: { environment } });
  }

  experiments(archived = false): Observable<Experiment[]> {
    return this.http.get<Experiment[]>('/api/experiments', { params: { archived } });
  }
  experiment(id: string, version?: number): Observable<Experiment> {
    return this.http.get<Experiment>(`/api/experiments/${encodeURIComponent(id)}`, { params: version ? { version } : {} });
  }
  createExperiment(document: ExperimentDocument): Observable<Experiment> {
    return this.http.post<Experiment>('/api/experiments', { document });
  }
  importExperiment(yaml: string): Observable<Experiment> {
    return this.http.post<Experiment>('/api/experiments', yaml, { headers: { 'Content-Type': 'application/yaml' } });
  }
  updateExperiment(id: string, version: number, document: ExperimentDocument): Observable<Experiment> {
    return this.http.put<Experiment>(`/api/experiments/${encodeURIComponent(id)}`, { version, document });
  }
  cloneExperiment(id: string): Observable<Experiment> {
    return this.http.post<Experiment>(`/api/experiments/${encodeURIComponent(id)}/clone`, {});
  }
  archiveExperiment(id: string, archived: boolean): Observable<void> {
    return this.http.post<void>(`/api/experiments/${encodeURIComponent(id)}/${archived ? 'archive' : 'restore'}`, {});
  }
  exportUrl(id: string): string {
    return `/api/experiments/${encodeURIComponent(id)}/export`;
  }
  dryRun(document: ExperimentDocument): Observable<Run> {
    return this.http.post<Run>('/api/experiments/dry-run', { document });
  }

  /** The teams that are asked if the person signed in starts this. */
  approvers(document: ExperimentDocument): Observable<{ teams: string[] }> {
    return this.http.post<{ teams: string[] }>('/api/experiments/approvers', { document });
  }

  /** Also name, status, environment, by, from, to and before, as in the list of results. */
  runs(
    filter: { state?: 'unfinished' | 'finished' | 'attention' | 'approval'; experimentId?: string; limit?: number } = {},
  ): Observable<Run[]> {
    return this.http.get<Run[]>('/api/runs', { params: { ...filter } });
  }
  audit(filter: Record<string, string | number>): Observable<AuditEntry[]> {
    return this.http.get<AuditEntry[]>('/api/audit', { params: filter });
  }
  run(id: string): Observable<Run> {
    return this.http.get<Run>(`/api/runs/${encodeURIComponent(id)}`);
  }
  report(id: string): Observable<Report> {
    return this.http.get<Report>(`/api/runs/${encodeURIComponent(id)}/report`);
  }
  /** key makes a repeated request return the same run instead of starting another. */
  start(experimentId: string, version: number, key: string): Observable<Run> {
    return this.http.post<Run>('/api/runs', { experimentId, version }, { headers: { 'Idempotency-Key': key } });
  }
  abort(id: string, reason: string): Observable<Run> {
    return this.http.post<Run>(`/api/runs/${encodeURIComponent(id)}/abort`, { reason });
  }
  /** Approves or declines a waiting run for one of the teams that were asked. */
  answer(id: string, team: string, approved: boolean, reason: string): Observable<Run> {
    return this.http.post<Run>(`/api/runs/${encodeURIComponent(id)}/approval`, { team, approved, reason });
  }
  retryRollback(id: string): Observable<Run> {
    return this.http.post<Run>(`/api/runs/${encodeURIComponent(id)}/retry-rollback`, {});
  }

  killSwitch(): Observable<KillSwitch> {
    return this.http.get<KillSwitch>('/api/killswitch');
  }
  stopEverything(reason: string): Observable<KillSwitch> {
    return this.http.post<KillSwitch>('/api/killswitch', { reason });
  }
  resetKillSwitch(): Observable<KillSwitch> {
    return this.http.delete<KillSwitch>('/api/killswitch');
  }
}
