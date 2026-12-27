import { TestBed } from '@angular/core/testing';
import { Ask } from './ask';

describe('Ask', () => {
  const button = (text: string) =>
    [...document.querySelectorAll<HTMLButtonElement>('mat-dialog-container button')].find((b) => b.textContent?.trim() === text)!;

  async function answers(press: string, reason?: 'required' | 'optional') {
    const got: unknown[] = [];
    const ask = TestBed.inject(Ask);
    const q = { title: 'T', text: 't', yes: 'Do it', reason };
    ask.reason(q).subscribe((r) => got.push(r));
    await TestBed.tick();
    await new Promise((r) => setTimeout(r));
    const off = button('Do it').disabled;
    button(press).click();
    await vi.waitFor(() => expect(got.length).toBe(1));
    return { got: got[0], off };
  }

  it('takes Cancel as no, never as an empty answer', async () => {
    expect((await answers('Cancel')).got).toBeUndefined();
    expect((await answers('Cancel', 'optional')).got).toBeUndefined();
  });

  it('gives an empty text when a reason is optional and missing', async () => {
    expect(await answers('Do it', 'optional')).toEqual({ got: '', off: false });
  });

  it('keeps the button off until a required reason is given', async () => {
    expect((await answers('Cancel', 'required')).off).toBe(true);
  });
});
