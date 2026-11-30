# twitg0 documentation

twitg0 talks to X (Twitter) the way the x.com web app does — no API key, just the cookies of a logged-in browser session, or a guest session for public data. It is a Go library, a command-line tool, and a REST server for programs in other languages.

| Guide | |
| --- | --- |
| [Getting started](getting-started.md) | install, first calls, packages, pagination |
| [Sessions and accounts](sessions-and-accounts.md) | cookies, saving sessions, guests, several accounts |
| [Best practices](best-practices.md) | pacing, retries, proxies, keeping accounts healthy |
| [Errors](errors.md) | what each error means and what to do about it |
| [REST API](rest-api.md) | `twitg0 serve`, the OpenAPI spec, calling it from other languages |
| [Command line](cli.md) | every command and flag |
| [Spaces](spaces.md) | looking Spaces up, listening, hosting one from an audio file |
| [Transport](transport.md) | proxies, the Chrome fingerprint, Cloudflare 403s |

The API reference of every package is on [pkg.go.dev](https://pkg.go.dev/github.com/sadewadee/twitg0).

This is an unofficial client of an undocumented API. X changes it without notice, and accounts used carelessly get locked. Read [Best practices](best-practices.md) before automating anything.
