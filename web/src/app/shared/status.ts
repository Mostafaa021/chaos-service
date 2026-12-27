import { Component, computed, input } from '@angular/core';
import { Run } from '../core/model';
import { Tone, statusOf } from '../core/words';

const signs: Record<Tone, string> = { ok: '✓', bad: '✕', warn: '!', busy: '●', quiet: '–' };

/** The status of a run as a sign and a word, so it never depends on colour alone. */
@Component({
  selector: 'app-status',
  template: '<span aria-hidden="true">{{ sign() }}</span> {{ words().text }}',
  host: { '[attr.data-tone]': 'words().tone', '[title]': 'words().meaning' },
  styles: `
    :host {
      display: inline-flex;
      gap: 0.35rem;
      align-items: center;
      font-weight: 600;
      white-space: nowrap;
      color: var(--quiet);
    }
    :host([data-tone='ok']) {
      color: var(--ok);
    }
    :host([data-tone='bad']) {
      color: var(--bad);
    }
    :host([data-tone='warn']) {
      color: var(--warn);
    }
    :host([data-tone='busy']) {
      color: var(--busy);
    }
  `,
})
export class Status {
  readonly run = input.required<Pick<Run, 'state' | 'status' | 'abortRequested'>>();
  protected readonly words = computed(() => statusOf(this.run()));
  protected readonly sign = computed(() => signs[this.words().tone]);
}
