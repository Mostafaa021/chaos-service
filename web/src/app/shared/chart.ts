import { Component, DestroyRef, ElementRef, afterNextRender, computed, effect, inject, input, viewChild } from '@angular/core';
import uPlot from 'uplot';
import { Point } from '../core/live-run';
import { formatValue, limitText } from '../core/words';

/** One health check over time, with its limits and the time the fault was active. */
@Component({
  selector: 'app-chart',
  template: '<div #box role="img" [attr.aria-label]="label()"></div>',
  styles: ':host { display: block; } .line { color: var(--busy); } .limit { color: var(--bad); }',
})
export class Chart {
  readonly name = input.required<string>();
  readonly points = input.required<Point[]>();
  readonly unit = input('');
  readonly min = input<number>();
  readonly max = input<number>();
  /** Seconds since the epoch; to is empty while the fault is active. */
  readonly fault = input<{ from: number; to?: number }>();

  private readonly box = viewChild.required<ElementRef<HTMLElement>>('box');
  private plot?: uPlot;

  protected readonly label = computed(() => {
    const p = this.points();
    const values = p.map((x) => x.v);
    const u = this.unit();
    return p.length
      ? `Chart of ${this.name()}: now ${formatValue(values[values.length - 1], u)}, lowest ${formatValue(Math.min(...values), u)}, highest ${formatValue(Math.max(...values), u)}, limit ${limitText({ min: this.min(), max: this.max() }, u)}`
      : `Chart of ${this.name()}: no values yet`;
  });

  constructor() {
    const destroyed = inject(DestroyRef);
    afterNextRender(() => {
      this.draw();
      const size = new ResizeObserver(() => this.plot?.setSize(this.size()));
      size.observe(this.box().nativeElement);
      destroyed.onDestroy(() => {
        size.disconnect();
        this.plot?.destroy();
      });
    });
    effect(() => {
      const data = this.data();
      this.fault();
      this.plot?.setData(data);
    });
  }

  private size() {
    return { width: Math.max(200, this.box().nativeElement.clientWidth), height: 180 };
  }

  private start(): number {
    return this.points()[0]?.t ?? 0;
  }

  private data(): uPlot.AlignedData {
    const p = this.points();
    const start = this.start();
    const flat = (v: number | undefined) => p.map(() => v ?? null);
    return [p.map((x) => x.t - start), p.map((x) => x.v), flat(this.min()), flat(this.max())];
  }

  private draw(): void {
    const host = this.box().nativeElement;
    // A canvas needs real colours, not CSS variables.
    const colour = (v: string) => {
      const probe = host.appendChild(document.createElement('span'));
      probe.style.color = v;
      const c = getComputedStyle(probe).color;
      probe.remove();
      return c;
    };
    const line = colour('var(--busy)');
    const limit = { stroke: colour('var(--bad)'), width: 1.5, dash: [6, 4], points: { show: false } };
    const axis = {
      stroke: colour('var(--mat-sys-on-surface-variant)'),
      grid: { stroke: colour('var(--line)'), width: 1 },
      ticks: { show: false },
    };
    const shade = colour('var(--mat-sys-surface-container-high)');
    this.plot = new uPlot(
      {
        ...this.size(),
        legend: { show: false },
        cursor: { show: false },
        scales: { x: { time: false } },
        axes: [
          { ...axis, values: (_u, ticks) => ticks.map((t) => `${t}s`) },
          { ...axis, size: 84, values: (_u, ticks) => ticks.map((t) => formatValue(t, this.unit()).replace(' per second', '/s')) },
        ],
        series: [{}, { stroke: line, width: 2, points: { show: true, size: 5, fill: line } }, limit, limit],
        hooks: {
          drawClear: [
            (u) => {
              const f = this.fault();
              if (!f) return;
              const at = (t: number) =>
                Math.min(u.bbox.left + u.bbox.width, Math.max(u.bbox.left, u.valToPos(t - this.start(), 'x', true)));
              const from = at(f.from);
              const to = f.to === undefined ? u.bbox.left + u.bbox.width : at(f.to);
              u.ctx.save();
              u.ctx.fillStyle = shade;
              u.ctx.fillRect(from, u.bbox.top, to - from, u.bbox.height);
              u.ctx.restore();
            },
          ],
        },
      },
      this.data(),
      host,
    );
  }
}
