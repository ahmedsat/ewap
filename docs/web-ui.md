# ewap web UI — full design & build plan

**Status:** design + plan · **Consumer of:** the ewap library
(`api-design.md`) · **Lives in:** `apps/web`

**One process, no build step.** The web UI is server-rendered Go
(`html/template`) with a little **htmx** for interactivity and **SSE
(server-sent events)** for live updates. There is no Node, no React, no
bundler — you build one Go binary and it *is* the app.

---

## 1. Product goals

- **Pair, browse, and chat** from any browser: "WhatsApp Web, but mine."
- **Boring and robust:** state survives reloads; messages arrive live; sending
  never feels dropped.
- **Personal-first:** one device, one user. Multi-account is out of scope for v1.
- **Deployable three ways:** localhost for personal use; behind a reverse
  proxy on a VPS; embedded in a desktop shell later.

**Non-goals (v1):** calls (audio/video), communities/newsletters, i18n
(English only), a mobile app.

---

## 2. Architecture

```
 Browser                        Backend process (Go)                   WhatsApp
 ┌──────────────────┐  GET /    ┌────────────────────────────┐   ws   ┌───────────┐
 │ html + htmx + JS │ ────────▶ │ net/http (Go 1.22 mux)     │  ◀──── │ whatsmeow │
 │  (no build step) │  HTML     │  html/template + partials  │        │ /ewap lib │
 │                  │ ◀──────── │  SSE hub (/api/v1/events)  │        └─────┬─────┘
 │                  │  partials │  auth.go, media.go          │              │
 │ EventSource ◀────│ SSE push  └─────────────────────────────┘      ┌───────▼───────┐
 └──────────────────┘                                                │ store: SQLite │
                                                                     └───────────────┘
```

Rationale:

