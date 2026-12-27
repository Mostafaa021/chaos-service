#!/usr/bin/env python3
"""Check the Markdown docs: relative links, heading anchors, line links and
table column counts. Exits 1 if anything is wrong.

    python scripts/check-docs.py            # CLAUDE.md, docs/, and the README.md of every folder
    python scripts/check-docs.py FILE...    # only these

Line links (file.go#L123) are checked only against the file's length: when
code moves, update them by hand or with a diff-based remap.
"""
import glob
import os
import re
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SKIP = {".git", ".angular", ".chaosctl", "node_modules", "dist", "bin", "obj", "target", "test-results", "playwright-report"}


def slug(heading):
    """GitHub's anchor for a heading."""
    h = heading.strip().lower()
    h = re.sub(r"[^\w\- ]", "", h)
    return h.replace(" ", "-")


def default_files():
    files = {"CLAUDE.md", *glob.glob("docs/*.md"), *glob.glob("docs/review/*.md")}
    for d, dirs, names in os.walk("."):
        dirs[:] = [x for x in dirs if x not in SKIP]
        if "README.md" in names:
            files.add(os.path.normpath(os.path.join(d, "README.md")))
    return sorted(files)


def check_links(f, text):
    problems = []
    d = os.path.dirname(f)
    for m in re.finditer(r"\]\(([^)\s]+)\)", text):
        link = m.group(1)
        if link.startswith(("http://", "https://", "mailto:")):
            continue
        path, _, frag = link.partition("#")
        target = os.path.normpath(os.path.join(d, path)) if path else f
        if not os.path.exists(target):
            problems.append(f"{f}: missing {link}")
            continue
        if re.fullmatch(r"L\d+(-L\d+)?", frag):
            n = sum(1 for _ in open(target, encoding="utf-8", errors="ignore"))
            last = int(frag.split("-L")[-1].lstrip("L"))
            if last > n:
                problems.append(f"{f}: {link} is beyond the {n} lines of {target}")
        elif frag and target.endswith(".md"):
            heads = {slug(h) for h in re.findall(r"^#+\s+(.*)$", open(target, encoding="utf-8").read(), re.M)}
            if frag not in heads:
                problems.append(f"{f}: anchor #{frag} not in {target}")
    return problems


def check_tables(f, text):
    """Every row of a table has as many cells as its first row."""
    problems = []
    in_code, cols = False, None
    for i, line in enumerate(text.split("\n"), 1):
        if line.startswith("```"):
            in_code = not in_code
        if in_code or not line.startswith("|"):
            cols = None
            continue
        n = len(re.findall(r"(?<!\\)\|", re.sub(r"`[^`]*`", "", line)))
        if cols is None:
            cols = n
        elif n != cols:
            problems.append(f"{f}:{i}: table row has {n - 1} cells, the header has {cols - 1}")
    return problems


def main():
    os.chdir(ROOT)
    files = sys.argv[1:] or default_files()
    problems = []
    for f in files:
        text = open(f, encoding="utf-8").read()
        problems += check_links(f, text) + check_tables(f, text)
    for p in problems:
        print(p)
    print(f"{len(files)} files, {len(problems)} problem(s)")
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main())
