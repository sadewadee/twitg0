# Spaces

twitg0 can find and inspect X Spaces, give you their audio stream, read and post in their chat, and host one: create it, stream audio into it over WebRTC, and end it.

| | Library | Command line | REST |
| --- | --- | --- | --- |
| Look a Space up | `spaces.Spaces.GetSpace` | `space get` | `GET /v1/spaces/{id}` |
| Search | `Search` | `space search` | `GET /v1/spaces/search` |
| HLS stream URL | `StreamURL` | `space stream` | `GET /v1/spaces/{id}/stream` |
| Host with audio | `CreateSpace` + `voice.Host` + `voice.PlayOgg` | `space host -audio` | — |
| Schedule | `CreateSpace` with `ScheduledStart` | `space host -schedule` | — |
| End | `EndSpace` | `space end` | — |
| Chat | `Spaces.Chat` (history, `Listen`, `Send`) | — | — |
| Speak, listen over WebRTC | `voice.Speak`, `voice.Listen` | — | — |

Hosting stays out of the REST API: it runs for as long as the audio does and is tied to one account, which does not fit a request and its answer.

## Listening

The simplest way to listen to or record a live Space (or the replay of an ended one) is its HLS stream:

```bash
twitg0 space stream https://x.com/i/spaces/1DXGydznBYWKM | xargs ffplay
twitg0 space stream 1DXGydznBYWKM | xargs -I{} ffmpeg -i {} -c copy space.m4a
```

`voice.Listen` receives the room's Opus audio over WebRTC instead, for programs that want the packets as they arrive.

## Hosting

Hosting needs a logged-in account.

```bash
twitg0 --account main space host -audio talk.ogg -title "Release notes"
```

The command creates the Space and opens its WebRTC session (`voice.Host`): reconnect the host, create the Janus room, publish, announce the publisher. Then it plays the file in real time and ends the Space when the file runs out. `-end-after 30m` stops earlier. Ctrl-C ends the Space cleanly, and so does a failure to go live, so a broken run does not leave an empty Space up. If ending fails, the command says so and prints the `twitg0 space end <id>` to run.

| Flag | |
| --- | --- |
| `-audio FILE` | the audio, Ogg/Opus (below) |
| `-title T` | the title shown on the Space |
| `-controls C` | who may speak: `everyone` (default), `followed`, `approval` |
| `-end-after D` | end after this long, even if the file goes on |
| `-schedule TIME` | schedule the Space instead, for `2025-01-02T15:04:05Z` or `"2025-01-02 15:04"` (local time); takes no `-audio` |
| `-interface NAME` | gather WebRTC candidates on this network interface only (below) |

### Audio format

The audio is **Ogg/Opus**, which is what a Space carries. It is sent as it is, so twitg0 needs no encoder and no cgo. Convert anything else with ffmpeg:

```bash
ffmpeg -i input.mp3 -c:a libopus -b:a 64k -ar 48000 -ac 2 -frame_duration 20 out.ogg
```

In Go, `voice.ReadOggOpus` yields the packets of such a file and `voice.PlayOgg` writes them to a `*webrtc.TrackLocalStaticSample` at their own pace. To stream audio you produce on the fly, write Opus frames to the track yourself.

### Network interfaces

WebRTC gathers candidates on the machine's network interfaces. By default twitg0 uses IPv4 UDP and skips container and VM bridges (`docker*`, `br-*`, `veth*`, `virbr*`, …). On a host whose other interfaces get in the way, the negotiation times out, and the error says how many candidates were gathered. Name the interface that reaches the internet:

```bash
twitg0 --account main space host -audio talk.ogg -interface eth0
```

In Go, pass `voice.HostOptions{SettingEngine: se}` with `se := voice.DefaultSettingEngine()` narrowed by `se.SetInterfaceFilter`.

## Verified against X

The library's Spaces calls and the WebRTC negotiation are tested against fakes: a fake x.com, and a fake Janus gateway whose media side is a real pion peer.

Hosting against X itself is covered by an opt-in test that creates a real, public Space on the account, plays ten seconds of tone, checks that X reports it live, and ends it:

```bash
TWITG0_LIVE_HOST=1 TWITG0_COOKIES=cookies.json go test -run TestLiveHost -v ./spaces/voice
```
