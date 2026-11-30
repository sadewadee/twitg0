# Command line

```
twitg0 [flags] user <screen_name>                  show a profile
twitg0 [flags] tweet <id or url>                   show a tweet
twitg0 [flags] timeline [-n N] <screen_name>       a user's latest tweets
twitg0 [flags] search [-n N] [-top] [-users] <query>
                                                   search tweets or users (needs a logged-in session)
twitg0 [flags] space get|search|stream|host|end ...
                                                   X Spaces: look up, listen, host (see Spaces below)
twitg0 [flags] check                               test which transport x.com lets through
twitg0 [flags] serve [-addr A] [-token T]          REST API with OpenAPI docs at /docs
twitg0 [flags] account add|list|remove             manage saved accounts
twitg0 version
```

Download a binary for your platform from the [releases page](https://github.com/sadewadee/twitg0/releases), or `go install github.com/sadewadee/twitg0/cmd/twitg0@latest`.

## Who it runs as

Without any of these flags the tool runs as a guest, which X allows for public profiles and tweets. Use one of them:

| Flag | |
| --- | --- |
| `--account NAME` | a saved account (see below); `serve` takes several |
| `--session FILE` | a session file; refreshed cookies are written back to it |
| `--cookies FILE` | a cookie export, used as it is |

## Saved accounts

```bash
twitg0 account add main cookies.json     # asks X whether the cookies work, then saves; -no-check skips that
twitg0 account list                      # name, account id, last saved
twitg0 account remove main
```

Accounts live in `$TWITG0_HOME/accounts`, by default `twitg0/accounts` under the user's config directory (`~/.config` on Linux, `~/Library/Application Support` on macOS, `%AppData%` on Windows), readable by the owner only. Commands run with `--account` save the refreshed session back when they finish.

## Global flags

| Flag | Default | |
| --- | --- | --- |
| `--json` | off | print the JSON X sent instead of a summary |
| `--timeout D` | `1m` | give up after this long; per request with `serve` |
| `--retries N` | `2` | repeat a read that hit a server error or a dropped connection |
| `--rate-limit-wait D` | `0` | wait up to this long for a rate limit to reset instead of failing |
| `--delay MIN[-MAX]` | none | random pause before every call, e.g. `1s-3s` |
| `--proxy URL` | none | `http://`, `https://` or `socks5://` proxy, with `user:pass@` if needed |
| `--chrome` | off | send Chrome's TLS and HTTP/2 fingerprint (see [Transport](transport.md)) |

## Commands

```bash
twitg0 user golang
twitg0 tweet https://x.com/jack/status/20
twitg0 timeline -n 5 golang
twitg0 --account main search -n 10 -top "golang lang:en"
twitg0 --account main search -users gopher
twitg0 --json user golang | jq .legacy.description
```

`check` runs the same guest calls through Go's own transport and through the Chrome one, and prints which X lets through from where you are:

```bash
twitg0 check
```

`serve` is described in [REST API](rest-api.md).

## Exit status

0 on success, 1 when a call failed, 2 for a mistake on the command line (nothing is sent to X then).

## Spaces

```bash
twitg0 space get https://x.com/i/spaces/1DXGydznBYWKM    # title, state, host, listeners
twitg0 --account main space search -n 5 golang          # live Spaces; -upcoming or -top for the other tabs
twitg0 space stream 1DXGydznBYWKM | xargs ffplay        # the HLS URL
twitg0 --account main space host -audio talk.ogg -title "Release notes" [-end-after 30m] [-controls approval] [-interface eth0]
twitg0 --account main space host -schedule "2025-01-02 15:04" -title "Later"
twitg0 --account main space end 1DXGydznBYWKM
```

`space host` plays an Ogg/Opus file into a new Space and ends it when the file, `-end-after` or Ctrl-C does. `--timeout` bounds each request, not the hosting. See [Spaces](spaces.md) for the audio format and the network options.
