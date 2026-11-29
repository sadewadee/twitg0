# Best practices

twitg0 uses X's internal web API with your account. X watches for automation and locks or suspends accounts that look like bots. These habits keep the risk down; none of them makes it zero.

## One account, one identity

- Reuse a saved session (`SaveSession` / `LoadSession`, or `--account` on the CLI) instead of exporting new cookies all the time.
- Keep the user agent, language and proxy of an account stable. A saved session keeps them for you.
- Give each account one stable IP. Rotating proxies on every call looks nothing like a person.

## Pace the calls

```go
client, _ := twitg0.New(
    twitg0.WithDelay(1*time.Second, 3*time.Second),
)
```

`WithDelay` pauses a random time before every call. The more an account writes, the more this matters. On the CLI and the REST server: `--delay 1s-3s`.

Do not run many calls for one account at the same time. For volume, spread reads over several accounts with a `Pool` (see [Sessions and accounts](sessions-and-accounts.md)).

## Retries and rate limits

By default a read that fails with a server error (5xx), a timeout (408) or a dropped connection is repeated twice with backoff. A write is never repeated after a server error, because it may already have gone through, and repeating it could post twice.

A rate limit (HTTP 429) comes back at once as `ErrTooManyRequests`; `(*APIError).RateLimitReset()` says when X's window resets. To wait instead:

```go
twitg0.WithRetry(twitg0.Retry{
    Attempts:         3,
    Backoff:          time.Second,
    MaxRateLimitWait: 15 * time.Minute, // wait for the reset when it comes this soon
})
```

`client.RateLimitRemaining()` reports how many calls the last response said were left; slow down before it reaches zero.

## When X pushes back

- `twitg0.IsThrottled(err)` — a rate limit, a daily cap (`ErrActionLimit`) or an action judged automated (`ErrAutomated`). Stop using that account for a while. Repeating the call at once makes an "automated" verdict worse.
- `twitg0.IsSessionProblem(err)` — cookies expired or rejected, account locked or suspended. Open x.com in a browser with that account, deal with what it shows, and export fresh cookies.
- A locked account (`ErrAccountLocked`) can also be unlocked from code: `captcha.Use(client, &captcha.Capsolver{APIKey: key})` solves the captcha on `x.com/account/access` through a paid solving service whenever a call answers "locked", then makes the call again. A lock usually follows activity X disliked; unlocking does not make that activity safe to resume at the same pace.

See [Errors](errors.md) for the full list.

## Reads and writes

- Keep accounts that only read (monitoring, search, scraping) apart from accounts that post. A read account that gets throttled then costs you nothing.
- Go easy on direct messages, follows and likes in bulk; X watches those closely.
- A new or recently challenged account should start with reads and add writes slowly over days.

## Before filing a bug

Check whether it is the library or X: run the same call from a browser with the same account, look at `(*APIError).Message` and `Code`, and try `twitg0 check` to see whether Cloudflare blocks your network (see [Transport](transport.md)). Include the call, the error and the twitg0 version (`twitg0 version`) — never your cookies.
