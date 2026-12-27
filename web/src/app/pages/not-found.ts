import { Component } from '@angular/core';
import { RouterLink } from '@angular/router';

@Component({
  selector: 'app-not-found',
  imports: [RouterLink],
  template: '<div class="page"><h1>There is no such page</h1><p><a routerLink="/">Go to the dashboard</a></p></div>',
})
export class NotFound {}
