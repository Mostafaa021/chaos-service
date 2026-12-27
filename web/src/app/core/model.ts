// The shapes of the server's API (docs/design.md §25). Durations are Go strings such as "1m30s".

/** pipeline: a machine such as Jenkins. It can't sign in, and works with a token. */
export type Role = 'viewer' | 'engineer' | 'admin' | 'pipeline';

export interface User {
  name: string;
  role: Role;
  /** '' = none. */
  team: string;
  disabled: boolean;
  createdAt: string;
  /** When the token of a pipeline ends; missing = it has none. */
  tokenUntil?: string;
}

/** Teams, their members and the services they own. */
export interface Teams {
  teams: string[];
  users: User[];
  services: OwnedService[];
}

export interface OwnedService {
  environment: string;
  service: string;
  /** '' = nobody. */
  team: string;
  /** false: no longer in the settings file. */
  known: boolean;
}

/** The answer of one team that was asked about a run. */
export interface Approval {
  /** '' = the administrators. */
  team: string;
  /** Missing: no answer yet. */
  by?: string;
  approved: boolean;
  reason?: string;
  at?: string;
}

export interface Param {
  name: string;
  type: string;
  required: boolean;
  default?: string;
  description: string;
  options?: string[];
  min?: number;
  max?: number;
}

export interface Plugin {
  info: { name: string; targetKind: string; description: string; usesBlastRadius: boolean; params: Param[] };
  allowed: boolean;
}

/** Kubernetes pods with a name, to pick from a list. */
export interface Service {
  name: string;
  namespace: string;
  selector: Record<string, string>;
}

export interface Environment {
  name: string;
  maxConcurrentRuns: number;
  proxies: string[];
  allowedFaults: string[];
  services: Service[];
  agents: { name: string; version: string; lastSeen: string; connected: boolean }[];
  agentConnected: boolean;
  /** Missing: no extra traffic here. */
  traffic?: TrafficRules;
  /** Missing: experiments may run at any hour. */
  windows?: Windows;
  /** What counts right now: the settings file, or stricter rules that were set in the app. */
  limits: Limits;
}

/** The hours in which experiments may run. */
export interface Hours {
  timezone: string;
  open: { days: string[]; from: string; to: string }[];
}

export interface Windows extends Hours {
  openNow: boolean;
  /** The next time it opens, on the clock of the environment. Now, if it is open. */
  opensAt: string;
}

/** Where extra traffic may go, and how much an administrator allows. */
export interface TrafficRules {
  targets: string[];
  /** Requests per second. */
  limit: number;
  hardLimit: number;
  /** 0: nobody changed the limit yet, and the last three mean nothing. */
  version: number;
  previous: number;
  updatedBy: string;
  updatedAt: string;
}

/** steps: no fault, the traffic grows until a health check breaks. */
export type TrafficPattern = 'steady' | 'ramp' | 'spike' | 'steps';

export interface Traffic {
  target: string;
  pattern: TrafficPattern;
  /** Requests per second. */
  rate: number;
  peak?: number;
  peakFor?: string;
  step?: number;
  stepFor?: string;
  goal?: number;
}

/** One rate of a search for the traffic limit. */
export interface Step {
  /** Extra requests per second. */
  rate: number;
  result: 'running' | 'held' | 'broke' | 'unmeasured' | 'tooLittle' | 'unfinished';
  why?: string;
  sent: number;
  /** Share of the requests. */
  failed: number;
  averageMs: number;
}

/** The most an experiment may ask for. */
export interface Limits {
  maxDuration: string;
  maxBlastRadiusPercent: number;
  maxTargets: number;
}

export interface Guardrails extends Limits {
  allowedFaults: string[] | null;
}

/** What an administrator made stricter. Missing: as in the settings file. */
export interface SafetyRules extends Partial<Limits> {
  blockedFaults?: string[];
  windows?: Hours;
}

export interface EnvironmentRules {
  environment: string;
  file: Limits & { allowedFaults: string[]; windows?: Hours };
  rules: SafetyRules;
  /** 0: nobody changed them yet, and the last two mean nothing. */
  version: number;
  updatedBy: string;
  updatedAt: string;
}

export interface Environments {
  environments: Environment[];
  guardrails: Guardrails;
}

