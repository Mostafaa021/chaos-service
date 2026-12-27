import { csv } from './csv';

describe('a file for Excel', () => {
  it('keeps commas, quotes and line breaks inside their cell', () => {
    expect(csv([['a,b', 'say "hi"', 'two\nlines']])).toBe('\uFEFF"a,b","say ""hi""","two\nlines"\r\n');
  });

  it('never holds a formula, whatever someone typed as a name', () => {
    for (const s of ['=1+1', '+1', '-1', '@SUM(A1)', '\t=1', '\r=1']) {
      expect(csv([[s]])).toBe(`\uFEFF"'${s}"\r\n`);
    }
    expect(csv([['50 = half']])).toBe('\uFEFF"50 = half"\r\n');
  });
});
