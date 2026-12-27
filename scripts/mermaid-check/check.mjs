// Parses every ```mermaid block in the docs with the real Mermaid parser
// (the one GitHub uses), so a diagram never renders as an error.
//
//   npm --prefix scripts/mermaid-check ci
//   node scripts/mermaid-check/check.mjs            # CLAUDE.md, docs/, and the README.md of every folder
//   node scripts/mermaid-check/check.mjs FILE...    # only these
//
// Exits 1 if any diagram fails to parse.
import { JSDOM } from 'jsdom';
import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
process.chdir(root);

const dom = new JSDOM('<!doctype html><html><body></body></html>');
globalThis.window = dom.window;
globalThis.document = dom.window.document;
const { default: mermaid } = await import('mermaid');
mermaid.initialize({ startOnLoad: false });

function defaultFiles() {
  const md = (dir) => fs.existsSync(dir) ? fs.readdirSync(dir).filter((f) => f.endsWith('.md')).map((f) => path.join(dir, f)) : [];
  const skip = new Set(['.git', '.angular', '.chaosctl', 'node_modules', 'dist', 'bin', 'obj', 'target', 'test-results', 'playwright-report']);
  const readmes = (dir) => fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    if (e.isDirectory()) return skip.has(e.name) ? [] : readmes(path.join(dir, e.name));
    return e.name === 'README.md' ? [path.join(dir, e.name)] : [];
  });
  return [...new Set(['CLAUDE.md', ...md('docs'), ...md(path.join('docs', 'review')), ...readmes('.')])];
}

const files = process.argv.length > 2 ? process.argv.slice(2) : defaultFiles();
let bad = 0, total = 0;
for (const f of files) {
  const lines = fs.readFileSync(f, 'utf8').split(/\r?\n/);
  for (let i = 0; i < lines.length; i++) {
    if (lines[i].trim() !== '```mermaid') continue;
    const start = i + 1;
    let j = start;
    while (j < lines.length && lines[j].trim() !== '```') j++;
    const code = lines.slice(start, j).join('\n');
    total++;
    try {
      await mermaid.parse(code);
    } catch (e) {
      bad++;
      console.log(`FAIL ${f}:${start + 1} (${code.split('\n')[0]})\n  ${String(e.message || e).split('\n').slice(0, 4).join('\n  ')}`);
    }
    i = j;
  }
}
console.log(`${total - bad}/${total} diagrams parse OK`);
process.exit(bad ? 1 : 0);
