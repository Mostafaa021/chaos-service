import { inject } from '@angular/core';
import { CanDeactivateFn } from '@angular/router';
import { Ask } from './ask';

/** Asks before leaving a page with changes that were not saved. */
export const keepChanges: CanDeactivateFn<{ unsaved(): boolean }> = (page) =>
  !page.unsaved() ||
  inject(Ask).confirm({
    title: 'Leave without saving?',
    text: 'Your changes will be lost.',
    yes: 'Leave',
    danger: true,
  });
