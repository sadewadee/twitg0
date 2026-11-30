# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

`twitg0` is a Go library (module `github.com/sadewadee/twitg0`, Go 1.26+: the oldest release Go still patches; CI runs `oldstable` and `stable` with `GOTOOLCHAIN=local`) that talks to X/Twitter's internal web API (the one x.com's web app uses) with browser cookies — no API key. Auth is `SetCookies`/`LoadCookies` with `auth_token` + `ct0`, or a guest `Client` from `NewGuest`. The `login` package ports the onboarding login flow 1:1 (goja runs the ui_metrics script; kept in its own package for that dependency), but X answers it with code 366, so it ends in `ErrLoginRetired`.

## Commands

```bash
go build ./...
go vet ./...
go test ./...                              # all packages, offline
go test -run TestBookmark ./bookmarks      # single test in one package
TWITG0_LIVE=1 go test -run TestLiveGuest -v .                     # guest live tests against x.com
TWITG0_COOKIES=cookies.json go test -run TestLiveAccount -v .     # read-only live tests with a logged-in account
go run ./cmd/twitg0 check                  # compare default vs Chrome-TLS transport on this network
govulncheck ./... && staticcheck ./...     # CI's security job; run them with the latest Go first on PATH
```

Syncing GraphQL query ids / feature flags (X rotates them) from the reference checkout described in the docstring of `tools/sync_upstream.py`:

```bash
python3 tools/sync_upstream.py /path/to/checkout
gofmt -w internal/api && go test ./...
```

Then check nothing is left behind: `python3 tools/coverage.py /path/to/checkout` maps every endpoint, feature map, exception, class member and module-level function of the reference onto its Go counterpart (parsing only, never executing it) and exits 1 on anything missing; `--markdown FILE` writes the full map. New members go into `CLIENT_MAP`/`MAP`/`FUNCTIONS`, `INTERNAL` (implemented but unexported), or `EXCLUDED` (with a reason; the goal is none) in that script.

`internal/api/constants.go` and `internal/api/endpoints.go` are **generated — do not hand-edit**; `UPSTREAM` records the reference commit last synced. A newly synced endpoint or feature map still needs a Go caller written by hand.

## Architecture

One package per area, layered so nothing imports upward:

