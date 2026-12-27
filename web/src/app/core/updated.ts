import { inject } from '@angular/core';
import { NavigationError, Router } from '@angular/router';

/**
 * Pages load on demand, from files with a hash in their name. After an update of
 * the app the files of an open tab are gone, so its links would do nothing. Then
 * the address is loaded anew, unless the server is only away for a moment. The
 * first page of a tab is left alone: loading it again would not end.
 */
export function openAnew(e: NavigationError, go: (url: string) => void = (url) => location.assign(url)): void {
  if (!inject(Router).navigated || !/dynamically imported module|importing a module script/i.test(String(e.error))) return;
  fetch('/', { method: 'HEAD', cache: 'no-store' }).then(
    (r) => r.ok && go(e.url),
    () => undefined,
  );
}
