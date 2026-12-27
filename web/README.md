# web: the web app

[← Start page](../README.md) · [All main folders](../README.md#learn-the-code-folder-by-folder)

## What it is for

What testers see: an [Angular](https://angular.dev) app. It decides nothing by itself. It shows what the chaos server says, and sends what people choose.

| Folder                           | What it is for                                                                                          | Open first                                                                                |
| -------------------------------- | ------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------- |
| [src/app](src/app)               | The frame around all pages, and the map of all addresses                                                | [app.routes.ts](src/app/app.routes.ts), then [frame.ts](src/app/frame.ts)                 |
| [src/app/pages](src/app/pages)   | One file for each page                                                                                  | [dashboard.ts](src/app/pages/dashboard.ts) (short), then [run.ts](src/app/pages/run.ts)   |
| [src/app/core](src/app/core)     | Everything without a screen: calls to the server, who is signed in, live events, the experiment as data | [api.ts](src/app/core/api.ts), then [experiment-form.ts](src/app/core/experiment-form.ts) |
| [src/app/shared](src/app/shared) | Pieces that several pages use, such as "Stop everything"                                                | [kill-switch.ts](src/app/shared/kill-switch.ts)                                           |
| [e2e](e2e)                       | Tests that click through the app in a real browser                                                      | [app.spec.ts](e2e/app.spec.ts)                                                            |
| [nginx](nginx)                   | The small web server that delivers the app and passes `/api` on to the chaos server                     | [default.conf.template](nginx/default.conf.template)                                      |
| [public](public)                 | Files that are delivered as they are: the icon                                                          |                                                                                           |

Around them: [Dockerfile](Dockerfile) builds the app and its image, [package.json](package.json) has the libraries and commands, and the other files are settings of the tools. Files that end in `.spec.ts` are tests.

## Trace it

First use the app for ten minutes, with the [guide for testers](../docs/tester-guide.md). Then follow **Save and start**:

1. [app.routes.ts](src/app/app.routes.ts): the address `experiments/new` shows the page `Editor`.
2. [fault-fields.ts](src/app/core/fault-fields.ts) builds the form of the fault from what the server says, so a new fault appears without a change here.
3. [experiment-form.ts](src/app/core/experiment-form.ts) turns the form into an experiment.
4. `start` in [editor.ts](src/app/pages/editor.ts) calls `start` in [api.ts](src/app/core/api.ts), which sends `POST /api/runs`.
5. [nginx](nginx/default.conf.template) passes it to the server. There it goes on in [internal](../internal/README.md#trace-one-experiment).
6. [run.ts](src/app/pages/run.ts) shows the run. [live-run.ts](src/app/core/live-run.ts) receives its events, and [words.ts](src/app/core/words.ts) turns each status into words.

## Review it

- Is a rule only checked here? The server must check it too: hiding a button protects nothing.
- What does a page show while it loads, and when the server is away?
- Can everything be used with the keyboard, and understood without colours?
- Does an experiment stay the same when it is opened and saved without a change?

```powershell
npm --prefix web ci
npm --prefix web test
npm --prefix web run lint
```

The first is needed once. The browser tests need the whole system, so the [end-to-end tests](../test/README.md) start them (S15 and C16).

More: [review 23](../docs/review/23-web-app.md) · [walkthrough §12](../docs/code-walkthrough.md#12-the-web-app)
