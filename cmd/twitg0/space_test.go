package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/spaces"
	"github.com/sadewadee/twitg0/spaces/voice"
)

const (
	spaceID       = "1DXGydznBYWKM"
	spaceByIDJSON = `{"data":{"audioSpace":{
 "metadata":{"rest_id":"1DXGydznBYWKM","state":"Running","title":"Go time","media_key":"28_99",
  "created_at":1700000000000,"started_at":1700000001000,"is_space_available_for_replay":true,
  "creator_results":{"result":{"rest_id":"42"}}},
 "participants":{"total":17,"speakers":[{"user_results":{"rest_id":"7"}}]}}}}`
	streamJSON = `{"chatToken":"C","source":{"location":"https://hls.example/a.m3u8","noRedirectPlaybackUrl":"https://hls.example/a.m3u8"}}`
	searchJSON = `{"data":{"search_by_raw_query":{"audio_spaces_grouped_by_section":{"sections":[{"items":[
 {"space":{"metadata":{"rest_id":"1DXGydznBYWKM"}}},{"space":{"rest_id":"1OtherSpaceID"}}]}]}}}}`
)

// spaceFake is a fake x.com with one live Space and the Periscope services.
func spaceFake(t *testing.T) *fakex.X {
	fx := guestFake(t)
	fx.On("AudioSpaceById", spaceByIDJSON)
	fx.On("live_video_stream/status/28_99", streamJSON)
	fx.On("AudioSpaceSearch", searchJSON)
	fx.On("proxsee-cf.pscp.tv/api/v2/", `{"ok":true}`)
	fx.On("guest-cf.pscp.tv/api/v1/", `{"ok":true}`)
	fx.On("AuthenticatePeriscope", `{"data":{"authenticate_periscope":"JWT"}}`)
	fx.On("/api/v2/loginTwitterToken", `{"cookie":"PCOOKIE","user":{"id":"P1","twitter_id":"42"}}`)
	fx.On("/api/v2/authorizeToken", `{"authorization_token":"GUEST"}`)
	fx.On("/api/v2/createBroadcast", `{"broadcast":{"id":"NEWSPACE1234"},"access_token":"A","room_id":"NEWSPACE1234"}`)
	return fx
}

