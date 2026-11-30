package voice

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
)

// OpusPacket is one Opus packet of an Ogg stream and how much audio it
// carries.
type OpusPacket struct {
	Data     []byte
	Duration time.Duration
}

// ErrNotOggOpus: the input is not an Ogg stream that starts with an Opus
// identification header.
var ErrNotOggOpus = errors.New("voice: not an Ogg/Opus stream")

// ReadOggOpus yields the audio packets of an Ogg/Opus stream (an .ogg or
// .opus file), in order, skipping the OpusHead and OpusTags headers. A
// page may hold several packets and a packet may span pages; both are
// handled. A read or format error is yielded as the last pair.
//
// Anything else converts with ffmpeg:
//
//	ffmpeg -i input.mp3 -c:a libopus -b:a 64k -ar 48000 -ac 2 -frame_duration 20 out.ogg
func ReadOggOpus(r io.Reader) iter.Seq2[OpusPacket, error] {
	return func(yield func(OpusPacket, error) bool) {
		br := bufio.NewReader(r)
		var pending []byte // a packet continued on the next page
		n := 0
		for {
			segments, data, err := readOggPage(br)
			if err == io.EOF {
				if n == 0 {
					yield(OpusPacket{}, ErrNotOggOpus)
				}
				return
			}
			if err != nil {
				yield(OpusPacket{}, err)
				return
			}
			off := 0
			for _, lace := range segments {
				pending = append(pending, data[off:off+int(lace)]...)
				off += int(lace)
				if lace == 255 {
					continue // the packet goes on in the next segment
				}
				packet := pending
				pending = nil
				n++
				switch {
				case n == 1:
					if !bytes.HasPrefix(packet, []byte("OpusHead")) {
						yield(OpusPacket{}, ErrNotOggOpus)
						return
					}
					continue
				case n == 2 && bytes.HasPrefix(packet, []byte("OpusTags")):
					continue
				case len(packet) == 0:
					continue
				}
				if !yield(OpusPacket{Data: packet, Duration: OpusPacketDuration(packet)}, nil) {
					return
				}
			}
		}
	}
}

// readOggPage reads one Ogg page: its segment table and its data.
func readOggPage(r *bufio.Reader) (segments, data []byte, err error) {
	var h [27]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		if err == io.ErrUnexpectedEOF {
			return nil, nil, fmt.Errorf("%w: truncated page header", ErrNotOggOpus)
		}
		return nil, nil, err
	}
	if string(h[:4]) != "OggS" || h[4] != 0 {
		return nil, nil, fmt.Errorf("%w: no Ogg page at this point", ErrNotOggOpus)
	}
	segments = make([]byte, h[26])
	if _, err := io.ReadFull(r, segments); err != nil {
		return nil, nil, fmt.Errorf("%w: truncated segment table", ErrNotOggOpus)
	}
	size := 0
	for _, s := range segments {
		size += int(s)
	}
	data = make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, nil, fmt.Errorf("%w: truncated page", ErrNotOggOpus)
	}
	return segments, data, nil
}

// OpusPacketDuration is the audio an Opus packet carries, read from its
// TOC byte (RFC 6716, section 3.1); 0 for a malformed packet.
func OpusPacketDuration(p []byte) time.Duration {
	if len(p) == 0 {
		return 0
	}
	toc := p[0]
	config := toc >> 3
	var frame time.Duration
	switch {
	case config < 12: // SILK: 10, 20, 40, 60 ms
		frame = []time.Duration{10, 20, 40, 60}[config%4] * time.Millisecond
	case config < 16: // hybrid: 10, 20 ms
		frame = []time.Duration{10, 20}[config%2] * time.Millisecond
	default: // CELT: 2.5, 5, 10, 20 ms
		frame = []time.Duration{2500, 5000, 10000, 20000}[config%4] * time.Microsecond
	}
	frames := 1
	switch toc & 3 {
	case 1, 2:
		frames = 2
	case 3:
		if len(p) < 2 {
			return 0
		}
		frames = int(p[1] & 0x3f)
	}
	return frame * time.Duration(frames)
}

// SampleWriter takes audio samples; a *webrtc.TrackLocalStaticSample is
// one.
type SampleWriter interface {
	WriteSample(media.Sample) error
}

// clock is what PlayOgg paces itself with; tests replace it.
var clock = struct {
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}{
	now: time.Now,
	sleep: func(ctx context.Context, d time.Duration) error {
		if d <= 0 {
			return ctx.Err()
		}
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	},
}

// PlayOgg writes the packets of an Ogg/Opus stream to w in real time, as
// a live source would: each packet goes out when the audio before it has
// played. Pacing follows the start time, so a slow write does not drift
// the stream. It returns at the end of the stream (nil), when ctx is done,
// or on the first error.
func PlayOgg(ctx context.Context, w SampleWriter, r io.Reader) error {
	start := clock.now()
	var elapsed time.Duration
	for p, err := range ReadOggOpus(r) {
		if err != nil {
			return err
		}
		if err := clock.sleep(ctx, start.Add(elapsed).Sub(clock.now())); err != nil {
			return err
		}
		if err := w.WriteSample(media.Sample{Data: p.Data, Duration: p.Duration}); err != nil {
			return err
		}
		elapsed += p.Duration
	}
	return nil
}
