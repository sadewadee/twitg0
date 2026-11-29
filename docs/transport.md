# Transport

## Proxies

```go
client, _ := twitg0.New(twitg0.WithProxy("socks5://user:pass@127.0.0.1:1080"))
client.SetProxy("http://127.0.0.1:8080") // switch later; "" goes direct
client.Proxy()                           // the current one
```

`http://`, `https://` and `socks5://` URLs are accepted. Without a proxy option the client honours `HTTPS_PROXY` from the environment. A saved session remembers its proxy (see [Sessions and accounts](sessions-and-accounts.md)).

Keep one proxy per account. An account whose IP changes on every call looks nothing like a person.

## Cloudflare 403s and the Chrome fingerprint

Some X edges answer `403` with a Cloudflare HTML page to clients that do not look like a browser at the TLS layer. Go's own client is one of them on some networks. The `impersonate` package sends a browser's TLS ClientHello and HTTP/2 fingerprint (SETTINGS, window size, pseudo-header order) instead:

```go
import "github.com/sadewadee/twitg0/impersonate"

chrome, err := impersonate.Chrome()                         // or Firefox(), Safari()
chrome, err = impersonate.New("chrome124")                 // a specific build; impersonate.Profiles() lists them
chrome, err = impersonate.Chrome(impersonate.WithProxy("socks5://127.0.0.1:1080"))

client, err := twitg0.New(twitg0.WithHTTPClient(chrome))
```

On the command line it is `--chrome`. Find out whether you need it — the answer depends on your machine and network:

```bash
twitg0 check
```

It runs the same calls through both transports and prints which ones X lets through. No fingerprint helps when the block is on the IP address, as it often is for datacenter ranges; use a residential or mobile proxy then.

`impersonate` is only compiled in if you import it; the core depends on nothing beyond `golang.org/x/net`.

## Your own transport

Anything with a `Do(*http.Request) (*http.Response, error)` method can carry the requests:

```go
client, _ := twitg0.New(twitg0.WithHTTPClient(myDoer))
```

It must not follow redirects and must not keep a cookie jar: the client does both itself, so cookies only ever reach x.com hosts. A transport that already decompressed a body should drop `Content-Encoding` or set `http.Response.Uncompressed`.
