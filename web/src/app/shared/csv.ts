/** A table for Excel and the like. The first row holds the titles. */
export function csv(rows: string[][]): string {
  const cell = (s: string) => {
    // A spreadsheet runs a cell that begins like this as a formula, and anyone can
    // name an experiment "=HYPERLINK(…)". The quote makes it text.
    const text = /^[=+\-@\t\r]/.test(s) ? `'${s}` : s;
    return `"${text.replaceAll('"', '""')}"`;
  };
  // Excel recognises the mark at the beginning; without it, "é" and "→" are garbled.
  return '\uFEFF' + rows.map((r) => r.map(cell).join(',') + '\r\n').join('');
}

export function save(name: string, content: string): void {
  const url = URL.createObjectURL(new Blob([content], { type: 'text/csv' }));
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  a.click();
  URL.revokeObjectURL(url);
}
