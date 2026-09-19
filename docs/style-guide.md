# ewap — code style guide

**Status:** normative. This is the contract every contributor — human or AI
agent — follows. Code that violates it fails review. Read `docs/README.md`
for orientation, `docs/api-design.md` for the API surface this style wraps.

---

## 1. Language & toolchain

- **Go** for the library and backends; the web UI uses Go `html/template` +
  htmx (a few lines of vanilla JS), see §15. Each language's rules live below;
  the "behavior" rules at the top apply to both.
- Go version: what `go.mod` says (currently 1.26). Use only the standard
  library + whatsmeow + logging/store deps pinned in `go.mod`. **Never add a
  dependency without a stated reason** in the PR.

---

## 2. Behavior (both languages)

1. **No panics in library code.** Validate input, return errors. Recover at
   process boundaries only (`apps/web/internal/http` middleware).
2. **Context-first.** Every I/O function takes `ctx context.Context` and
   honors cancellation. No `time.Sleep` inside the library.
3. **No data races.** Never mutate shared state without a documented owner or
   a mutex. Channels are owned by exactly one producer; they are closed by the
   owner, once.
4. **No goroutine leaks.** Anything you `go` must be stoppable via `Stop()`,
   context cancellation, or a closing channel. Verify with `goleak` in tests.
5. **Boring over clever.** Prefer the explicit branch, the plain loop, the
   standard library. Fancy metaprogramming, reflection, and `unsafe` are
   banned in the library.
6. **Errors are observable.** Wrap with `%w`; never swallow; never log-and-
   continue silently in hot paths without a counter.
7. **Keep secrets secret.** No tokens, cookies, or phone numbers in logs or
   docs. Redact in `String()`/`%v` implementations if a type holds them.

---

## 3. Go formatting

- `gofmt` output, enforced by CI on every PR.
- Line width: soft cap 100 columns (gofmt ignores; keep it readable).
- One statement per line; no `if x { ... }` on the same line unless trivial.
- Use `gofumpt`-style preferences where already committed:
  - No blank line between a `)` closing a statement list and the following
    `}` for grouped imports with a comment header.
  - Leading blank lines in blocks are removed.
- Imports are grouped: std → third-party → local, separated by blank lines;
  aliases only when the package name collides (`waEvents "go.mau.fi/whatsmeow/types/events"`).

---

## 4. Naming (Go)

- **Exported = documented.** Unexported = implementation detail.
- Use full words (`client`, not `cli`) in the library's public API. Short
  names (`c`, `id`, `j`) are fine for locals.
- Initialisms stay uppercase: `JID`, `ID`, `URL`, `HTTP`, `API`, not `Jid`,
  `Id`, `Url`.
- Types: `Chat`, `Message`, `MediaSource`. Avoid stutter: the package `ewap`
  must not export `ewap.ClientOptions` — that's `Config`. Multi-word types
  read as a noun (`OutgoingMessage`, `PairQR`).
- Functions: verbs (`Start`, `Stop`, `Send`, `MarkRead`); boolean returns
  named `ok`. Bool params at the end, and prefer options to tri-state bools.
- File names: `snake_case.go`, matched to their main type:
  `client.go`, `eventbus.go`, `translate.go`.
- Keep `api-design.md` as the **naming authority** for public symbols; greppable.

---

## 5. Structure & layout

- One clear responsibility per file. Group by feature (`send.go`, `media.go`,
  `receipts.go`), not by concern-type.
- A type plus its methods lives together. Options and config live near the
  thing they configure.
- Keep exported surfaces in root packages; internals under `internal/`.
- The translator (`internal/ewap/translate.go`) is the **only** place allowed
  to import whatsmeow event types. Keep the dependency arrow pointing from
  internals → ewap→ types/store; never the reverse.

---

## 6. Comments (Go)

- Rule of thumb: **comment why, not what.** If the code doesn't say why it's
  unavoidable, simplify until it does.
- Every exported symbol has a doc comment starting with the symbol name:
  `// SendText delivers a plain-text message and returns its ID.` Follow
  golint/go/comment formatting (first sentence ends with period).
- Portability/implication notes get `// NOTE:`, correctness warnings get
  `// BUG:`, migrated from upstream gets `// FROM whatsmeow` with a why.
- **No "how it works" narration** per line; no `// this function loops` junk.
- AI agents: READ the surrounding file before you comment; your addition must
  match the neighboring cadence and tone.

---

## 7. Errors

```go
var (
    ErrNotConnected = errors.New("ewap: client is not connected")
)

func (c *Client) Send(...) error {
    if c.State() != types.StateConnected {
        return fmt.Errorf("send: %w", ErrNotConnected)
    }
    // ...
}
```

- Sentinel + `%w` for expected conditions (§12 of api-design.md).
- Typed errors only when the caller must branch (e.g. `PairFailed` payload).
- Message text: lowercase start, no trailing period, includes the failing op
  ("send event", "upload media").
- `errors.Is`/`As` everywhere; direct `==` on errors only for sentinels you own.

---

## 8. Concurrency rules

- Ownership pattern: declare an owner; document in a comment near the field:
  ```go
  // mu guards subs, subscribersOpen, dropped.
  mu       sync.RWMutex
  subs     map[*Subscription]struct{}
  ```
