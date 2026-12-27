import { LiveRun } from './live-run';

class FakeSource extends EventTarget {
  static readonly CLOSED = 2;
  static all: FakeSource[] = [];
  readyState = 1;
  onopen?: () => void;
  onerror?: () => void;
  constructor(readonly url: string) {
    super();
    FakeSource.all.push(this);
  }
  send(type: string, data: unknown, lastEventId = '') {
    this.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(data), lastEventId }));
  }
  fail(readyState: number) {
    this.readyState = readyState;
    this.onerror?.();
  }
  close() {
    this.readyState = 2;
  }
}

const sample = (n: number, check = 'errors') => ({ time: `2026-12-22T10:00:0${n}Z`, type: 'sample', check, value: n, message: '' });

describe('LiveRun', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    FakeSource.all = [];
    vi.stubGlobal('EventSource', FakeSource);
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });
  const settle = () => vi.advanceTimersByTimeAsync(0);

  const opened: LiveRun[] = [];
  const open = (...args: ConstructorParameters<typeof LiveRun>) => {
    const live = new LiveRun(...args);
    opened.push(live);
    return live;
  };
  afterEach(() => opened.splice(0).forEach((l) => l.close())); // each listens to the page

  it('collects events and groups the measured values by check', async () => {
    const live = open('r 1');
    const [s] = FakeSource.all;
    expect(s.url).toBe('/api/runs/r%201/events');
    s.send('run', { type: 'state', status: 'Observing', message: 'x', time: '2026-12-22T10:00:00Z' }, '1');
    s.send('run', sample(1), '2');
    s.send('run', sample(2, 'speed'), '3');
    s.send('run', sample(3), '4');
    await settle();
    expect(live.events().length).toBe(4);
    expect(
      live
        .samples()
        .get('errors')
        ?.map((p) => p.v),
    ).toEqual([1, 3]);
    expect(live.samples().get('speed')?.length).toBe(1);
  });

  it('leaves reconnecting to the browser as long as it does so', async () => {
    const live = open('r1');
    FakeSource.all[0].onopen?.();
    expect(live.connected()).toBe(true);
    FakeSource.all[0].fail(0);
    expect(live.connected()).toBe(false);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(FakeSource.all.length).toBe(1);
  });

  it('starts again when the browser gave up, without repeating events', async () => {
    const refused = vi.fn();
    const live = open('r1', refused);
    FakeSource.all[0].send('run', sample(1), '1');
    FakeSource.all[0].fail(2);
    expect(refused).toHaveBeenCalledOnce();
    await vi.advanceTimersByTimeAsync(3000);
    const again = FakeSource.all[1];
    again.send('run', sample(1), '1');
    again.send('run', sample(2), '2');
    await settle();
    expect(live.events().map((e) => e.value)).toEqual([1, 2]);
  });

  it('holds no connection while its tab is hidden, and misses nothing', async () => {
    const hidden = vi.spyOn(document, 'hidden', 'get');
    const live = open('r1');
    FakeSource.all[0].send('run', sample(1), '1');
    hidden.mockReturnValue(true);
    document.dispatchEvent(new Event('visibilitychange'));
    expect(FakeSource.all[0].readyState).toBe(2);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(FakeSource.all.length).toBe(1);
    hidden.mockReturnValue(false);
    document.dispatchEvent(new Event('visibilitychange'));
    FakeSource.all[1].send('run', sample(1), '1');
    FakeSource.all[1].send('run', sample(2), '2');
    await settle();
    expect(live.events().map((e) => e.value)).toEqual([1, 2]);
    live.close();
    document.dispatchEvent(new Event('visibilitychange'));
    expect(FakeSource.all.length).toBe(2);
    hidden.mockRestore();
  });

  it('is complete at the end and stays closed', async () => {
    const live = open('r1');
    const [s] = FakeSource.all;
    s.send('run', sample(1), '1');
    s.send('status', { state: 'Done', status: 'Passed' });
    s.send('end', {});
    expect([live.ended(), live.events().length, live.run()?.status]).toEqual([true, 1, 'Passed']);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(FakeSource.all.length).toBe(1);
  });
});
