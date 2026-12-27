import { TestBed } from '@angular/core/testing';
import { Subject, of } from 'rxjs';
import { Api } from '../core/api';
import { KillSwitch } from '../core/model';
import { Ask } from './ask';
import { StopEverything } from './kill-switch';

describe('Stop everything', () => {
  it('ignores the answer to a poll from before the stop, and before the reset', () => {
    const polls: Subject<KillSwitch>[] = [];
    const api = {
      killSwitch: () => {
        polls.push(new Subject());
        return polls.at(-1)!;
      },
      stopEverything: (reason: string) => of({ on: true, reason }),
      resetKillSwitch: () => of({ on: false }),
    };
    TestBed.configureTestingModule({
      providers: [
        { provide: Api, useValue: api },
        { provide: Ask, useValue: { reason: () => of('smoke'), confirm: () => of(true) } },
      ],
    });
    const stop = TestBed.inject(StopEverything);
    stop.load().subscribe();
    stop.press();
    expect(stop.state()).toEqual({ on: true, reason: 'smoke' });
    polls[0].next({ on: false });
    expect(stop.state().on).toBe(true);

    stop.load().subscribe();
    stop.reset();
    polls[1].next({ on: true });
    expect(stop.state().on).toBe(false);

    stop.load().subscribe();
    polls[2].next({ on: true, reason: 'someone else' });
    expect(stop.state().reason).toBe('someone else');
  });
});
