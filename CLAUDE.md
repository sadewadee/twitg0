# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

`twitg0` is a Go library (module `github.com/sadewadee/twitg0`, Go 1.24+) that talks to X/Twitter's internal web API (the one x.com's web app uses) with browser cookies — no API key. It is a port of the Python library [twifork](https://github.com/PawiX25/twifork) (a twikit fork); when behaviour is unclear, twifork is the reference. There is no password login (X retired it): auth is `SetCookies`/`LoadCookies` with `auth_token` + `ct0`, or the unauthenticated `GuestClient`.

## Commands

```bash
go build ./...
go vet ./...
go test ./...                              # all packages, offline
go test -run TestBookmark ./               # single test in the root package
go test ./transaction                      # sub-package
TWITG0_LIVE=1 go test -run TestLive -v .   # live tests against x.com (skipped otherwise)
go run ./examples/impersonate              # compare default vs Chrome-TLS transport on this network
```

Syncing GraphQL query ids / feature flags from upstream (X rotates them):

```bash
git clone https://github.com/PawiX25/twifork /tmp/twifork
python3 tools/sync_upstream.py /tmp/twifork
gofmt -w constants.go endpoints.go && go test ./...
```

`constants.go` and `endpoints.go` are **generated — do not hand-edit**; `UPSTREAM` records the twifork commit last synced. A newly synced endpoint or feature map still needs a Go caller written by hand.

## Architecture

Single flat package `twitg0` at the root, plus two sub-packages:

- **`session` (session.go)** — the shared core embedded by `Client` (client.go) and wrapped by `GuestClient` (guest.go). Owns the transport (`Doer` interface — anything with `Do(*http.Request)`), the cookie store, proxy settings, rate-limit headers, and the transaction-id generator. Key paths:
  - `send` — raw HTTP, no API semantics. Cookies are a flat name→value map attached **only** to x.com/twitter.com hosts (never CDNs); the `Doer` must not follow redirects or keep its own cookie jar — `session` does both.
  - `request` / `get` / `post` — API calls: adds `x-client-transaction-id`, decodes the body, maps errors.
  - `gqlGet` / `gqlPost` — GraphQL wrappers; `variables`/`features` are JSON-encoded into query (GET) or body (POST); the POST `queryId` is taken from the endpoint URL's second-to-last path segment.
  - Base headers come from a `baseHeaders` func set by `Client.headers()` (bearer `Token`, `X-Csrf-Token` from `ct0`, optional `X-Act-As-User-Id`) or the guest equivalent.
- **`transaction/`** — generates the `x-client-transaction-id` header from a per-session key in the x.com home page plus animation data from the web app's signer chunk. It fetches through `session.Fetch` so the handshake uses the same transport/proxy/TLS impersonation. Keys are tied to the session: changing cookies calls `tx.Reset()`; intermittent `ErrNotFound` usually means a stale key → `RefreshTransaction()`.
- **`impersonate/`** — optional `Doer` built on `bogdanfinn/tls-client` that mimics Chrome's TLS ClientHello and HTTP/2 fingerprint, for Cloudflare 403s. Kept separate so the core only depends on `golang.org/x/net`.

Feature files (`tweets_read.go`, `tweets_write.go`, `timelines.go`, `dm.go`, `lists.go`, `communities.go`, `spaces*.go`, `streaming.go`, …) are methods on `*Client` that call `gqlGet`/`gqlPost`/`get`/`post` with endpoint constants from `endpoints.go` and feature maps from `constants.go`.

**Response parsing** works on untyped `map[string]any`/`[]any` trees via helpers in `jsonutil.go` (`dig`, `getStr`, `getInt`, `findFirst`, `lastCursor`, `fatalErrors`, …) rather than structs mirroring X's JSON. Models (`Tweet`, `User`, …) are built from these trees and keep a `Raw` field for unmodelled data.

**Pagination**: list calls return `*Result[T]` (result.go) built with `newResult(items, count, next, prev, fetch)`. Surplus items beyond `count` are buffered and served before the next fetch, so callers use `Next`/`All`, never the cursor directly. End of data is an empty page, not an empty cursor.

**Errors** (errors.go): `*APIError` with a `Kind` sentinel (`ErrUnauthorized`, `ErrTooManyRequests`, `ErrNotFound`, `ErrForbidden`, …) so callers use `errors.Is`; body errors are mapped by `errorFromBody`/`fatalBodyError`, status codes by `statusKind`.

## Testing conventions

Unit tests never hit the network. `fake_test.go` provides `fakeX`, an in-memory x.com implementing `Doer` that also serves the transaction handshake pages:

```go
c, fx := newTestClient(t)                // Client wired to fakeX, cookies set
fx.on("/Bookmarks?", `{"data":...}`)      // substring of "METHOD URL"; later registrations win
fx.onStatus(match, 429, body); fx.onFunc(match, fn)
call := fx.last("/CreateBookmark")        // inspect Method/URL/Header/Body/Query of the request sent
```

Live tests (`live_test.go`) are gated on `TWITG0_LIVE=1`. Some endpoints are blocked by Cloudflare from certain networks (e.g. `UserByRestId` → `ErrForbidden`); live tests log rather than fail on that.

## Gitignored

`cookies.json`, `.env` — real credentials live there; never commit them.
