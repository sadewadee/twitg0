package media

import (
	"context"
	"testing"
	"time"

	"github.com/sadewadee/twitg0/internal/fakex"
)

func TestGetSubtitles(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.OnFunc("video.twimg.com/ext_tw_video/1/pu/pl/master.m3u8", func(fakex.Call) (int, string) {
		return 200, "#EXTM3U\n" +
			`#EXT-X-MEDIA:NAME="Audio",TYPE=AUDIO,GROUP-ID="audio-32000",URI="/a.m3u8"` + "\n" +
			`#EXT-X-MEDIA:NAME="English",TYPE=SUBTITLES,GROUP-ID="subs",LANGUAGE="en",URI="/subtitles/1/en.m3u8"` + "\n" +
			"#EXT-X-STREAM-INF:BANDWIDTH=256000\n/v.m3u8\n"
	})
	fx.OnFunc("video.twimg.com/subtitles/1/en.m3u8", func(fakex.Call) (int, string) {
		return 200, "#EXTM3U\n#EXT-X-TARGETDURATION:60\n#EXTINF:60.0,\n/subtitles/1/en-0.vtt\n#EXT-X-ENDLIST\n"
	})
	fx.OnFunc("video.twimg.com/subtitles/1/en-0.vtt", func(fakex.Call) (int, string) {
		return 200, "WEBVTT\n\nNOTE made by a test\n\n1\n00:00:00.500 --> 00:00:02.000 align:start\nHello\nworld\n\n01:00:03.250 --> 01:00:04.000\nBye\n"
	})

	video := Parse(c, map[string]any{
		"type": "video",
		"video_info": map[string]any{"variants": []any{
			map[string]any{"content_type": "video/mp4", "url": "https://video.twimg.com/v.mp4"},
			map[string]any{"content_type": "application/x-mpegURL", "url": "https://video.twimg.com/ext_tw_video/1/pu/pl/master.m3u8"},
		}},
	})
	caps, err := video.GetSubtitles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(caps) != 2 {
		t.Fatalf("got %d captions: %+v", len(caps), caps)
	}
	if caps[0].Start != 500*time.Millisecond || caps[0].End != 2*time.Second || caps[0].Text != "Hello\nworld" {
		t.Errorf("first caption: %+v", caps[0])
	}
	if caps[1].Start != time.Hour+3250*time.Millisecond || caps[1].Text != "Bye" {
		t.Errorf("second caption: %+v", caps[1])
	}
	// The playlists are fetched like the browser does: no bearer, no cookies.
	call := fx.Last("master.m3u8")
	if call.Header.Get("Authorization") != "" || call.Header.Get("Cookie") != "" {
		t.Errorf("API credentials sent to the video CDN: %v", call.Header)
	}

	photo := Parse(c, map[string]any{"type": "photo"})
	if caps, err := photo.GetSubtitles(context.Background()); err != nil || caps != nil {
		t.Errorf("photo: %v %v", caps, err)
	}
}
