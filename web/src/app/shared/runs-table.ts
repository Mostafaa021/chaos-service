import { DatePipe } from '@angular/common';
import { Component, input } from '@angular/core';
import { RouterLink } from '@angular/router';
import { Run } from '../core/model';
import { faultName, startedBy } from '../core/words';
import { Status } from './status';

@Component({
  selector: 'app-runs-table',
  imports: [DatePipe, RouterLink, Status],
  template: `
    <table class="stack">
      <thead>
        <tr>
          <th scope="col">Experiment</th>
          <th scope="col">Status</th>
          <th scope="col">Fault</th>
          <th scope="col">Environment</th>
          <th scope="col">Started by</th>
          <th scope="col">Requested</th>
        </tr>
      </thead>
      <tbody>
        @for (r of runs(); track r.runId) {
          <tr>
            <td data-label="Experiment">
              <a [routerLink]="['/runs', r.runId]">{{ r.name }}</a>
            </td>
            <td data-label="Status"><app-status [run]="r" /></td>
            <td data-label="Fault">{{ fault(r.fault) }}</td>
            <td data-label="Environment">{{ r.environment }}</td>
            <td data-label="Started by">{{ startedBy(r) }}</td>
            <td data-label="Requested">{{ r.createdAt | date: 'd MMM y, HH:mm' }}</td>
          </tr>
        }
      </tbody>
    </table>
  `,
})
export class RunsTable {
  readonly runs = input.required<Run[]>();
  protected readonly fault = faultName;
  protected readonly startedBy = startedBy;
}
