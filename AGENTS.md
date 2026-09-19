# AGENTS.md — for humans and AI agents working in this repo

This is the entry point. Read this, then act.

## What this repo is

`ewap` = a friendly **Go wrapper around [whatsmeow]** so that CLI, TUI, web,
and desktop apps share one easy API. The repo is mid-migration: the code at
the root (`package main` files) is a **prototype**, and the real library is
being built per the docs below.

## Where everything lives (always read before writing code)

| Place | What it is | Read this first |
|---|---|---|
| `docs/api-design.md` | The target public API — the source of truth for names and shapes | before touching `client.go`/`events.go` |
| `docs/implementation-plan.md` | Ordered milestones + acceptance criteria for the library | before writing any library code |
| `docs/web-ui.md` | Full design + build plan for the web UI (`apps/web`) | before touching `apps/web` |
| `docs/style-guide.md` | Normative style contract (Go + TS) and the AI-agent workflow | before every change |
| `docs/README.md` | Doc index + canonical repo facts | orientation |

## Interaction map (fast facts)

- whatsmeow: go.mau.fi/whatsmeow, pinned via `replace ... => ../whatsmeow`.
  **You may read and patch that repo** (`/home/ahmedsat/Projects/whatsmeow`),
  but every patch must be small and listed in
  `docs/implementation-plan.md` §"Upstream patches".
- `types/` = data models only; `store/` = SQLite persistence; `internal/ewap`
  = translation from whatsmeow events (the only place naming whatsmeow events).
- Apps consume only `ewap`, `ewap/types`, `ewap/store`.

## Required workflow (agents)

1. **Grep + read first.** Search the codebase and the docs before writing
   anything. Never guess symbol names.
2. **Mirror existing patterns.** Use the types and helpers that already exist.
3. **Check `go.mod`** before importing anything; new deps need justification.
4. **Verify with the gates**, before and after your change:

   ```sh
   go build ./...
   go vet ./...
   go test ./... -race
   golangci-lint run ./...   # only if golangci-lint is installed
   ```

   The web UI has **no Node/npm build step** — it is Go
   `html/template` + htmx + SSE inside `apps/web`, so it is covered by the
   same Go gates (its dedicated gate: `go test ./apps/web/...`, which
   render-checks every template).
5. **Smallest diff**, comments that say *why*, secrets never logged, no panics
   in library code.
6. **Never commit unless told to.** If told: inspect `git status`, `git diff`,
   and `git log --oneline -10` first; stage only intended files; one logical
   change per commit; imperative messages ≤ 72 chars (`feat(media): ...`).
7. **When done:** run the full verification set, then report what changed plus
   the exact commands you ran.

## Golden rule

> When in doubt, the docs win. When the docs are silent, the style guide's
> principles win. When it's still unclear, ask the user — don't guess.