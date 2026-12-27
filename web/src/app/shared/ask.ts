import { Component, Injectable, inject } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MAT_DIALOG_DATA, MatDialog, MatDialogModule, MatDialogRef } from '@angular/material/dialog';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { Observable, map } from 'rxjs';

export interface Question {
  title: string;
  text: string;
  yes: string;
  danger?: boolean;
  /** Asks for a text too; "required" keeps the button off until there is one. */
  reason?: 'required' | 'optional';
}

@Component({
  selector: 'app-ask-dialog',
  imports: [FormsModule, MatButtonModule, MatDialogModule, MatFormFieldModule, MatInputModule],
  template: `
    <h2 mat-dialog-title>{{ q.title }}</h2>
    <form (ngSubmit)="answer()">
      <mat-dialog-content>
        <p>{{ q.text }}</p>
        @if (q.reason) {
          <mat-form-field class="full">
            <mat-label>Reason{{ q.reason === 'optional' ? ' (optional)' : '' }}</mat-label>
            <input matInput name="reason" [(ngModel)]="reason" maxlength="200" autocomplete="off" cdkFocusInitial />
          </mat-form-field>
        }
      </mat-dialog-content>
      <mat-dialog-actions align="end">
        <button mat-button type="button" (click)="ref.close()">Cancel</button>
        <button mat-flat-button type="submit" [class.danger]="q.danger" [disabled]="!ready()">{{ q.yes }}</button>
      </mat-dialog-actions>
    </form>
  `,
  styles: '.full { width: 100%; margin-top: .25rem; }',
})
export class AskDialog {
  protected readonly q = inject<Question>(MAT_DIALOG_DATA);
  /** Closed without a value means no. mat-dialog-close would send "", which means yes without a reason. */
  protected readonly ref = inject<MatDialogRef<AskDialog, string>>(MatDialogRef);
  protected reason = '';

  protected ready(): boolean {
    return this.q.reason !== 'required' || this.reason.trim() !== '';
  }
  protected answer(): void {
    if (this.ready()) {
      this.ref.close(this.reason.trim());
    }
  }
}

/** Questions before something that is hard to take back. */
@Injectable({ providedIn: 'root' })
export class Ask {
  private readonly dialog = inject(MatDialog);

  /** The text that was given ("" without one), or undefined if the person cancelled. */
  reason(q: Question): Observable<string | undefined> {
    return this.dialog.open<AskDialog, Question, string>(AskDialog, { data: q, width: '28rem', maxWidth: '94vw' }).afterClosed();
  }
  confirm(q: Question): Observable<boolean> {
    return this.reason(q).pipe(map((r) => r !== undefined));
  }
}
