# twitg0

**X (Twitter) from Go. No API key.**

twitg0 speaks the same internal API the x.com web app does, so anything you can do in a browser tab you can do from a Go program — search, timelines, tweets, DMs, lists, bookmarks, communities, trends — with nothing but the cookies of a logged-in session.

It is a Go port of [twifork](https://github.com/PawiX25/twifork), the maintained fork of [twikit](https://github.com/d60/twikit), and carries over the fixes that keep it working against X as it is today — most importantly the `x-client-transaction-id` handshake.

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

Go 1.24+. One dependency (`golang.org/x/net`, for HTML parsing).

## Why Go

- **One static binary.** No Python runtime, no virtualenv, no `lxml` wheels on the server.
- **Concurrency without ceremony.** A `Client` is safe to share between goroutines; every call takes a `context.Context`.
- **Typed results.** `*Tweet`, `*User`, `*Result[T]` — and `Raw` is always there when X ships a field we have not modelled yet.
- **Errors you can branch on.** `errors.Is(err, twitg0.ErrTooManyRequests)`, then `err.(*twitg0.APIError).RateLimitReset()`.

## Log in with cookies

X retired the password login flow for plain HTTP clients (it now needs a token produced by obfuscated in-page JavaScript), so there is no `Login`. Log in once in a browser, export the cookies, reuse them:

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
| `ErrAccountLocked`, `ErrAccountSuspended` | The account needs attention in a browser |
| `ErrNotFound` | Gone — or, if it comes and goes, a stale transaction key: call `client.RefreshTransaction()` |
| `ErrForbidden` with a Cloudflare HTML body | X rejected the TLS fingerprint — see below |

## Cloudflare 403s and TLS fingerprints

Some X edges reject non-browser TLS fingerprints with a `403` HTML page (the v1.1 endpoints most of all). The transport is pluggable for exactly this reason: pass anything with a `Do(*http.Request)` method — for example a uTLS-based client that impersonates Chrome.

```go
client, _ := twitg0.New(twitg0.WithHTTPClient(myImpersonatingClient))
```

Proxies work out of the box: `twitg0.WithProxy("socks5://127.0.0.1:1080")`.

## Protect your account

This is an unofficial API. Used carelessly it can get an account locked.

- Do not hammer endpoints; back off when `RateLimitRemaining()` runs low.
- Reuse cookies instead of logging in again and again.
- Go easy on DMs — X watches them closely.

## Credits

twitg0 is a port of **[twifork](https://github.com/PawiX25/twifork)** by PawiX25, a fork of **[twikit](https://github.com/d60/twikit)** by d60. The transaction-id algorithm comes from [TweeterPy](https://github.com/iSarabjitDhiman/TweeterPy). MIT licensed, like its ancestors.

Independent and unofficial: not affiliated with, endorsed by, or sponsored by X Corp.
