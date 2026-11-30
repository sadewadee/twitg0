# twitg0

**X (Twitter) from Go. No API key.**

twitg0 speaks the same internal API the x.com web app does, so anything you can do in a browser tab you can do from a Go program — search, timelines, tweets, DMs, lists, bookmarks, communities, trends — with nothing but the cookies of a logged-in session.

It keeps up with X as it is today — most importantly the `x-client-transaction-id` handshake the web API now requires.

```go
client, _ := twitg0.New()
client.LoadCookies("cookies.json") // auth_token and ct0 are enough

page, err := search.Tweets(ctx, client, "golang", search.Latest, 20, "")
for err == nil && page.Len() > 0 {
    for _, t := range page.Items {
        fmt.Println(t.User.ScreenName, t.FullText)
    }
    page, err = page.Next(ctx)
}
```

## Documentation

Guides in [`docs/`](docs/README.md): [getting started](docs/getting-started.md), [sessions and accounts](docs/sessions-and-accounts.md), [best practices](docs/best-practices.md), [errors](docs/errors.md), [REST API](docs/rest-api.md), [command line](docs/cli.md), [Spaces](docs/spaces.md), [transport](docs/transport.md). API reference on [pkg.go.dev](https://pkg.go.dev/github.com/sadewadee/twitg0).

## Install

```bash
go get github.com/sadewadee/twitg0
```

Go 1.26 or newer — the releases Go still patches. Build `twitg0 serve` with the latest patch release, since most security fixes land in `net/http`. The core imports one module outside the standard library (`golang.org/x/net`, for HTML parsing); uTLS is only compiled in if you import `twitg0/impersonate`.

## Command-line tool

Every release ships a `twitg0` binary for Linux, macOS and Windows (amd64 and arm64) on the [releases page](https://github.com/sadewadee/twitg0/releases) — download, unpack, run. With Go installed, `go install github.com/sadewadee/twitg0/cmd/twitg0@latest` works too.

```bash
twitg0 user golang                              # profile (guest, no account needed)
twitg0 tweet https://x.com/jack/status/20       # one tweet, by id or URL
twitg0 timeline -n 5 golang                     # a user's latest tweets
twitg0 --cookies cookies.json search -n 10 go   # search needs a logged-in session
twitg0 check                                    # which transport x.com lets through here
```

`--json` prints what X sent instead of a summary; `--chrome` uses the `impersonate` transport; `--proxy` takes an `http://` or `socks5://` URL.

### REST API for other languages

`twitg0 serve` turns the client into a small REST API with an OpenAPI 3 spec, so programs in any language can use it — call it directly or generate a client from the spec.

```bash
twitg0 serve                                   # guest, on 127.0.0.1:8080
twitg0 --cookies cookies.json serve --token s3cret --addr :8080
```

| Route | |
| --- | --- |
| `GET /v1/users/{screen_name}` | profile |
| `GET /v1/users/{screen_name}/tweets` | latest tweets (`count`, `cursor`) |
| `GET /v1/tweets/{id}` | one tweet |
| `GET /v1/search/tweets?q=` | search tweets (`product=latest\|top\|media`; needs `--cookies`) |
| `GET /v1/search/users?q=` | search accounts (needs `--cookies`) |
| `GET /v1/spaces/{id}`, `/v1/spaces/{id}/stream`, `/v1/spaces/search?q=` | a Space, its HLS URL, Space search |
| `GET /docs`, `GET /openapi.yaml` | Swagger UI and the spec |

Both search routes take account filters (`min_followers`, `min_account_age_days`, `min_follow_ratio`, `has_bio`, `has_website`, `has_email`, `exclude_default_avatar`, `exclude_automated`, `business_only`), and every user object carries `website` (the real address behind the t.co link), the `emails` in the bio, and `is_business` / `is_automated` flags — see [REST API](docs/rest-api.md#account-filters). Add `raw=true` to get the payload X sent alongside the summary. Errors are JSON (`{"error": {"code": "not_found", ...}}`) with matching status codes; a rate limit answers 429 with `Retry-After`. The server binds to localhost by default; it uses your X account, so set `--token` (or `TWITG0_TOKEN`) before exposing it. An expired guest token is renewed on its own.

## Versioning

Releases follow [semantic versioning](https://semver.org). While the major version is 0 the API is still settling: a minor bump (`v0.2.0`) may change signatures, a patch bump (`v0.1.1`) only fixes. Pin a version with `go get github.com/sadewadee/twitg0@v0.1.0`.

## Why Go

- **One static binary.** No Python runtime, no virtualenv, no `lxml` wheels on the server.
- **Concurrency without ceremony.** A `Client` is safe to share between goroutines; every call takes a `context.Context`.
- **Typed results.** `*tweets.Tweet`, `*users.User`, `*twitg0.Result[T]` — and `Raw` is always there when X ships a field we have not modelled yet.
- **Errors you can branch on.** `errors.Is(err, twitg0.ErrTooManyRequests)`, then `err.(*twitg0.APIError).RateLimitReset()`.

## Log in with cookies

X retired the password login flow for plain HTTP clients (it now needs a token produced by obfuscated in-page JavaScript). The `login` package still drives the old flow — identifier, password, email/SMS codes, TOTP — but X answers it with code 366, so it ends in `ErrLoginRetired`. Log in once in a browser, export the cookies, reuse them:

```go
client.SetCookies(map[string]string{"auth_token": "...", "ct0": "..."})
// or a file: a flat {"name": "value"} object, or a browser / Playwright /
// EditThisCookie export (a list of {name, value} objects)
client.LoadCookies("cookies.json")

if ok, _ := client.IsLoggedIn(ctx); !ok {
    log.Fatal("cookies are stale - export them again")
}
```

Cookies are only ever sent to `x.com` / `twitter.com` hosts; media CDNs never see them.

## Keep the session, use several accounts

`SaveSession` writes the cookies together with the user agent, language, proxy and account id — what X sees should stay stable for an account — and `LoadSession` picks it all up again. Save after a run: X refreshes cookies as it goes.

```go
client.SaveSession("gopher.json")                 // 0600, replaced atomically
client, err := twitg0.LoadSession("gopher.json")  // opts given here override the saved ones
```

A `Pool` spreads reads over several accounts. When X throttles one, it rests until the limit lifts (or `Pool.Cooldown`) and the call moves on; an account whose session broke is taken out of service. Writes belong to one account: make them with that account's client.

```go
pool := twitg0.NewPool()
pool.Add("main", mainClient)
pool.Add("backup", backupClient)
err := pool.Do(ctx, func(c *twitg0.Client) error {
    page, err = search.Tweets(ctx, c, "golang", search.Latest, 20, "")
    return err
})
// errors.Is(err, twitg0.ErrPoolExhausted) when every account is resting or broken
```

The CLI keeps named accounts (in `$TWITG0_HOME`, by default under the user config directory) and saves refreshed cookies back after each run:

```bash
twitg0 account add main cookies.json        # checks the cookies, then saves the session
twitg0 --account main search golang
twitg0 --account main --account backup serve # serve rotates over both; /healthz shows their state
```

## No account? Use the guest client

```go
guest, _ := twitg0.NewGuest()
guest.Activate(ctx)
user, _ := users.GetByScreenName(ctx, guest, "golang")
tweet, _ := tweets.GetByID(ctx, guest, "20", "")
```

A guest client is an ordinary `*twitg0.Client`; X only lets it read public profiles and tweets.

## Pagination

Every list call returns a `*Result[T]`. Call `Next` — do not feed `NextCursor` back yourself: X routinely returns more items than asked for, the surplus is buffered in the `Result`, and the cursor already points past it.

```go
for tweet, err := range page.All(ctx) { // walks every page
    ...
}
```

Stop on an empty page, not on an empty cursor.

## Errors

| `errors.Is(err, ...)` | Meaning |
| --- | --- |
| `ErrUnauthorized`, `ErrInvalidSession` | Cookies missing, expired or rejected |
| `ErrTooManyRequests` | Rate limited — see `(*APIError).RateLimitReset()` |
| `ErrAccountLocked`, `ErrAccountSuspended` | The account needs attention in a browser |
| `ErrNotFound` | Gone — or, if it comes and goes, a stale transaction key: call `client.RefreshTransaction()` |
| `ErrForbidden` with a Cloudflare HTML body | X rejected the TLS fingerprint — see below |
| `ErrAutomated` | X judged the action automated (code 226) — slow down |
| `ErrActionLimit` | a daily cap on tweets or follows (also matches `ErrTooManyRequests`) |
| `ErrAlreadyDone` | already liked / retweeted, when X says so with an error status; a 200 answer is a success |
| `ErrProtected`, `ErrCannotDM`, `ErrReplyRestricted` | X refused this account access |
| `ErrDuplicateTweet`, `ErrTweetTooLong` | the tweet was refused (also match `ErrCouldNotTweet`) |

The specific errors wrap the broad ones, so `errors.Is(err, twitg0.ErrForbidden)` also holds for an `ErrAutomated`. Two helpers say what to do:

```go
switch {
case twitg0.IsThrottled(err):      // rate limit, daily cap or "automated": pause this account
case twitg0.IsSessionProblem(err): // cookies expired, account locked or suspended: re-export cookies
}
```

## Cloudflare 403s and TLS fingerprints

Some X edges answer `403` with a Cloudflare HTML page to clients that do not look like a browser at the TLS layer. The optional `impersonate` package makes the connection look like Chrome's, at the TLS and HTTP/2 layers, instead of Go's:

```go
import "github.com/sadewadee/twitg0/impersonate"

chrome, _ := impersonate.Chrome() // or impersonate.Chrome(impersonate.WithProxy("socks5://127.0.0.1:1080"))
client, _ := twitg0.New(twitg0.WithHTTPClient(chrome))
```

Find out whether you need it — the answer depends on your machine and network:

```bash
go run ./examples/impersonate
```

It runs the same calls through both transports and prints which ones X lets through. `impersonate` reproduces Chrome's TLS ClientHello and its HTTP/2 fingerprint (SETTINGS, window size, pseudo-header order), but no fingerprint helps when the block is on the IP address, as it often is for datacenter ranges.

The transport is an interface, so any client with a `Do(*http.Request)` method plugs in the same way. Without `impersonate`, proxies work out of the box: `twitg0.WithProxy("socks5://127.0.0.1:1080")`.

## Layout

The root package holds the `Client` (cookies, guest mode, proxy, transport), the errors and `Result`. Every call lives in the package for its area and takes the client as its second argument:

```go
tw, err := tweets.GetByID(ctx, client, "20", "")
err = tweets.Favorite(ctx, client, tw.ID)
u, err := users.GetByScreenName(ctx, client, "golang")
_, err = u.Follow(ctx) // objects keep the client they were fetched with
```

| Package | Calls |
| --- | --- |
| `search` | `Tweets`, `Users`, `TweetsByDate`, `GetUserMentions`, `BuildQuery` |
| `tweets` | `GetByID` (with replies and thread), `GetByIDs`, `GetThread`, `Create` (replies, polls, media, long posts, communities), `Delete`, `Favorite` / `Retweet` / `Pin`, scheduled tweets |
| `timelines` | `GetHome`, `GetLatest`, `GetUserTweets`, `GetUserHighlights` |
| `media` | `Upload` (chunked, with processing wait), alt text, `Media.Download`, `Media.GetSubtitles`, `Stream.Download` |
| `users` | `GetByID`, `GetByScreenName`, `Me`, follow / block / mute, followers / following (and ids), `UpdateProfile`; `Website`, `Emails`, `IsBusiness`, `AccountAge`, `FollowRatio`, and `Filter{...}.Match` for prospecting |
| `dm` | `Send`, history, inbox, reactions, groups |
| `lists`, `bookmarks`, `communities` | create / edit / delete, members, timelines, folders |
| `trends`, `geo`, `notifications` | `trends.Get`, `trends.GetPlaceTrends`, `geo.Search`, `notifications.Get` |
| `streaming` | `Open` — live tweet engagement and DM events |
| `spaces` | lookup, search, HLS stream URL, chat (history, live listen and send over WebSocket), create / schedule / end, moderation |
| `spaces/voice` | WebRTC audio in a Space (pion/webrtc): `Speak`, `Host`, `Listen`; `ReadOggOpus` and `PlayOgg` to stream an Ogg/Opus file — see [Spaces](docs/spaces.md) |
| `captcha` | unlock a locked account by solving its captcha (`Capsolver` built in); `captcha.Use` makes it automatic |
| `impersonate` | a Chrome-like transport for Cloudflare 403s |

## Protect your account

This is an unofficial API. Used carelessly it can get an account locked.

- Do not hammer endpoints; back off when `RateLimitRemaining()` runs low.
- Reuse cookies instead of logging in again and again.
- Go easy on DMs — X watches them closely.

The client helps with the pacing:

```go
client, _ := twitg0.New(
    twitg0.WithDelay(1*time.Second, 3*time.Second), // random pause before every call
    twitg0.WithRetry(twitg0.Retry{
        Attempts:         3,                // repeat a failed read up to 3 times
        Backoff:          time.Second,      // 1s, 2s, 4s... with jitter
        MaxRateLimitWait: 15 * time.Minute, // wait out a 429 if the window resets in time
    }),
)
```

By default a read that hits a server error or a dropped connection is repeated twice, and a 429 comes back at once as `ErrTooManyRequests`. Writes — posting, liking, following, sending — are never repeated after a server error, since they may already have gone through. An expired guest token is renewed on its own. The CLI and `twitg0 serve` take the same settings as `--retries`, `--rate-limit-wait` and `--delay 1s-3s`.

## License

MIT — see [LICENSE](LICENSE).

Independent and unofficial: not affiliated with, endorsed by, or sponsored by X Corp.
