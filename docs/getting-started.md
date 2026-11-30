# Getting started

## Install

```bash
go get github.com/sadewadee/twitg0
```

Go 1.26 or newer (the releases Go still patches; use the latest patch release, especially for `twitg0 serve`). For the command-line tool, download a binary from the [releases page](https://github.com/sadewadee/twitg0/releases) or run `go install github.com/sadewadee/twitg0/cmd/twitg0@latest`.

## First calls

A guest client needs no account and reads public profiles and tweets:

```go
ctx := context.Background()
guest, err := twitg0.NewGuest()
if err != nil { ... }
if err := guest.Activate(ctx); err != nil { ... }

user, err := users.GetByScreenName(ctx, guest, "golang")
tweet, err := tweets.GetByID(ctx, guest, "20", "")
```

Everything else — search, timelines, posting, messages — needs a logged-in session. Export the `auth_token` and `ct0` cookies from a browser where you are logged in to x.com (see [Sessions and accounts](sessions-and-accounts.md)):

```go
client, err := twitg0.New()
if err != nil { ... }
if err := client.LoadCookies("cookies.json"); err != nil { ... }
if ok, err := client.IsLoggedIn(ctx); err != nil || !ok {
    log.Fatal("cookies are stale - export them again")
}

page, err := search.Tweets(ctx, client, "golang", search.Latest, 20, "")
```

## Packages

The root package holds the `Client` and what every call shares: options, errors, `Result`. The calls live in one package per area and take the client as their second argument.

| Package | What it does |
| --- | --- |
| `users` | profiles, follow / block / mute, followers and following, profile updates; prospecting details (`Website`, `Emails`, `IsBusiness`) and `Filter` |
| `tweets` | read (with replies, threads), post (replies, quotes, polls, media, long posts), delete, like, retweet, pin, schedule |
| `timelines` | home timelines, a user's tweets, replies, media, likes, highlights |
| `search` | tweets, users, advanced queries (`BuildQuery`), mentions |
| `media` | upload images and videos, download media and subtitles |
| `dm` | direct messages, groups, reactions, inbox |
| `lists`, `bookmarks`, `communities` | create, edit, members, timelines, folders |
| `notifications`, `trends`, `geo` | notification tabs, trends and the Explore page, places |
| `streaming` | live tweet engagement and DM events |
| `spaces` | Spaces lookup, stream URLs, chat (history and live), hosting and moderation |
| `spaces/voice` | speaking, hosting and listening in a Space over WebRTC |
| `impersonate` | a Chrome-like transport for Cloudflare 403s (see [Transport](transport.md)) |

Models keep a reference to the client they were fetched with, so calls of their own package are one step away:

```go
u, _ := users.GetByScreenName(ctx, client, "golang")
u.Follow(ctx)

t, _ := tweets.GetByID(ctx, client, "20", "")
t.Favorite(ctx)
```

Every model also carries `Raw`, the JSON X sent, for fields twitg0 does not model.

## Posting

```go
id, err := media.UploadFile(ctx, client, "gopher.png", nil)
posted, err := tweets.Create(ctx, client, "hello from Go", &tweets.CreateTweetOptions{
    MediaIDs: []string{id},
})
reply, err := tweets.Create(ctx, client, "and a reply", &tweets.CreateTweetOptions{ReplyTo: posted.ID})
```

## Pagination

List calls return a `*twitg0.Result[T]`. Walk it with `Next`, or with `All`, which follows every page:

```go
for tweet, err := range page.All(ctx) {
    if err != nil { ... }
    fmt.Println(tweet.FullText)
}
```

A `count` of 0 asks for the default page size of that call (20 for search and most lists, 40 for a user's tweets and notifications, and so on).

Do not feed `NextCursor` back into the call yourself. X treats `count` as a hint and often sends more than asked for; the surplus is buffered in the `Result` (see `Buffered`) and `NextCursor` already points past it. Stop on an empty page, not on an empty cursor — X hands out cursors for empty pages too.

## Next

- Keep your account healthy: [Best practices](best-practices.md).
- Handle failures: [Errors](errors.md).
- Not writing Go? Run `twitg0 serve`: [REST API](rest-api.md).