- Use `sync.Once` for close-once semantics (bus, subscription channels).
- Prefer `context.Context` over `chan struct{}` for cancellation.
- Avoid `sync.WaitGroup` accrual inside loops that can be interrupted; prefer
  bounded worker pools.
- Never call a user handler while holding the client's write lock; dispatch on
  a dedicated goroutine (see eventbus design).

---

## 9. Logging

- The library logs via `*slog.Logger`; adapters bridge to whatsmeow (`waLog`).
- Levels: `Debug` for dumps/per-event traffic, `Info` for lifecycle,
  `Warn` for recoverable oddities, `Error` for failures with a forged outcome
  (use `logger.LogAttrs` with structured fields: `slog.String("chat", ...)`,
  `slog.Duration`, ...).
- Do not log message *bodies* of real chats at `Info`; at most at `Debug`
  (users' privacy).
- Never log secrets, tokens, or full QR codes.

---

## 10. Config & options

- Functional options for convenience constructors; structs for anything a user
  typically sets twice.
- Zero value must be a sane default. Document the default in the field comment.
- Validate at construction, never mid-flight (fail fast).
- `Config.Options`-style grouping when a config would otherwise exceed ~6
  fields (see `ewap.Config`).

---

## 11. Testing

- Unit tests live next to the code: `client_test.go` tests `client.go`.
- Black-box where possible: `package ewap_test` for exported API, `package ewap`
  only for internals that must stay visible to tests.
- **No network or real WhatsApp in CI.** Use fakes in `internal/whatstest`
  (a minimal `messenger` interface the library depends on). Integration tests
  are manual + smoke (documented in each milestone).
- Table-driven tests with `t.Run` subtests; error cases assert with
  `errors.Is`.
- `-race` is mandatory; run `goleak` in any test that starts goroutines.
- Fuzz targets for parse/normalize paths (implementation-plan §M8).
- Test fixtures are committed; generate real-looking data deterministically,
  never scrape real chats.

---

## 12. Linting

- `golangci-lint` with a `.golangci.yml` at repo root enabling the default
  set plus: `errcheck`, `govet`, `staticcheck`, `ineffassign`, `unused`,
  `mnd` (magic numbers) with exemptions, `gocritic`. CI fails on new issues.
- Enforce `goimports` grouping in lint; keep `gofmt` clean.

---

## 13. Git & commits

- Conventional Commits: `feat:`, `fix:`, `refactor:`, `test:`, `docs:`,
  `chore:`; optional scope `feat(media):`.
- Imperative subject, ≤ 72 chars; body explains **why and implications**, not
  a re-phrase of the diff.
- One logical change per commit; keep the tree green at each commit.
- No force-push; no mid-PR conflict merges; review before rebase.

---

## 14. AI-agent workflow (mandatory for agents)

1. **Read before you write.** Open the file you're about to touch, its
   neighbors, and the relevant doc (`api-design.md` for API, `style-guide.md`
   for style). Never pattern-match from memory only.
2. **Verify the build first.** Run the commands in the milestone you're on
   (`go build ./...`, `go vet ./...`, `go test ./... -race`, then
   `golangci-lint run ./...`) *before* and *after* your change.
3. **Mirror the codebase.** Use its existing helpers/types/patterns. If a type
   already exists, don't reinvent a lookalike.
4. **Check `go.mod` before importing.** A dependency you use must already be
   present or be justified.
5. **Smallest diff.** Prefer editing existing files over adding new ones; if
   you add symbols, keep them in the API doc if public.
6. **Comments: match the surrounding file.** If the file is bare and direct,
   keep yours the same. Never add a comment that just restates the code.
7. **When done:** run the full verification set again, then summarize what you
   changed and the exact commands you ran. Never claim a test passed unless
   you ran it.
8. **Never commit** unless the user asked. If they ask, inspect `git status`,
   `git diff`, and the last commits first (`git log --oneline -10`).

---

## 15. Web UI (Go templates + htmx, `apps/web`)

1. **No build step, no framework.** Pages are `html/template`; interactivity
   is htmx; live updates are SSE; `app.js` stays ≤ ~250 lines. Treat "reach
   for a bundler/framework" as a smell — server partials are the answer.
2. **Server is the source of truth.** Partials re-read the store on every
   swap; there is no client-side model to drift.
3. **Escape everything.** `html/template` auto-escapes; never introduce
   `template.HTML` without a named, vetted field; no inline `<script>` in
   templates.
4. **CSS:** variables only, no `!important`, light/dark via `[data-theme]`.
5. **Verification gate:** every template is parsed and rendered with a fixture
   context in `go test ./apps/web/...`; run the same Go gates as the library.

---

## 16. Review checklist

Public API:

- [ ] Every new exported symbol is in `docs/api-design.md` (or agreed + doc updated).
- [ ] Named exactly as the doc says; zero-arg ergonomics match (options for bools).
- [ ] Doc comment present and accurate.

Correctness:

- [ ] Contexts honored; no leaks (goleak); no data races (`-race` clean).
- [ ] Errors wrapped/typed per §7; no panics reachable from public API.
- [ ] Persistence writes are transactional where multi-row.

Boringness:

- [ ] No new deps without justification; no reflection/unsafe.
- [ ] Complexity is proportional; no cleverness that obscures intent.

Style:

- [ ] gofmt/gofumpt clean; lint clean; tests non-flaky.
- [ ] Comments say why; secrets never logged.