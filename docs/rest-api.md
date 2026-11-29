# REST API

`twitg0 serve` runs the client as a small HTTP server with an OpenAPI 3 description, so any language can use twitg0 — call it directly, or generate a client from the spec.

```bash
twitg0 serve                                         # guest, on 127.0.0.1:8080
twitg0 --account main serve --addr :8080 --token s3cret
twitg0 --account main --account backup serve         # spreads calls over both accounts
```

Open `http://127.0.0.1:8080/docs` for Swagger UI; the spec itself is at `/openapi.yaml`.

## Routes

| Route | |
| --- | --- |
| `GET /v1/users/{screen_name}` | a profile |
| `GET /v1/users/{screen_name}/tweets` | a user's latest tweets (`count`, `cursor`) |
| `GET /v1/tweets/{id}` | one tweet |
| `GET /v1/search/tweets?q=` | search tweets (`product=latest\|top\|media`, `count`, `cursor`); needs a logged-in account |
| `GET /v1/search/users?q=` | search accounts (`count`, `cursor`); needs a logged-in account |
| `GET /healthz` | status, version and the state of each account |
| `GET /docs`, `GET /openapi.yaml` | Swagger UI and the spec |

Add `raw=true` to any `/v1` call to get the JSON X sent alongside the summary.

## Paging

List responses look like `{"items": [...], "next_cursor": "..."}`. Pass `next_cursor` back as `cursor` for the next page. X treats `count` as a hint, so a page can hold more or fewer items than asked for — every item X sent is passed on, because the cursor already points past them. Stop on an empty `items`, not on a missing cursor.

## Errors

Errors are JSON — `{"error": {"code": "not_found", "message": "..."}}` — with a matching status:

| Status | `code` | When |
| --- | --- | --- |
| 400 | `bad_request` | a parameter is missing or invalid |
| 401 | `unauthorized` | `--token` is set and the bearer token is missing or wrong |
| 403 | `login_required` | the call needs a logged-in account and the server runs as a guest |
| 403 | `forbidden` | X refused this account access (protected account, ...) |
| 404 | `not_found` | no such user or tweet, or not visible to the account |
| 429 | `rate_limited` | rate limited or a daily cap; `Retry-After` and `retry_after` when X said |
| 429 | `action_blocked` | X judged the activity automated; slow down |
| 502 | `upstream_error` | X failed or refused the connection (try `--chrome`) |
| 503 | `session_unusable` | X rejected the account's session; export fresh cookies |
| 504 | `timeout` | X did not answer within `--timeout` |

With several accounts, a throttled one rests and the call moves on to the next; a 429 means every account is resting.

## Security

The server uses your X account. It binds to `127.0.0.1` unless told otherwise, and warns when it listens beyond the machine without a token. Before exposing it, set a token (`--token` or `TWITG0_TOKEN`) and send it as `Authorization: Bearer <token>`; `/docs`, `/openapi.yaml` and `/healthz` stay open.

## Calling it

```bash
curl -s localhost:8080/v1/users/golang
curl -s -H "Authorization: Bearer s3cret" "localhost:8080/v1/search/tweets?q=golang&count=20"
```

Python:

```python
import requests

base = "http://127.0.0.1:8080"
r = requests.get(f"{base}/v1/users/golang/tweets", params={"count": 20})
r.raise_for_status()
for tweet in r.json()["items"]:
    print(tweet["author"]["screen_name"], tweet["text"])
```

JavaScript:

```js
const res = await fetch("http://127.0.0.1:8080/v1/tweets/20");
if (!res.ok) throw new Error((await res.json()).error.message);
const tweet = await res.json();
console.log(tweet.text, tweet.like_count);
```

## Generating a client

Any OpenAPI 3 generator works from the spec, for example:

```bash
curl -s localhost:8080/openapi.yaml > twitg0.yaml
npx @openapitools/openapi-generator-cli generate -i twitg0.yaml -g python -o twitg0-client
```

## Settings

The global flags apply to the server too: `--retries`, `--rate-limit-wait`, `--delay`, `--proxy`, `--chrome`, and `--timeout` (per request). Sessions loaded with `--account` or `--session` are saved back when the server stops. See [Command line](cli.md).