- **Server-rendered pages** mean the model (ewap's store) is the single source
  of truth; there is no client state to keep in sync, and reloads are free.
- **htmx** (~14 kB, vendored) drives every interactive element with ordinary
  HTML attributes — no JS framework, no virtual DOM, no npm tree.
- **SSE** is the live lane: WhatsApp events are one-directional pushes, which
  is exactly what SSE is designed for. It is plain HTTP with
  `content-type: text/event-stream` and works behind every reverse proxy —
  better than WebSocket here because we never need to push *up*.
- The **same Go binary** embeds templates + static assets via `embed.FS`,
  so deploy = copy one file.

---

## 3. Backend design (`apps/web`)

### 3.1 Module layout

```
apps/web/
  go.mod                     (module github.com/ahmedsat/ewap/apps/web; requires root lib via relative replace)
  cmd/server/main.go         flags: -addr, -token, -store, -media, -dev
  internal/
    http/
      server.go              mux wiring, middleware chain
      routes.go              all routes (HTML partials + /api/v1 JSON)
      render.go              template parsing + render helpers (embed.FS)
      auth.go                token cookie + CSRF header guard
      media.go               avatar endpoint, media proxy/cache+stream
    sse/
      hub.go                 subscriber registry + broadcast
      protocol.go            event-stream formatting
    pair.go                  pairing session manager (QR/status)
  ui/
    templates/*.html         page templates + partials (see §4)
    static/
      htmx.min.js            vendored (pinned version, checksum noted)
      app.css
      app.js                 tiny EventSource glue, ~150 lines
```

### 3.2 Routes

Two families: **HTML partials** (what the browser swaps) and **JSON** under
`/api/v1` (what CLI/TUI/desktop reuse).

**Pages & partials**

| Method & path | Purpose | Returns |
|---|---|---|
| `GET /` | shell: pairing screen, or chat list + conversation | full layout |
| `GET /partials/chats` | chat list (rail) | partial |
| `GET /partials/conversation/{jid}` | message thread + composer | partial |
| `GET /partials/messages/{chat}/{id}` | single bubble (append on live msg) | partial |
| `GET /partials/history/{chat}/{id}` | edit-history sheet | partial |
| `GET /partials/settings` | settings pane | partial |

**Actions** (htmx forms; responses are small partials or `204`)

| Method & path | Purpose |
|---|---|
| `POST /actions/pair/open` | start QR pairing session → returns QR partial |
| `POST /actions/pair/code` | pairing-code flow → returns code partial |
| `POST /actions/send` | send text/media → returns composed bubble partial |
| `POST /actions/read` | mark read → badges partial |
| `POST /actions/typing` | typing indicator |
| `POST /actions/react` | toggle reaction |
| `POST /actions/revoke` | delete for everyone |
| `POST /actions/edit` | edit text → returns updated bubble partial |
| `POST /actions/logout` | logout → redirect to `/` |

**JSON API** (unchanged from the earlier design, kept for programmatic use)

```
GET  /api/v1/state
POST /api/v1/start | stop
GET  /api/v1/chats, /api/v1/chats/{jid}, /api/v1/chats/{jid}/messages
GET  /api/v1/contacts, /api/v1/contacts/{jid}
GET  /api/v1/media/{chat}/{id}             → bytes (cached, cookie-auth)
GET  /api/v1/media/{chat}/{id}/thumb
GET  /api/v1/chats/{jid}/avatar
GET  /api/v1/healthz
GET  /api/v1/events                       → SSE stream (§6)
```

All errors → `{"error":{"code":"...","message":"...","retryable":bool}}`.
`{jid}` is the URL-encoded server suffix, e.g. `12345%40s.whatsapp.net`.

### 3.3 Middleware chain

```
auth(cookie) ─▶ request_log ─▶ recover ─▶ mux(routes)
                       └─ ratelimit (per-IP, only /pair, /start, /stop)
```

- If `-token` set, require the `sid` cookie (HttpOnly, SameSite=Lax) set by
  `/login`; CSRF via `X-CSRF` header on non-`GET`. On localhost the token is a
  random value printed to console at boot.
- `recover` returns an HTML error partial for page requests, JSON for `/api/v1`.

### 3.4 Pairing

A pairing session survives tab reloads: `pair/open` spawns a session in
`pair.go` subscribed to `ewap.SubscribePairQR`; frames fan out over the SSE hub
(`event: qr`) and also render into the QR partial. The page flips to the chat
list when SSE delivers `event: state` with `to: connected`.

---

## 4. Templates & static assets (`apps/web/ui`)

### 4.1 Template tree

```
templates/
  layout.html        base: <head> (htmx, app.css), <body> slots, SSE connect
  index.html         route shell: pairing OR (chats rail + conversation)
  pairing.html       QR canvas + "use pairing code" toggle + status
  part_chats.html    rail: search box, pinned, unread badges, menu
  part_thread.html   message list (grouped by day) + composer + load-older
  part_message.html  one bubble: text/media/sticker/system + ticks + menu
  part_history.html  edit-history sheet
  part_settings.html server/version/media-cache/logout
```

`part_*.html` files are partials; `layout.html` and `index.html` are pages.
The QR is rendered server-side (plot `PairQR.Code` into a PNG data URL, e.g.
via `rsc.io/qr`) so the page stays framework-free.

Templates are plain `html/template` — no external template engine. Partials
are rendered server-side; htmx swaps them in.

### 4.2 The few moving parts in `app.js`

Keep it tiny; everything else is htmx:

```js
// app.js — ~150 lines. One EventSource; dispatch by SSE event type.
const es = new EventSource("/api/v1/events");

function refetchPartials() {                      // cheap, idempotent
  htmx.ajax("GET", "/partials/chats", { target: "#chats", swap: "innerHTML" });
}

es.addEventListener("state",  (e) => applyState(JSON.parse(e.data)));
es.addEventListener("qr",     (e) => drawQR(JSON.parse(e.data)));        // data URL → <img>
es.addEventListener("message",(e) => {
  const m = JSON.parse(e.data);
  if (activeChat(m.chat)) appendBubble(m);        // fetch /partials/messages/... and insert
  else refetchPartials();
});
es.addEventListener("updated",(e) => { const m = JSON.parse(e.data); replaceBubble(m); refetchPartials(); });
es.addEventListener("revoked",(e) => { ... replaceBubble with deleted chip; ... });
es.addEventListener("receipt",(e) => { ... tick icons; refetchPartials(); });
es.addEventListener("typing",  (e) => { ... typing bar; ... });
es.addEventListener("presence",(e) => { ... header last-seen; ... });
es.addEventListener("group",  () => refetchPartials());
es.addEventListener("contact",() => refetchPartials());
es.addEventListener("hist_sync",(e) => { ... progress bar; ... });

es.addEventListener("error", () => {            // backoff; refetch state on reconnect
  es.close();
  setTimeout(() => location.reload(), 2000);    // simplest reliable recovery
});
```

Rules: `app.js` never owns data — it asks the server for the correct partial
and inserts it. If a handler grows past ~10 lines, the logic belongs in a
template/endpoint instead.

### 4.3 htmx idioms used

```html
<!-- chat list item: load conversation into the right pane; push URL -->
<div class="chat" hx-get="/partials/conversation/{{.JID}}" hx-target="#conversation"
     hx-swap="innerHTML" hx-push-url="/c/{{.JID}}">
  <span class="name">{{.Name}}</span>
  {{if .Unread}}<span class="badge">{{.Unread}}</span>{{end}}
</div>
```

```html
<!-- composer form: append the new bubble, then reset the textarea -->
<form hx-post="/actions/send" hx-target="#messages" hx-swap="beforeend"
      hx-on::after-request="this.reset()" hx-disabled-elt="button[type=submit]">
  <input name="chat" type="hidden" value="{{.JID}}">
  <textarea name="text" required></textarea>
  <button>Send</button>
</form>
```

```html
<!-- live bubble target lives in the thread partial -->
<div id="messages" aria-live="polite">
  {{range .Messages}} {{template "part_message" .}} {{end}}
</div>
```

---

## 5. Screens & UX flows

### 5.1 Onboarding / pairing

`GET /` with `StateNew|Disconnected` shows a "Start session" form →
POSTs `/actions/pair/open` → QR partial (an `<img>` fed by `event: qr`
payloads). "Use pairing code" toggles a phone field → `POST /actions/pair/code`
returns the code partial. On `event: state`+connected → htmx swaps the shell to
the chat list.

### 5.2 Chat list (rail)

Search box filters via `GET /partials/chats?q=` (debounced with `hx-trigger="keyup changed delay:200ms"`).
Pinned first, unread badges, last-message preview + time. Right-click/“⋯” menu:
mute, archive, clear. Live additions: `event: message` refetches the rail so
new chats sort in.

### 5.3 Conversation

- Header: avatar, name, member count / last-seen; typing bar when
  `event: typing` arrives.
- Messages: day chips; outbound right with delivery ticks
  (✓, ✓✓, read-blue); inbound left with avatar. Edited bubbles carry an
  "edited" indicator → context menu → `/partials/history/{chat}/{id}` sheet
  listing every prior version (backed by `Message.EditHistory`).
- Attach menu → file input; uploads via multipart to `/actions/send` with a
  progress bar (SSE `event: media`, or htmx `htmx-upload-progress`).
- Long-press / “⋯” menu on a bubble: react, edit, copy, delete-for-everyone,
  quote (reply chip in composer).

### 5.4 Media viewer

Images open in a lightbox (plain CSS + the bubble's `<img href>`); video/audio
uses native `<video>`/`<audio>`. Bytes stream from `/api/v1/media/...`.

### 5.5 Settings

Pane swapped into the right rail: logout (confirmation), media cache size,
about/version.

---

## 6. SSE protocol

`GET /api/v1/events` returns `text/event-stream`. Event names match the ewap
event kinds; payloads are the JSON form of the ewap events.

```text
: keepalive (every 25 s)
retry: 1500

event: state
data: {"from":"connecting","to":"connected","reason":null}

event: message
data: {"id":"3A0b9...","chat":"12...@s.whatsapp.net","body":"hey","type":"text", ...}

event: receipt
data: {"chat":"12...@s.whatsapp.net","sender":"...","ids":["..."],"status":"read","ts":1727000000}

event: typing
data: {"chat":"...","sender":"...","typing":true}

event: qr
data: {"data_url":"data:image/png;base64,...","index":0,"count":8}

event: hist_sync
data: {"total":2000,"synced":300,"done":false}
```

`event:` names and their JSON payloads mirror the mapping table in
`api-design.md` §14, serialized 1:1. The hub fans one `ewap.Subscription` to
all connected tabs. No historical replay: on reconnect the page refetches
`/partials/chats` + the active thread, exactly like a reload.

---

## 7. Media serving details

- `GET /api/v1/media/{chat}/{id}` → `Message.Download` → `DownloadToCache`;
  serve with stored mime, `Cache-Control: private, max-age=604800`, `ETag` on
  message ID.
- Thumbnails from `Media.Thumbnail`; avatars cached under the contact record.
- Security: cookie-auth required (no hot-linking); stored mime is trusted over
  anything the client claims; HTML/SVG served as `application/octet-stream`;
  `X-Content-Type-Options: nosniff` everywhere.

---

## 8. Auth & deployment

- Dev/localhost: default `-addr 127.0.0.1:8080`; random `-token` printed to
  console; one-time login page sets the `sid` cookie (HttpOnly, SameSite=Lax)
  + CSRF header. Omit `-token` to skip ceremony on loopback.
- LAN/VPS: run behind a reverse proxy (Caddy/nginx) with TLS; `-allow-lan`
  with a fixed `-token`. Terminate TLS at the proxy before cookies are sent.
- Hardening (always): cookie flags, CSRF on non-GET, per-IP rate limit on
  auth/pair, request cap ≤ `MaxUploadSize + 1 MiB`, server timeouts
  (`ReadHeaderTimeout`, `IdleTimeout`), single-flight on avatar/media cache.

---

## 9. Frontend engineering standards

1. **No build step.** Templates are `html/template`; assets are vendored
   static files. If you find yourself reaching for a bundler, you're over-building.
2. **Minimal JS.** `app.js` stays ≤ ~250 lines; logic that would grow it moves
   into a server partial/endpoint. New JS must have a one-line "why" comment.
3. **Server is the source of truth.** Partials re-read the store on every swap;
   no client-side model, no stale caches.
4. **Escape everything.** `html/template` auto-escapes; never inject `template.HTML`
   without an explicit `GOODINPUT` marker of the field being vetted.
5. **Accessibility floor:** focus moves with navigation, `aria-live` on the
   message list, keyboard shortcuts (`j/k` navigate, `/` focus composer, `Esc`
   close overlays), labels on all inputs.
6. **Testing = Go.** Every template is parsed and rendered with a fixture
   context in `go test` (catches missing fields/escaping bugs). No browser
   test framework.
7. **No inline `<script>`** in templates; CSP-friendly attribute styles only.

---

## 10. Build & run

```sh
# Run (dev: localhost, hot-reload templates from disk)
go run ./apps/web/cmd/server -dev -addr 127.0.0.1:8080 -store ~/.ewap/web.db

# Production build (single binary, embeds everything)
go build -o bin/ewap-web ./apps/web/cmd/server
./bin/ewap-web -store ~/.ewap/web.db
```

`-dev` serves `apps/web/ui` from disk (edit-and-refresh); the production
binary serves the `embed.FS` copy.

---

## 11. Milestones & acceptance criteria

### W1 — Server shell (lib M0–M2)

- `server.go` boots, `healthz`, `/`, template parsing + `embed.FS`, auth
  middleware (cookie + CSRF), JSON `/api/v1/state`.
- **Done when:** `curl /healthz` = 200; token login sets a working cookie;
  `GET /` renders the shell; every template parses (render-check test green).

### W2 — Pairing (lib M2–M3)

- `pair/open` + SSE `event: qr`/`state`/`pair_success`/`pair_failed`;
  QR partial renders frames; pairing-code fallback works; auto-redirect to
  chat rail on `state: connected`; reload mid-pair resumes.
- **Done when:** phone scans → chat list appears; `event` stream tests pass
  (canned `Subscription` → expected event names/payloads).

### W3 — Chat list + offline history (lib M6)

- `/partials/chats`, search filter; unread badges update live via
  `event: message`/`receipt` refetches; rail restores instantly on reload.
- **Done when:** after any live message, the rail re-sorts and badges update;
  reload renders from the store without network.

### W4 — Conversation + live receive (lib M3–M4)

- `/partials/conversation`, `/partials/messages`; live append, day chips,
  receipts/typing render live; read-only (no send yet).
- **Done when:** friend's message shows within ~300 ms; SSE drop/reload does
  not duplicate or lose bubbles.

### W5 — Sending (lib M4)

- Composer: text, reply chip, `@mentions`; htmx form appends the bubble
  optimistically (pending tick) then reconciles with `receipt` events; errors
  surface inline with retry.
- **Done when:** send from keyboard and paste works; tick states match server
  receipts.

### W6 — Media (lib M5)

- Attach/paste via multipart → progress → bubble appears; images open in
  lightbox; video/audio play inline; avatar + thumbnails cached.
- **Done when:** 20 MiB image uploads with visible progress and renders; a
  received video plays without reload.

### W7 — Interactions & polish (lib M7)

- Reactions (live add/remove), edit → "edited" marker, delete-for-everyone,
  typing out (from browser to phone too), group header + member count,
  settings/logout; **edit-history sheet** (`/partials/history`).
- **Done when:** reaction/edit from phone appears live; edit-history lists
  prior bodies; logout → pairing screen.

### W8 — Hardening

- `httptest` on every handler; rate-limit + cookie/CSRF tests; SSE hub
  concurrency test (`-race`); media cache eviction test; `goleak` on the
  server process (no goroutine escapes after `stop`).

---

## 12. Rounding out the "full-blown" feel

- **Search over message text** (server `LIKE` on `messages.body`, debounced
  htmx partial).
- **Emoji autocomplete** from a small embedded set (a `<datalist>`, no service).
- **Keyboard shortcuts** panel (`?`).
- **Light/dark theme** via `[data-theme]` CSS variables.
- **Scheduled messages** surfacing `WithSchedule`.
- PWA/branding polish deferred; not needed for v1 of a personal tool.

Stretch items are checkboxed in this doc when shipped.

---

## 13. Reuse for other frontends

The SSE/partial layer being plain HTTP makes it reusable:

- A **CLI** can call the JSON `/api/v1` surface directly, or consume
  `/api/v1/events` for "live tail" output.
- A **TUI** reuses the same JSON + SSE; only the *renderer* differs.
- A **desktop** shell (Tauri/`webview`) points a window at `127.0.0.1:8080`
  and reuses the embedded templates as a packaged first tab — no rebuild.