- **`twitg0` (root)** — only the public `Client` (logged-in via `New`, guest via `NewGuest` + `Activate`), options, `Result[T]` and the error sentinels. `Result`, `APIError`, `Doer`, `Option` and the `Err*` vars are aliases of `internal/core`.
- **Feature packages** — `tweets`, `users`, `timelines`, `search`, `media`, `geo`, `bookmarks`, `lists`, `communities`, `dm`, `notifications`, `trends`, `streaming`, `spaces`. Calls are plain functions `pkg.Func(ctx, c *twitg0.Client, ...)`. Import order: `media`, `geo`, `users` → `tweets` → everything else. Shared models live where they are defined (`users.User`, `tweets.Tweet`, `media.Media`, `geo.Place`), so a model only has methods for its own package's calls (`u.Follow`, `t.Favorite`); cross-package shortcuts would be import cycles. Each exposes `Parse`/`ParseV11` so other packages can build its models from raw JSON.
- **`spaces/voice`** — WebRTC audio of Spaces: `JanusClient` (X's Janus videoroom gateway over HTTP long-poll), `Session` (a pion/webrtc peer connection; non-trickle, so local descriptions wait for ICE gathering) and `Speak` / `Host` / `Listen` on top of `spaces.Spaces`. Kept out of `spaces` so only programs that use it link pion. ICE gathering defaults to `DefaultSettingEngine` (UDP4, skipping docker/br-/veth/... interfaces: on hosts with hundreds of them negotiation otherwise times out); every entry point takes a `SettingEngine` to narrow it further. Tests negotiate for real against a fake gateway whose media side is a local pion peer, both pinned to loopback (`loopback()` in voice_test.go) so they do not depend on the host's network.
- **`captcha`** — account unlock: parses `x.com/account/access`, solves its FunCaptcha through a `Solver` (`Capsolver` built in) and submits it. `captcha.Use` installs it with `core.Session.SetUnlocker`; `Request` then answers code 326 by unlocking once (`Call.NoUnlock` keeps the unlock's own requests out of it), restoring the cookies and repeating the call. The root never imports it. `internal/uimetrics` (goja mock DOM) solves the ui_metrics script for it and for `login`.
- **`internal/core`** — `Session`: transport (`Doer`), host-scoped cookie store, guest token, delegation, proxy, rate-limit headers, `x-client-transaction-id`. Feature packages reach it with `core.From(c)`; the root registers that accessor in `init`, so the plumbing never shows on the public `Client`. Key methods:
  - `Send` — raw HTTP, no API semantics. Cookies are attached **only** to x.com/twitter.com hosts (never CDNs); the `Doer` must not follow redirects or keep its own cookie jar.
  - `Request` / `Get` / `Post` — API calls: transaction id, body decoding, error mapping. `Request` (retry.go) wraps one attempt (`request`) with the `Retry` policy and `WithDelay` pacing: GET-only backoff on 5xx/408/dropped connections, 429 waits only within `MaxRateLimitWait` (any method), guest token renewal on code 239. Writes are never repeated after a server error.
  - `GQLGet` / `GQLPost` — GraphQL; `Vars` are JSON-encoded into the query (GET) or body (POST); the POST `queryId` comes from the endpoint URL's second-to-last path segment. `Mutate` and `SearchTimeline` wrap the two shared patterns.
  - `Ext(key, make)` — per-account state for feature packages (the `spaces` handle caches its Periscope login there); `SetCookies` / `ClearCookies` drop it along with the memoised user id and transaction keys.
- **Sessions and pools (root)** — `SaveSession`/`LoadSession`/`NewFromSession` persist `core.State` (cookies, UA, language, proxy, user id, act-as; versioned JSON, 0600, atomic rename); `ParseCookies` also reads a session file. `Pool` (pool.go) round-robins `Do(ctx, f)` over clients, rests a throttled one until `x-rate-limit-reset` (else `Cooldown`), takes a broken session out of service, and returns other errors untouched; `ErrPoolExhausted` wraps the last failure. The CLI's `loadClients` (cmd/twitg0/accounts.go) turns `--session` / `--account` (repeatable, serve only) / `--cookies` / guest into clients and saves sessions back; `serve` always runs over a Pool.
- **`internal/jsonx`** — `Decode` plus path helpers (`Str`, `Int`, `Map`, `Slice`, `FindFirst`, `LastCursor`, …). Responses are walked as `map[string]any` trees, not bound to structs; models keep the tree as `Raw`. `Decode` records each object's key order in a side table (weak-pointer keyed), so `FindAll`/`FindFirst` follow document order.
- **`internal/api`** — generated endpoint URLs and feature maps.
- **`transaction/`** — generates `x-client-transaction-id` from a per-session key in the x.com home page plus the signer chunk's animation data, fetched through the session's own transport. Changing cookies resets it; intermittent `ErrNotFound` usually means a stale key → `Client.RefreshTransaction()`.
- **`cmd/twitg0`** — the CLI (stdlib `flag`, no extra deps). `run(ctx, args, out, errOut, extra...)` takes extra client options so tests plug in `fakex`; the whole command line is validated before any request goes out. Release binaries are cross-compiled with `CGO_ENABLED=0` and `-X main.version=<tag>`. `serve.go` is the REST bridge: stable JSON shapes (not X's `Raw`), error → status mapping, bearer token, guest re-activation; pages return `Items` plus `Result.Buffered()` because the cursor points past both. `openapi.yaml` is embedded and must match `apiRoutes` (`TestSpecCoversRoutes` enforces it). The search routes take account filters (parsed into `users.Filter`, the same predicates Go callers use); with filters on, `collectFiltered` reads up to `filterPageBudget` X pages per request and reports `filtered_out`. User objects carry the prospecting fields from `users/prospect.go` (`Website`, `Emails`, `IsBusiness`...). `space.go` holds the `space` subcommands and the Space REST shape; `space` runs outside the global timeout (hosting lasts as long as the audio) and `hostSpace` is a seam tests replace, since `voice.Host` negotiates WebRTC. Audio is Ogg/Opus read by `voice.ReadOggOpus` (own page/lacing parser: pages carry several packets) and paced by `voice.PlayOgg`.
- **`impersonate/`** — optional `Doer` on `bogdanfinn/tls-client` mimicking Chrome's TLS ClientHello and HTTP/2 fingerprint, for Cloudflare 403s. Kept separate so the core only depends on `golang.org/x/net`.

**Pagination**: list calls return `*twitg0.Result[T]` built with `core.NewResult(items, count, next, prev, fetch)`. Surplus items beyond `count` are buffered and served before the next fetch, so callers use `Next`/`All`, never the cursor directly. End of data is an empty page, not an empty cursor.

**Errors**: `*APIError` with a `Kind` sentinel (`ErrUnauthorized`, `ErrTooManyRequests`, `ErrNotFound`, `ErrForbidden`, …) so callers use `errors.Is`; body errors are mapped by `core.ErrorFromBody` / `core.FatalBodyError`, status codes by `core.StatusKind`. X error codes map to specific sentinels in `errorCodeKinds` (`ErrAutomated` 226, `ErrActionLimit`, `ErrAlreadyDone`, `ErrProtected`, …), each wrapping a broad kind; for an HTTP error `core.CodeKind` only narrows the status's kind, never replaces it. `IsThrottled` / `IsSessionProblem` classify errors for callers.

## Testing conventions

Unit tests never hit the network. `internal/fakex` is an in-memory x.com implementing `Doer` that also serves the transaction handshake pages:

```go
c, fx := fakex.NewClient(t)               // logged-in Client wired to a fake; fakex.NewGuestClient for guests
fx.On("/Bookmarks?", `{"data":...}`)      // substring of "METHOD URL"; later registrations win
fx.OnStatus(match, 429, body); fx.OnFunc(match, fn)
call := fx.Last("/CreateBookmark")        // inspect Method/URL/Header/Body/Query of the request sent
```

Response builders used by several packages' tests (`fakex.UserJSON`, `fakex.TweetReadResultJSON`, `fakex.BlcTimeline`, …) live in `internal/fakex/fixtures.go`. Root tests are the external package `twitg0_test`, since `fakex` imports the root.

Live tests are opt-in: `live_test.go` (guest) on `TWITG0_LIVE=1`, `live_account_test.go` (logged in, read-only: never posts, likes or follows) on `TWITG0_COOKIES=<cookie export>`, with pauses between calls. Some endpoints are blocked by Cloudflare from certain networks (e.g. `UserByRestId` → `ErrForbidden`); live tests log rather than fail on that.

## Docs

User guides live in `docs/` (getting started, sessions and accounts, best practices, errors, REST API, CLI, transport) and are linked from the README. Keep them in step with the code: a new sentinel error goes in `docs/errors.md`, a new flag in `docs/cli.md`, a new route in `docs/rest-api.md` and `cmd/twitg0/openapi.yaml`.

## Gitignored

`cookies.json`, `.env` — real credentials live there; never commit them.
