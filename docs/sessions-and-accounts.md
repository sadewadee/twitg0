# Sessions and accounts

## Logging in with cookies

X retired the password login for clients that do not run its in-page JavaScript. The `login` package still drives the old onboarding flow (identifier, password, email/SMS codes through a callback, TOTP two-factor, the JavaScript instrumentation step), but X answers it with code 366 today, so `login.Login` ends in `ErrLoginRetired`. Log in once in a browser and export two cookies of `x.com`:

- `auth_token` — the session itself;
- `ct0` — the CSRF token X checks on every call.

Any cookie export works: a flat object (`{"auth_token": "...", "ct0": "..."}`) or the list a browser extension or Playwright writes (`[{"name": "auth_token", "value": "..."}, ...]`).

```go
client, _ := twitg0.New()
client.LoadCookies("cookies.json")
// or
client.SetCookies(map[string]string{"auth_token": "...", "ct0": "..."})
```

Without `ct0` the client makes one up; reads usually work with it, writes may be refused. Cookies are only ever sent to `x.com` and `twitter.com`, never to media CDNs.

Treat `auth_token` like a password: anyone who has it is logged in as you. Logging out in the browser invalidates it.

## Saving the session

`SaveSession` writes the cookies together with what X sees of the client — user agent, language, proxy — and the account id. Keeping those stable from run to run makes the account look like one person on one device, which X likes better than a fresh fingerprint every time.

```go
client.SaveSession("gopher.json") // readable by you only, replaced atomically

client, err := twitg0.LoadSession("gopher.json")
// Options given here override the saved ones:
client, err = twitg0.LoadSession("gopher.json", twitg0.WithProxy("socks5://127.0.0.1:1080"))
```

X refreshes cookies as it goes, so save again at the end of a run. `LoadSession` also accepts a plain cookie export, and `LoadCookies` a session file.

## Guests

```go
guest, _ := twitg0.NewGuest()
guest.Activate(ctx)
```

A guest client reads public profiles, a user's tweets and single tweets. Guest tokens expire after a few hours; an expired one is renewed on its own the next time a call is refused with X's code 239.

## Delegation

An account with delegate access to another can act as it:

```go
client.SetDelegateAccount("1234567890") // "" to stop
```

X honours delegation on part of its API only; calls it refuses answer 403 with code 90.

## Several accounts

Make one client per account; each keeps its own cookies, transaction keys and per-account state, and is safe to share between goroutines.

A `Pool` spreads calls over several of them:

```go
pool := twitg0.NewPool()
pool.Add("main", mainClient)
pool.Add("backup", backupClient)

var page *twitg0.Result[*tweets.Tweet]
err := pool.Do(ctx, func(c *twitg0.Client) error {
    var err error
    page, err = search.Tweets(ctx, c, "golang", search.Latest, 20, "")
    return err
})
```

`Do` hands each call to the next account in turn. When X throttles an account it rests — until X's rate-limit window resets, or for `pool.Cooldown` (15 minutes by default) after a daily cap or an "automated" verdict — and the call moves on to the next. An account whose session broke (expired cookies, lock, suspension) is taken out of service until `pool.Restore(name)`. Any other error is returned at once, without trying another account. When nothing is left, the error matches `twitg0.ErrPoolExhausted`.

Use a pool for reads any account can make. A write — a post, a like, a follow, a message — belongs to a particular account: make it with that account's client.

`pool.Accounts()` reports each account's state, e.g. for a health page.

## Accounts on the command line

The CLI keeps named sessions in `$TWITG0_HOME/accounts` (by default `twitg0/accounts` under the user's config directory) and writes refreshed cookies back after every run:

```bash
twitg0 account add main cookies.json     # checks the cookies with X, then saves the session
twitg0 account list
twitg0 --account main timeline golang
twitg0 --account main --account backup serve
twitg0 account remove main
```

`--session FILE` does the same with a file of your choosing.
