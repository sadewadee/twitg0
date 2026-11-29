package voice_test

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/pion/webrtc/v4/pkg/media/oggreader"
	"github.com/pion/webrtc/v4/pkg/media/oggwriter"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/voice"
)

// Speak an Ogg/Opus file into a Space, as a speaker the host approved or in
// a Space open to everyone. Make the file with, e.g.,
//
//	ffmpeg -i in.mp3 -c:a libopus -ar 48000 -ac 2 -page_duration 20000 out.ogg
func ExampleSpeak() {
	ctx := context.Background()
	client, err := twitg0.New()
	if err != nil {
		log.Fatal(err)
	}
	client.SetCookies(map[string]string{"auth_token": "...", "ct0": "..."})
	spaces := client.Spaces()

	space, err := spaces.GetSpace(ctx, "1DXGydznBYWKM")
	if err != nil {
		log.Fatal(err)
	}
	track, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "twitg0")
	if err != nil {
		log.Fatal(err)
	}
	session, err := voice.Speak(ctx, spaces, space, track, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close(ctx)

	f, err := os.Open("out.ogg")
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	ogg, _, err := oggreader.NewWith(f)
	if err != nil {
		log.Fatal(err)
	}
	// One Ogg page holds one 20 ms Opus packet when the file was made
	// with -page_duration 20000; the granule position says how much audio
	// the page ends at, so the pause is the time the page covers.
	var last uint64
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		page, header, err := ogg.ParseNextPage()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			log.Fatal(err)
		}
		d := time.Duration(float64(header.GranulePosition-last) / 48000 * float64(time.Second))
		last = header.GranulePosition
		if err := track.WriteSample(media.Sample{Data: page, Duration: d}); err != nil {
			log.Fatal(err)
		}
		time.Sleep(d)
	}
}

// Listen to a Space and record its audio to an Ogg file.
func ExampleListen() {
	ctx := context.Background()
	client, err := twitg0.New()
	if err != nil {
		log.Fatal(err)
	}
	client.SetCookies(map[string]string{"auth_token": "...", "ct0": "..."})
	spaces := client.Spaces()

	space, err := spaces.GetSpace(ctx, "1DXGydznBYWKM")
	if err != nil {
		log.Fatal(err)
	}
	session, err := voice.Listen(ctx, spaces, space, &voice.ListenOptions{
		OnTrack: func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
			w, err := oggwriter.New("space.ogg", 48000, 2)
			if err != nil {
				log.Print(err)
				return
			}
			go func() {
				defer w.Close()
				for {
					pkt, _, err := track.ReadRTP()
					if err != nil {
						return
					}
					_ = w.WriteRTP(pkt)
				}
			}()
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close(ctx)
	time.Sleep(time.Minute)
}

// Host a new Space: create it live, then publish audio into it.
func ExampleHost() {
	ctx := context.Background()
	client, err := twitg0.New()
	if err != nil {
		log.Fatal(err)
	}
	client.SetCookies(map[string]string{"auth_token": "...", "ct0": "..."})
	spaces := client.Spaces()

	created, err := spaces.CreateLiveSpace(ctx, "hello from twitg0", twitg0.SpaceSpeakersEveryone, nil, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer spaces.EndSpace(ctx, created.BroadcastID)

	track, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "twitg0")
	if err != nil {
		log.Fatal(err)
	}
	session, err := voice.Host(ctx, spaces, created, track, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close(ctx)
	// ... write Opus samples to track, as in ExampleSpeak ...
	time.Sleep(time.Minute)
}
