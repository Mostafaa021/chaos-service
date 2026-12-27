import { Injectable } from '@angular/core';
import { ExperimentForm } from './experiment-form';
import { Experiment } from './model';

/** An editor as it was left when the session ended. */
export interface Draft {
  user: string;
  /** What the address said: the experiment and its version. */
  id?: string;
  version: number;
  form: ExperimentForm;
  saved: Experiment | null;
  latest: number;
  before: string;
}

/** Keeps unsaved work while its owner signs in again. Only in memory, for one person. */
@Injectable({ providedIn: 'root' })
export class Drafts {
  private draft: Draft | null = null;

  keep(d: Draft): void {
    this.draft = d;
  }

  /** Gives the draft of this address back, once. Another person never gets it. */
  take(user: string | undefined, id: string | undefined, version: number): Draft | null {
    const d = this.draft;
    if (d && d.user !== user) this.draft = null;
    if (!d || d.user !== user || d.id !== id || d.version !== version) return null;
    this.draft = null;
    return d;
  }
}
