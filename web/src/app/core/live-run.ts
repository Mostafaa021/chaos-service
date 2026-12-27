import { computed, signal } from '@angular/core';
import { Run, RunEvent, Step } from './model';

export interface Point {
  /** Seconds since the epoch. */
  t: number;
  v: number;
}

/**
 * The live stream of one run. The server numbers events, so a dropped connection
 * loses and repeats nothing: the browser resumes with Last-Event-ID. When it
 * gives up (the server answered with an error, for example during a restart), a
 * new stream starts from event 1 and what is known already is skipped. The same
 * happens when a hidden tab is shown again.
 */
export class LiveRun {
  readonly run = signal<Run | null>(null);
  readonly events = signal<RunEvent[]>([]);
  readonly connected = signal(false);
  readonly ended = signal(false);

  readonly samples = computed(() => {
    const byCheck = new Map<string, Point[]>();
    for (const e of this.events()) {
      if (e.type === 'sample' && e.check !== undefined && typeof e.value === 'number') {
        const list = byCheck.get(e.check) ?? [];
        list.push({ t: Date.parse(e.time) / 1000, v: e.value });
        byCheck.set(e.check, list);
      }
    }
    return byCheck;
  });

  readonly traffic = computed(() =>
    this.events().flatMap((e) => (e.type === 'traffic' && e.traffic ? [{ time: e.time, ...e.traffic }] : [])),
  );

  /** The steps of a search for the traffic limit; the last word on each counts. */
  readonly steps = computed(() => {
    const byRate = new Map<number, Step>();
    for (const e of this.events()) {
      if (e.type === 'step' && e.step) byRate.set(e.step.rate, e.step);
    }
    return [...byRate.values()];
  });

  private source?: EventSource;
  private retry?: ReturnType<typeof setTimeout>;
  private last = 0;
  private waiting: RunEvent[] = [];

  constructor(
    private readonly runId: string,
    /** Called when the server refused the stream: the session may be over. */
    private readonly refused: () => void = () => undefined,
  ) {
    document.addEventListener('visibilitychange', this.visibility);
    this.visibility();
  }

  /**
   * Only the tab on screen holds a stream: a browser allows six connections per
   * address, and streams in other tabs would block "Stop everything" here.
   */
  private readonly visibility = () => {
    this.pause();
    if (!document.hidden) this.open();
  };

  private pause(): void {
    clearTimeout(this.retry);
    this.source?.close();
    this.connected.set(false);
  }

  private open(): void {
    const s = new EventSource(`/api/runs/${encodeURIComponent(this.runId)}/events`);
    this.source = s;
    s.onopen = () => this.connected.set(true);
    s.addEventListener('run', (e) => {
      const seq = Number((e as MessageEvent).lastEventId);
      if (seq <= this.last) return;
      this.last = seq;
      this.waiting.push(JSON.parse((e as MessageEvent<string>).data) as RunEvent);
      if (this.waiting.length === 1) queueMicrotask(() => this.flush()); // one update for a burst
    });
    s.addEventListener('status', (e) => this.run.set(JSON.parse((e as MessageEvent<string>).data) as Run));
    s.addEventListener('end', () => {
      this.flush();
      this.ended.set(true);
      this.close();
    });
    s.onerror = () => {
      if (s !== this.source) return;
      this.connected.set(false);
      if (s.readyState === EventSource.CLOSED) {
        this.refused();
        this.retry = setTimeout(() => this.open(), 3000);
      }
    };
  }

  private flush(): void {
    if (this.waiting.length) {
      const more = this.waiting;
      this.waiting = [];
      this.events.update((all) => [...all, ...more]);
    }
  }

  close(): void {
    document.removeEventListener('visibilitychange', this.visibility);
    this.pause();
  }
}
