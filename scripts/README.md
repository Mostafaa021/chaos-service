# scripts: small helpers

[← Start page](../README.md) · [All main folders](../README.md#learn-the-code-folder-by-folder)

## What it is for

Not part of the tool: helpers for people who work on this repository.

| File or folder | What it does | When you need it |
|---|---|---|
| [check-docs.py](check-docs.py) | Checks links, headings and tables in the documents | After every change of a document |
| [mermaid-check](mermaid-check) | Checks that every diagram can be drawn, with the real Mermaid ([check.mjs](mermaid-check/check.mjs)) | After every change of a diagram |
| [cluster-agent.mjs](cluster-agent.mjs) | Gives the agent its own limited access to the local cluster | Once, and again after 30 days |
| [guide-pictures.mjs](guide-pictures.mjs) | Takes the pictures of the tester guide from the running app | When a page looks different |

## Trace it

Each script is one file that is read from top to bottom. The comment at its top says what it does and how to run it. [GitHub](../.github/workflows/ci.yml) runs the first two for every pull request, in the job `docs`.

```powershell
python scripts/check-docs.py
npm --prefix scripts/mermaid-check ci
node scripts/mermaid-check/check.mjs
```

The second line is needed once.

## Review it

- Does a script that uses a cluster name the local one, instead of taking the default?
- Does it print no password or token?
- Do both checks look at every folder with documents?
