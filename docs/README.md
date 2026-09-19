# ewap — Easy WhatsApp, documentation index

`ewap` is a thin, friendly wrapper around
[whatsmeow](https://github.com/tulir/whatsmeow) (the canonical Go WhatsApp
client) that gives every app a **single, simple API**: CLI, TUI, web, or
desktop.

This directory is the single source of truth for **how ewap is designed,
built, and styled**. Every document here is written so that a human or an AI
agent can pick it up and produce consistent, correct work without asking a
lot of questions.

## Reading order

| Order | File | What it gives you |
|---|----|----|
| 1 | [`api-design.md`](api-design.md) | The target public API. Read this before writing any code. |
| 2 | [`implementation-plan.md`](implementation-plan.md) | The ordered plan (milestones + acceptance criteria) to build the library. |
| 3 | [`web-ui.md`](web-ui.md) | The full design + build plan for the flagship web UI that consumes the library. |
| 4 | [`style-guide.md`](style-guide.md) | The code style contract every contributor (human or agent) must follow. |

If you are an AI agent starting work in this repo, read
[`/AGENTS.md`](../AGENTS.md) first — it is the entry point and tells you the
required workflow (read → verify → follow conventions).

## Canonical facts (keep these in sync)

- **Module path:** `github.com/ahmedsat/ewap`
- **The library lives at the module root**, in `package ewap`.
- **The wrapped engine** is whatsmeow, pinned by a local `replace` directive
  to `../whatsmeow` in `go.mod`. We may patch `/home/ahmedsat/Projects/whatsmeow`
  when upstream lacks something, but every upstream change must be small,
  documented, and noted in the implementation plan.
- **Persistence** ships as a built-in SQLite store (`ewap/store`, package
  `store`) that holds the whatsmeow session *and* ewap's chat/message cache.
- **Apps live outside the library:** `examples/cli`, `apps/web`.
- **Conventions are normative**, not decorative. See `style-guide.md`.

## Editing these docs

- Keep the canonical facts above up to date when a decision changes.
- Every doc is cross-referenced by name; when you rename a package, symbol,
  or endpoint, update all references (grep the whole `docs/` tree).
- Add new decisions to the matching doc; never add a new standalone doc
  unless it earns its place (update this table too).