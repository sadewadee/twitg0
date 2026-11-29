# twitg0

**X (Twitter) from Go. No API key.**

twitg0 speaks the same internal API the x.com web app does, so anything you can do in a browser tab you can do from a Go program — search, timelines, tweets, DMs, lists, bookmarks, communities, trends — with nothing but the cookies of a logged-in session.

It is a Go port of [twifork](https://github.com/PawiX25/twifork), the maintained fork of [twikit](https://github.com/d60/twikit), and it is built to behave like it: the same requests on the wire, the same defaults, the same answers. If twifork does it, twitg0 does it the same way — including the fixes that keep it working against X as it is today, most importantly the `x-client-transaction-id` handshake.

```go
client, _ := twitg0.New()
client.LoadCookies("cookies.json") // auth_token and ct0 are enough

page, err := client.SearchTweet(ctx, "golang", twitg0.SearchLatest, 20, "")
for err == nil && page.Len() > 0 {
    for _, t := range page.Items {
        fmt.Println(t.User.ScreenName, t.FullText)
    }
    page, err = page.Next(ctx)
}
```

## Install

```bash
go get github.com/sadewadee/twitg0
```

Go 1.24.1+. The core package imports one module outside the standard library (`golang.org/x/net`, for HTML parsing). The heavier pieces live in sub-packages and are only compiled in when you import them: `impersonate` (browser TLS / HTTP/2 fingerprint), `uimetrics` (a JavaScript engine, for account unlock) and `voice` (WebRTC, for speaking and listening in Spaces).

## Why Go

- **One static binary.** No Python runtime, no virtualenv, no `lxml` wheels on the server.
- **Concurrency without ceremony.** A `Client` is safe to share between goroutines; every call takes a `context.Context`.
- **Typed results.** `*Tweet`, `*User`, `*Result[T]` — and `Raw` is always there when X ships a field we have not modelled yet.
- **Errors you can branch on.** `errors.Is(err, twitg0.ErrTooManyRequests)`, then `err.(*twitg0.APIError).RateLimitReset()`.

## Log in with cookies

Log in once in a browser, export the cookies, reuse them:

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

`client.Login` exists and sends what twifork's `login()` sends, but X has retired that flow for plain HTTP clients (it now needs a token produced by obfuscated in-page JavaScript), so it fails with `ErrLoginRetired` — exactly as it does in twifork. Cookies are the way in.

## No account? Use the guest client

```go
guest, _ := twitg0.NewGuest()
guest.Activate(ctx)
user, _ := guest.GetUserByScreenName(ctx, "golang")
tweet, _ := guest.GetTweetByID(ctx, "20")
```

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
| `ErrAccountLocked`, `ErrAccountSuspended` | The account needs attention in a browser (or a captcha solver, see below) |
| `ErrNotFound` | Gone — or, if it comes and goes, a stale transaction key: call `client.RefreshTransaction()` |
| `ErrForbidden` with a Cloudflare HTML body | X rejected the TLS fingerprint — see below |

## Same on the wire as twifork

X's edge fingerprints clients, so "the same requests" has to hold below the URL too:

- **HTTP/1.1 by default**, like httpx. Go's own HTTP/2 fingerprint is recognised: measured against x.com, `UserByRestId` answers `403` with a Cloudflare page over Go's HTTP/2 and works over HTTP/1.1.
- **The headers httpx adds** to every request (`Accept`, `Accept-Encoding`, `Connection`).
- **The same defaults.** Go has no default arguments, so a `count` of `0` sends twifork's default for that call.
- **The same idea of success.** A mutation X answers with `200` succeeds, even when the body says nothing changed ("already liked") — twifork hands back the response without raising, twitg0 returns a nil error.

### Browser impersonation (optional)

Some X edges still reject non-browser clients. The `impersonate` package is the counterpart of twifork's `impersonate=` option: it reproduces a browser's TLS ClientHello and its HTTP/2 fingerprint (SETTINGS, window size, header order), and takes the same profile names.

```go
import "github.com/sadewadee/twitg0/impersonate"

chrome, _ := impersonate.New("chrome124") // or impersonate.Chrome(), impersonate.WithProxy("socks5://...")
client, _ := twitg0.New(twitg0.WithHTTPClient(chrome))
```

Find out whether you need it — the answer depends on your machine and network:

```bash
go run ./examples/impersonate
```

It runs the same calls through both transports and prints which ones X lets through. No fingerprint helps when the block is on the IP address.

The transport is an interface, so any client with a `Do(*http.Request)` method plugs in the same way. Without `impersonate`, proxies work out of the box: `twitg0.WithProxy("socks5://127.0.0.1:1080")`, or `client.SetProxy(...)` later.

### Locked accounts

A request answered with error code 326 means X locked the account behind a captcha. Give the client a solver and it unlocks and retries, as twifork does:

```go
import "github.com/sadewadee/twitg0/uimetrics"

client, _ := twitg0.New(
    twitg0.WithCaptchaSolver(twitg0.NewCapsolver("CAP-...")),
    twitg0.WithUIMetrics(uimetrics.Solve),
)
```

Without a solver the request fails with `ErrAccountLocked` and the decision is yours.

## What is covered

| Area | Calls |
| --- | --- |
| Search | `SearchTweet`, `SearchUser`, `SearchTweetsByDate`, `BuildQuery` |
| Tweets | `GetTweetByID` (with replies and thread), `GetTweetsByIDs`, `CreateTweet` (replies, polls, media, long posts, communities), `DeleteTweet`, like / retweet / pin, scheduled tweets |
| Timelines | `GetTimeline`, `GetLatestTimeline`, `GetUserTweets`, `GetUserHighlightsTweets`, `GetUserMentions` |
| Media | `UploadMedia` (chunked, with processing wait), alt text, `Media.Download`, `Stream.Download`, video subtitles |
| Users | lookup, follow / block / mute, followers / following (and ids), `UpdateProfile` |
| Direct messages | `SendDM`, history, inbox, reactions, groups |
| Lists, bookmarks, communities | create / edit / delete, members, timelines, folders |
| Trends, geo, notifications | `GetTrends`, `GetPlaceTrends`, `SearchGeo`, `GetNotifications` |
| Streaming | `GetStreamingSession` — live tweet engagement and DM events |
| Spaces | lookup, search, HLS stream URL, create / schedule / go live / end, moderation, chat history and live chat (`SpaceChat.Listen` / `Send`), speaking and listening over WebRTC (`voice` package) |
| Account | cookie login, `Login` (retired by X, fails as in twifork), captcha unlock with Capsolver |

## Staying in step with twifork

X rotates GraphQL query ids and feature flags every few weeks, and twifork tracks them. `UPSTREAM` records the twifork commit this port matches; to pick up a newer one:

```bash
python3 tools/sync_upstream.py /path/to/twifork
```

That regenerates `constants.go` and `endpoints.go` from the Python source, so no id is ever retyped by hand.

## Protect your account

This is an unofficial API. Used carelessly it can get an account locked.

- Do not hammer endpoints; back off when `RateLimitRemaining()` runs low.
- Reuse cookies instead of logging in again and again.
- Go easy on DMs — X watches them closely.

## Credits

twitg0 is a port of **[twifork](https://github.com/PawiX25/twifork)** by PawiX25, a fork of **[twikit](https://github.com/d60/twikit)** by d60. The transaction-id algorithm comes from [TweeterPy](https://github.com/iSarabjitDhiman/TweeterPy). MIT licensed, like its ancestors.

Independent and unofficial: not affiliated with, endorsed by, or sponsored by X Corp.