func cookieFile(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "cookies.json")
	if err := os.WriteFile(p, []byte(`{"auth_token":"tok","ct0":"csrf"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSpaceGetStreamSearch(t *testing.T) {
	fx := spaceFake(t)
	out, err := cli(t, fx, "space", "get", "https://x.com/i/spaces/"+spaceID+"/peek")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Go time  [Running]  https://x.com/i/spaces/" + spaceID, "host id 42", "listeners 17", "speakers 1", "started 2023-11-14 22:13 UTC"} {
		if !strings.Contains(out, want) {
			t.Errorf("get lacks %q:\n%s", want, out)
		}
	}
	if out, err = cli(t, fx, "space", "stream", spaceID); err != nil || strings.TrimSpace(out) != "https://hls.example/a.m3u8" {
		t.Fatalf("stream: %q, %v", out, err)
	}
	if out, err = cli(t, fx, "--json", "space", "get", spaceID); err != nil || !strings.Contains(out, `"title": "Go time"`) {
		t.Fatalf("json: %q, %v", out, err)
	}

	// Search needs a logged-in session.
	if _, err := cli(t, fx, "space", "search", "go"); err == nil || !strings.Contains(err.Error(), "logged-in") {
		t.Fatalf("guest search: %v", err)
	}
	out, err = cli(t, fx, "--cookies", cookieFile(t), "space", "search", "-n", "1", "-upcoming", "go", "lang")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, "https://x.com/i/spaces/") != 1 || !strings.Contains(fx.Last("AudioSpaceSearch").Body, `"filter":"Upcoming"`) ||
		!strings.Contains(fx.Last("AudioSpaceSearch").Body, `"query":"go lang"`) {
		t.Fatalf("search: %s / %s", out, fx.Last("AudioSpaceSearch").Body)
	}

	// No such Space; a Space without a stream.
	fx.On("AudioSpaceById", `{"data":{"audioSpace":{}}}`)
	if _, err := cli(t, fx, "space", "get", "1NoSuchSpaceX"); !errors.Is(err, twitg0.ErrNotFound) {
		t.Fatalf("missing space: %v", err)
	}
	fx.On("AudioSpaceById", strings.Replace(spaceByIDJSON, `"media_key":"28_99",`, "", 1))
	if _, err := cli(t, fx, "space", "stream", spaceID); err == nil || !strings.Contains(err.Error(), "no stream") {
		t.Fatalf("no stream: %v", err)
	}
}

func TestSpaceUsage(t *testing.T) {
	ogg := filepath.Join("..", "..", "spaces", "voice", "testdata", "tone.ogg")
	notOgg := filepath.Join(t.TempDir(), "x.mp3")
	os.WriteFile(notOgg, []byte("ID3 not ogg at all......................."), 0o600)
	fx := fakex.New(t)
	for _, args := range [][]string{
		{"space"}, {"space", "nope"}, {"space", "get"}, {"space", "get", "a", "b"}, {"space", "search"},
		{"space", "search", "-n", "0", "x"}, {"space", "search", "-upcoming", "-top", "x"},
		{"space", "host"}, {"space", "host", "-audio", notOgg}, {"space", "host", "-audio", "/no/such/file.ogg"},
		{"space", "host", "-audio", ogg, "-controls", "nobody"}, {"space", "host", "-audio", ogg, "-end-after", "-1s"},
		{"space", "host", "-audio", ogg, "-schedule", "2099-01-01 10:00"}, {"space", "host", "-schedule", "2001-01-01 10:00"},
		{"space", "host", "-schedule", "tomorrow"}, {"space", "host", "-audio", ogg, "extra"},
	} {
		if _, err := cli(t, fx, args...); !errors.Is(err, errUsage) {
			t.Errorf("%q: want errUsage, got %v", args, err)
		}
	}
	if len(fx.Calls()) != 0 {
		t.Error("usage errors must not reach x.com")
	}
}

// fakeSession stands in for the WebRTC session voice.Host opens.
type fakeSession struct{ closed atomic.Bool }

func (f *fakeSession) Close(context.Context) error { f.closed.Store(true); return nil }

func TestSpaceHost(t *testing.T) {
	ogg := filepath.Join("..", "..", "spaces", "voice", "testdata", "tone.ogg")
	fx := spaceFake(t)
	cookies := cookieFile(t)

	if _, err := cli(t, fx, "space", "host", "-audio", ogg); err == nil || !strings.Contains(err.Error(), "logged-in") {
		t.Fatalf("guest host: %v", err)
	}

	sess := &fakeSession{}
	var hosted voice.HostOptions
	saved := hostSpace
	defer func() { hostSpace = saved }()
	hostSpace = func(_ context.Context, _ *spaces.Spaces, created *spaces.CreatedSpace, o voice.HostOptions) (interface{ Close(context.Context) error }, error) {
		if created.BroadcastID != "NEWSPACE1234" {
			t.Errorf("hosting %q", created.BroadcastID)
		}
		hosted = o
		return sess, nil
	}

	// -end-after stops the 10 s file early, and the Space is ended.
	start := time.Now()
	out, err := cli(t, fx, "--cookies", cookies, "space", "host", "-audio", ogg, "-title", "Demo", "-controls", "approval",
		"-end-after", "150ms", "-interface", "eth9")
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("host took %v", d)
	}
	if !strings.Contains(out, "live: https://x.com/i/spaces/NEWSPACE1234") || !strings.Contains(out, "ended") {
		t.Fatalf("output: %s", out)
	}
	var meta map[string]any
	_ = json.Unmarshal([]byte(fx.Last("/api/v2/createBroadcast").Body), &meta)
	if meta["title"] != "Demo" || meta["conversation_controls"] != float64(0) || meta["scheduled_start_time"] != float64(0) {
		t.Fatalf("createBroadcast: %v", meta)
	}
	if !strings.Contains(fx.Last("/api/v2/endBroadcast").Body, "NEWSPACE1234") || !sess.closed.Load() {
		t.Fatal("the Space must be ended and the session closed")
	}
	if hosted.AudioTrack == nil || hosted.SettingEngine == nil {
		t.Fatalf("host options: %+v", hosted)
	}

	// A failure to go live still ends the Space it created.
	before := fx.Count("/api/v2/endBroadcast")
	hostSpace = func(context.Context, *spaces.Spaces, *spaces.CreatedSpace, voice.HostOptions) (interface{ Close(context.Context) error }, error) {
		return nil, errors.New("janus said no")
	}
	if _, err := cli(t, fx, "--cookies", cookies, "space", "host", "-audio", ogg); err == nil || !strings.Contains(err.Error(), "janus said no") {
		t.Fatalf("failed host: %v", err)
	}
	if fx.Count("/api/v2/endBroadcast") != before+1 {
		t.Fatal("a Space that failed to go live must be ended")
	}

	// Scheduling creates the Space for later and plays nothing.
	out, err = cli(t, fx, "--cookies", cookies, "space", "host", "-schedule", "2099-01-02T15:04:05Z", "-title", "Later")
	if err != nil || !strings.Contains(out, "scheduled for") || !strings.Contains(out, "NEWSPACE1234") {
		t.Fatalf("schedule: %q, %v", out, err)
	}
	_ = json.Unmarshal([]byte(fx.Last("/api/v2/createBroadcast").Body), &meta)
	if meta["scheduled_start_time"] != float64(4071049445000) {
		t.Fatalf("scheduled_start_time %v", meta["scheduled_start_time"])
	}

	// space end.
	if out, err = cli(t, fx, "--cookies", cookies, "space", "end", "https://x.com/i/spaces/"+spaceID); err != nil || !strings.Contains(out, "ended") ||
		!strings.Contains(fx.Last("/api/v2/endBroadcast").Body, spaceID) {
		t.Fatalf("end: %q, %v", out, err)
	}
}

func TestServeSpaces(t *testing.T) {
	fx := spaceFake(t)
	c, err := twitg0.NewGuest(twitg0.WithHTTPClient(fx))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Activate(context.Background()); err != nil {
		t.Fatal(err)
	}
	base := apiServer(t, c, "")

	r := get(t, base+"/v1/spaces/"+spaceID)
	if r.status != 200 || r.body["title"] != "Go time" || r.body["state"] != "Running" || r.body["participant_count"] != float64(17) ||
		r.body["url"] != "https://x.com/i/spaces/"+spaceID || r.body["started_at"] != "2023-11-14T22:13:21Z" || r.body["raw"] != nil {
		t.Fatalf("%d %s", r.status, r.text)
	}
	if r := get(t, base+"/v1/spaces/"+spaceID+"/stream"); r.status != 200 || r.body["hls_url"] != "https://hls.example/a.m3u8" {
		t.Fatalf("stream: %d %s", r.status, r.text)
	}
	if r := get(t, base+"/v1/spaces/search?q=go"); r.status != 403 || errorCode(r) != "login_required" {
		t.Fatalf("guest search: %d %s", r.status, r.text)
	}
	if r := get(t, base+"/v1/spaces/search?q=go&filter=nope"); r.status != 400 {
		t.Fatalf("bad filter: %d %s", r.status, r.text)
	}

	logged, lfx := fakex.NewClient(t)
	lfx.On("AudioSpaceById", spaceByIDJSON)
	lfx.On("AudioSpaceSearch", searchJSON)
	lbase := apiServer(t, logged, "")
	r = get(t, lbase+"/v1/spaces/search?q=go&filter=top&count=1&raw=true")
	items, _ := r.body["items"].([]any)
	if r.status != 200 || len(items) != 1 || items[0].(map[string]any)["raw"] == nil || !strings.Contains(lfx.Last("AudioSpaceSearch").Body, `"filter":"Top"`) {
		t.Fatalf("search: %d %s", r.status, r.text)
	}

	fx.On("AudioSpaceById", `{"data":{"audioSpace":{}}}`)
	if r := get(t, base+"/v1/spaces/1NoSuchSpaceX"); r.status != 404 || errorCode(r) != "not_found" {
		t.Fatalf("missing: %d %s", r.status, r.text)
	}
	fx.On("AudioSpaceById", strings.Replace(spaceByIDJSON, `"media_key":"28_99",`, "", 1))
	if r := get(t, base+"/v1/spaces/"+spaceID+"/stream"); r.status != 404 {
		t.Fatalf("no stream: %d %s", r.status, r.text)
	}
}