export interface CheckTemplate {
  id: string;
  name: string;
  description: string;
  unit: string;
  min?: number;
  max?: number;
  for?: string;
  queries: Record<string, string>;
}

export interface CheckTemplates {
  services: string[];
  templates: CheckTemplate[];
}

export interface Check {
  name: string;
  query: string;
  min?: number;
  max?: number;
  for?: string;
}

export interface AbortRule {
  ref: string;
  min?: number;
  max?: number;
  for: string;
}

export interface ExperimentDocument {
  apiVersion: string;
  kind: string;
  metadata: { name: string; team: string; labels?: Record<string, string> };
  spec: {
    environment: string;
    target: { kind: string; namespace?: string; selector?: Record<string, string> };
    fault?: { type: string; params?: Record<string, unknown> };
    blastRadius?: { mode: string; value: number; minHealthyRemaining: number; allowFullOutage?: boolean };
    /** Calculated by the server for the pattern steps. */
    duration?: string;
    steadyState: Check[];
    abortWhen?: AbortRule[];
    recovery: { within: string };
    observation: { interval: string; maxGaps: number };
    load?: { type: string; params: Traffic };
  };
}

export interface Experiment {
  id: string;
  version: number;
  name: string;
  team: string;
  environment: string;
  fault: string;
  document?: ExperimentDocument;
  updatedBy: string;
  updatedAt: string;
  archived: boolean;
}

export interface Run {
  runId: string;
  kind: 'run' | 'dryrun';
  state: 'WaitingApproval' | 'Pending' | 'Running' | 'RecoveryPending' | 'Recovering' | 'Done';
  status: string;
  reason?: string;
  exitCode: number;
  experimentId?: string;
  experimentVersion?: number;
  name: string;
  environment: string;
  fault: string;
  document?: ExperimentDocument;
  requestedBy: string;
  /** The name of the schedule that started it. */
  schedule?: string;
  /** The page of the build that started it. */
  buildUrl?: string;
  owner?: string;
  abortRequested: boolean;
  abortReason?: string;
  createdAt: string;
  startedAt?: string;
  finishedAt?: string;
  approvals?: Approval[];
  /** Teams that the person signed in may answer for. */
  mayAnswer?: string[];
  queuePosition?: number;
  manualSteps?: string[];
}

/** What a schedule starts, and when. */
export interface Plan {
  /** IDs; one of them is picked each time. */
  experiments: string[];
  days: string[];
  from: string;
  /** Set: at a random moment between from and to. */
  to?: string;
  timezone: string;
}

export interface ScheduleInput {
  name: string;
  on: boolean;
  plan: Plan;
  version: number;
}

export interface Schedule extends ScheduleInput {
  id: string;
  savedBy: string;
  savedAt: string;
  /** Both are the same for an exact time, and missing while it is off. */
  nextFrom?: string;
  nextTo?: string;
  last?: { at: string; runId?: string; note?: string };
}

export interface AuditEntry {
  seq: number;
  at: string;
  user: string;
  action: string;
  object: string;
  detail?: string;
}

export interface RunEvent {
  time: string;
  type: 'state' | 'sample' | 'traffic' | 'step' | 'info' | 'warn';
  status?: string;
  check?: string;
  value?: number;
  /** Requests per second since the event before; failed is a share. */
  traffic?: { asked: number; sent: number; failed: number; averageMs: number };
  step?: Step;
  message: string;
}

export interface Target {
  id: string;
  name: string;
  reason?: string;
}

export interface CheckStats {
  samples: number;
  gaps: number;
  violations: number;
  min: number;
  max: number;
  last: number;
}

export interface Report {
  status: string;
  reason: string;
  selection?: { outcome: string; reason?: string; selected: Target[] | null; eligible: number; excluded?: Target[]; cappedBy?: string };
  checks?: Record<string, Record<string, CheckStats>>;
  traffic?: Traffic & { sent: number; failed: number; dropped: number; averageMs: number };
  limit?: { held: number; brokeAt: number; goal?: number; steps: Step[] };
  /** What else changed at the target meanwhile, such as an eviction. */
  notes?: string[];
}

export interface KillSwitch {
  on: boolean;
  by?: string;
  reason?: string;
  at?: string;
}
