package voice

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/spaces"
)

// TestLiveHost hosts a real Space for about ten seconds, playing
// testdata/tone.ogg, and ends it. It is a write on the account (a public
// Space appears on its profile), so it needs its own opt-in on top of the
// cookies:
//
//	TWITG0_LIVE_HOST=1 TWITG0_COOKIES=cookies.json go test -run TestLiveHost -v ./spaces/voice
//
// The Space is ended in a cleanup, also when the test fails.
func TestLiveHost(t *testing.T) {
	cookies := os.Getenv("TWITG0_COOKIES")
	if os.Getenv("TWITG0_LIVE_HOST") != "1" || cookies == "" {
		t.Skip("set TWITG0_LIVE_HOST=1 and TWITG0_COOKIES to host a real Space")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c, err := twitg0.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.LoadCookies(cookies); err != nil {
		t.Fatal(err)
	}
	sp := spaces.New(c)

	created, err := sp.CreateSpace(ctx, "twitg0 live test", spaces.SpaceSpeakersByApproval, nil)
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	id := created.BroadcastID
	t.Logf("created https://x.com/i/spaces/%s", id)
	t.Cleanup(func() {
		endCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := sp.EndSpace(endCtx, id); err != nil {
			t.Errorf("EndSpace: %v (end it by hand: twitg0 space end %s)", err, id)
		}
	})

	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "twitg0")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := Host(ctx, sp, created, HostOptions{AudioTrack: track})
	if err != nil {
		t.Fatalf("Host: %v", err)
	}
	t.Cleanup(func() { sess.Close(context.Background()) })
	t.Logf("WebRTC up: publisher %d, Janus session %d", sess.PublisherID, sess.Janus.SessionID)

	f, err := os.Open("testdata/tone.ogg")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	played := make(chan error, 1)
	go func() { played <- PlayOgg(ctx, track, f) }()

	// X reports the Space live within a few seconds of the publish.
	var state spaces.SpaceState
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
		space, err := sp.GetSpace(ctx, id)
		if err != nil {
			t.Logf("GetSpace: %v", err)
			continue
		}
		state = space.State
		if state == spaces.SpaceStateRunning {
			if u, err := sp.StreamURL(ctx, space); err == nil && u != "" {
				t.Logf("live, HLS %s", u)
			} else {
				t.Logf("live, no HLS URL yet (%v)", err)
			}
			break
		}
	}
	if state != spaces.SpaceStateRunning {
		t.Fatalf("the Space never reported Running (last state %q)", state)
	}
	if err := <-played; err != nil {
		t.Fatalf("PlayOgg: %v", err)
	}
	t.Log("played the whole file")
}
