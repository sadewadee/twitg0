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
| `GET /v1/search/tweets?q=` | search tweets (`product=latest\|top\|media`, `count`, `cursor`, [account filters](#account-filters) on the author); needs a logged-in account |
| `GET /v1/spaces/{id}` | a Space: title, state, host, speakers, participant count, times |
| `GET /v1/spaces/{id}/stream` | `{"hls_url": "..."}`, the audio stream of a live Space or a replay; 404 when it has none |
| `GET /v1/spaces/search?q=` | search Spaces (`filter=live\|upcoming\|top`, `count`; X returns one list, no cursor); needs a logged-in account |
| `GET /v1/search/users?q=` | search accounts (`count`, `cursor`, [account filters](#account-filters)); needs a logged-in account |
| `GET /healthz` | status, version and the state of each account |
| `GET /docs`, `GET /openapi.yaml` | Swagger UI and the spec |

Add `raw=true` to any `/v1` call to get the JSON X sent alongside the summary.

## Paging

List responses look like `{"items": [...], "next_cursor": "..."}`. Pass `next_cursor` back as `cursor` for the next page. X treats `count` as a hint, so a page can hold more or fewer items than asked for — every item X sent is passed on, because the cursor already points past them. Stop on an empty `items`, not on a missing cursor.

With [account filters](#account-filters) on, paging works differently:

- The server keeps reading X pages until it has `count` matches, the results end, or it has read 5 X pages for this request. Every page is another call on the account, and `--delay` paces them like any other call.
- `filtered_out` says how many results the filters dropped on those pages.
- **Stop on a missing `next_cursor`, not on an empty `items`.** A page can be empty — every result on 5 X pages failed the filters — while matches still lie further on. It then still carries a `next_cursor` to go on from. When X's results run out, `next_cursor` is left out.
- If X fails on a later page, the response holds what was collected so far, with the cursor of the last page read.

## Prospecting fields

Every user object (a profile, a `search/users` item, a tweet's `author`) carries, besides the counts:

| Field | |
| --- | --- |
| `website` | the profile link expanded to the address it points to (`url` is X's `t.co` short link) |
| `description_urls` | the links in the bio, expanded |
| `emails` | addresses written in the bio, plain or obfuscated with brackets (`name [at] example [dot] com`, `name(at)example(dot)com`); `@handle` mentions and a bare "at"/"dot" never match |
| `verified_type` | e.g. `Business` (the gold check), `Government` |
| `business_account` | X's business account object (`affiliates_count`); absent for personal accounts |
| `is_business` | a business rather than a person: `verified_type` is `Business`, a `business_account`, or a business professional profile |
| `default_profile_image` | still the default avatar |
| `is_automated` | carries X's "Automated" label |
| `protected` | posts are protected |

twitg0 reads these from X only; it does not visit the website to look for more addresses.

## Account filters

Both search routes take these parameters; on `search/tweets` they apply to each tweet's author. A value that does not parse is a `400 bad_request`.

| Parameter | Keeps |
| --- | --- |
| `min_followers`, `max_followers` | follower count in range (`max_followers` at least 1 and not below `min_followers`) |
| `min_account_age_days` | accounts at least this many days old (accounts of unknown age are dropped) |
| `min_follow_ratio` | followers / following at least this (follow-farm bots score low) |
| `has_bio=true` | a non-empty bio |
| `has_website=true` | a profile link |
| `has_email=true` | at least one address in `emails` |
| `exclude_default_avatar=true` | drops default avatars |
| `exclude_automated=true` | drops accounts with the "Automated" label |
| `business_only=true` | `is_business` accounts only |

The boolean parameters set to `false` filter nothing. X's own search operators still go in `q`: `lang:en`, `-filter:replies`, `min_faves:10`, `since:2024-01-01`. In Go, the same conditions are `users.Filter{...}.Match(u)`.

```bash
curl -s "localhost:8080/v1/search/users?q=coffee+roaster&count=20&has_email=true&business_only=true&min_followers=200"
```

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
