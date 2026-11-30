package voice

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
)

// oggPage builds one Ogg page from raw lacing values and data.
func oggPage(lacing []byte, data []byte) []byte {
	h := make([]byte, 27, 27+len(lacing)+len(data))
	copy(h, "OggS")
	h[26] = byte(len(lacing))
	return append(append(h, lacing...), data...)
}

// lace is the lacing of one whole packet of n bytes.
func lace(n int) []byte {
	var l []byte
	for ; n >= 255; n -= 255 {
		l = append(l, 255)
	}
	return append(l, byte(n))
}

func TestReadOggOpusFixture(t *testing.T) {
	f, err := os.Open("testdata/tone.ogg") // 10 s, 20 ms frames, several packets per page
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var n int
	var total time.Duration
	for p, err := range ReadOggOpus(f) {
		if err != nil {
			t.Fatal(err)
		}
		if p.Duration != 20*time.Millisecond {
			t.Fatalf("packet %d: %v", n, p.Duration)
		}
		n++
		total += p.Duration
	}
	// 10 s of audio plus the encoder's pre-skip, in 20 ms packets.
	if n < 500 || n > 502 || total < 10*time.Second || total > 10*time.Second+60*time.Millisecond {
		t.Fatalf("%d packets, %v", n, total)
	}
}

func TestReadOggOpusSplitsAndJoinsPackets(t *testing.T) {
	head := append([]byte("OpusHead"), 1, 2, 0x38, 1, 0x80, 0xbb, 0, 0, 0, 0, 0)
	tags := []byte("OpusTagsxx")
	celt20 := func(fill byte, n int) []byte { // CELT, 20 ms, one frame
		p := bytes.Repeat([]byte{fill}, n)
		p[0] = 31 << 3
		return p
	}
	a, b, big := celt20(1, 10), celt20(2, 20), celt20(3, 300)
	var stream []byte
	stream = append(stream, oggPage(lace(len(head)), head)...)
	stream = append(stream, oggPage(lace(len(tags)), tags)...)
	// Two packets on one page, then a 300-byte packet split across two
	// pages (255 on the first, 45 on the next).
	stream = append(stream, oggPage(append(lace(len(a)), lace(len(b))...), append(append([]byte{}, a...), b...))...)
	stream = append(stream, oggPage([]byte{255}, big[:255])...)
	stream = append(stream, oggPage([]byte{45}, big[255:])...)

	var got [][]byte
	for p, err := range ReadOggOpus(bytes.NewReader(stream)) {
		if err != nil {
			t.Fatal(err)
		}
		if p.Duration != 20*time.Millisecond {
			t.Fatalf("duration %v", p.Duration)
		}
		got = append(got, p.Data)
	}
	if len(got) != 3 || !bytes.Equal(got[0], a) || !bytes.Equal(got[1], b) || !bytes.Equal(got[2], big) {
		t.Fatalf("packets %d: %v", len(got), got)
	}

	for name, in := range map[string][]byte{
		"empty":          nil,
		"not ogg":        []byte("ID3 this is an mp3 header, not ogg........"),
		"no OpusHead":    oggPage(lace(4), []byte("abcd")),
		"truncated page": oggPage(lace(10), []byte("OpusHead"))[:30],
	} {
		var err error
		for _, e := range ReadOggOpus(bytes.NewReader(in)) {
			err = e
		}
		if !errors.Is(err, ErrNotOggOpus) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOpusPacketDuration(t *testing.T) {
	for _, tc := range []struct {
		p    []byte
		want time.Duration
	}{
		{[]byte{0 << 3}, 10 * time.Millisecond},       // SILK 10 ms
		{[]byte{3 << 3}, 60 * time.Millisecond},       // SILK 60 ms
		{[]byte{13 << 3}, 20 * time.Millisecond},      // hybrid 20 ms
		{[]byte{16 << 3}, 2500 * time.Microsecond},    // CELT 2.5 ms
		{[]byte{31<<3 | 1}, 40 * time.Millisecond},    // two CELT 20 ms frames
		{[]byte{31<<3 | 3, 3}, 60 * time.Millisecond}, // code 3, three frames
		{[]byte{31<<3 | 3}, 0},                        // code 3 without its count
		{nil, 0},
	} {
		if got := OpusPacketDuration(tc.p); got != tc.want {
			t.Errorf("%x: %v, want %v", tc.p, got, tc.want)
		}
	}
}

type sampleLog struct {
	samples []media.Sample
	at      []time.Duration
	now     *time.Duration
}

func (l *sampleLog) WriteSample(s media.Sample) error {
	l.samples = append(l.samples, s)
	l.at = append(l.at, *l.now)
	return nil
}

func TestPlayOggPacesInRealTime(t *testing.T) {
	// A fake clock: sleeping moves it on, and every write costs 3 ms, which
	// the pacing must absorb instead of drifting.
	var now time.Duration
	base := time.Unix(0, 0)
	saved := clock
	defer func() { clock = saved }()
	clock.now = func() time.Time { return base.Add(now) }
	clock.sleep = func(ctx context.Context, d time.Duration) error {
		if d > 0 {
			now += d
		}
		return ctx.Err()
	}
	log := &sampleLog{now: &now}
	w := writerFunc(func(s media.Sample) error {
		err := log.WriteSample(s)
		now += 3 * time.Millisecond
		return err
	})
	f, err := os.Open("testdata/tone.ogg")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := PlayOgg(context.Background(), w, f); err != nil {
		t.Fatal(err)
	}
	if len(log.samples) < 500 {
		t.Fatalf("%d samples", len(log.samples))
	}
	for i, at := range log.at {
		if want := time.Duration(i) * 20 * time.Millisecond; at != want {
			t.Fatalf("sample %d went out at %v, want %v", i, at, want)
		}
		if log.samples[i].Duration != 20*time.Millisecond || len(log.samples[i].Data) == 0 {
			t.Fatalf("sample %d: %+v", i, log.samples[i])
		}
	}

	// A done context stops playback.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f2, _ := os.Open("testdata/tone.ogg")
	defer f2.Close()
	if err := PlayOgg(ctx, w, f2); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

type writerFunc func(media.Sample) error

func (f writerFunc) WriteSample(s media.Sample) error { return f(s) }
