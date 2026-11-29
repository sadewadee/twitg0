package media

import (
	"context"
	"os"
	"strings"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// Media types as X names them.
const (
	MediaPhoto       = "photo"
	MediaVideo       = "video"
	MediaAnimatedGIF = "animated_gif"
)

// Media is a photo, video or animated GIF attached to a tweet.
type Media struct {
	ID             string
	Type           string // MediaPhoto, MediaVideo or MediaAnimatedGIF
	DisplayURL     string
	ExpandedURL    string
	MediaURL       string // the image, or the poster frame of a video
	URL            string // the t.co link
	SourceStatusID string
	SourceUserID   string
	Width          int
	Height         int

	// Video and GIF only.
	DurationMillis int
	AspectRatio    [2]int
	// Streams are the playable variants. For a video only the video/*
	// variants are listed; the HLS playlist stays in Raw.
	Streams []*Stream

	// As X sent them: the rendition sizes ("thumb", "small", "large"...),
	// the original dimensions with the focus rectangles X crops to, the
	// photo's features (detected faces), and a video's video_info.
	Sizes        map[string]any
	OriginalInfo map[string]any
	FocusRects   []any
	Features     map[string]any
	VideoInfo    map[string]any

	// Raw is the media entity as X sent it.
	Raw map[string]any `json:"-"`

	s *core.Session
}

// Stream is one encoded variant of a video or GIF.
type Stream struct {
	URL         string
	Bitrate     int
	ContentType string

	s *core.Session
}

// Parse builds a Media from a media entity as X sends it. c may be nil;
// the result then cannot download.
func Parse(c *twitg0.Client, data map[string]any) *Media {
	m := &Media{
		s: sessionOrNil(c), Raw: data,
		ID:             jsonx.Str(data, "id_str"),
		Type:           jsonx.Str(data, "type"),
		DisplayURL:     jsonx.Str(data, "display_url"),
		ExpandedURL:    jsonx.Str(data, "expanded_url"),
		MediaURL:       jsonx.Str(data, "media_url_https"),
		URL:            jsonx.Str(data, "url"),
		SourceStatusID: jsonx.Str(data, "source_status_id_str"),
		SourceUserID:   jsonx.Str(data, "source_user_id_str"),
		Width:          int(jsonx.Int(data, "original_info", "width")),
		Height:         int(jsonx.Int(data, "original_info", "height")),
		DurationMillis: int(jsonx.Int(data, "video_info", "duration_millis")),
		Sizes:          jsonx.Map(data, "sizes"),
		OriginalInfo:   jsonx.Map(data, "original_info"),
		FocusRects:     jsonx.Slice(data, "original_info", "focus_rects"),
		Features:       jsonx.Map(data, "features"),
		VideoInfo:      jsonx.Map(data, "video_info"),
	}
	m.AspectRatio = [2]int{
		int(jsonx.Int(data, "video_info", "aspect_ratio", 0)),
		int(jsonx.Int(data, "video_info", "aspect_ratio", 1)),
	}
	for _, v := range jsonx.Slice(data, "video_info", "variants") {
		ct := jsonx.FirstNonEmpty(jsonx.Str(v, "content_type"), jsonx.Str(v, "content-type"))
		if m.Type == MediaVideo && !strings.HasPrefix(ct, "video") {
			continue
		}
		m.Streams = append(m.Streams, &Stream{s: m.s, URL: jsonx.Str(v, "url"), Bitrate: int(jsonx.Int(v, "bitrate")), ContentType: ct})
	}
	return m
}

// SourceURL is the original, full-resolution media URL.
func (m *Media) SourceURL() string {
	if m.MediaURL == "" {
		return ""
	}
	sep := "?"
	if strings.Contains(m.MediaURL, "?") {
		sep = "&"
	}
	return m.MediaURL + sep + "name=orig"
}

// BestStream is the highest-bitrate stream, or nil for a photo.
func (m *Media) BestStream() *Stream {
	var best *Stream
	for _, s := range m.Streams {
		if best == nil || s.Bitrate > best.Bitrate {
			best = s
		}
	}
	return best
}

// Get downloads the media at MediaURL (the image, or a video's poster).
func (m *Media) Get(ctx context.Context) ([]byte, error) {
	return m.s.Download(ctx, m.MediaURL)
}

// Download saves the media at MediaURL to path.
func (m *Media) Download(ctx context.Context, path string) error {
	return saveTo(path)(m.Get(ctx))
}

// Get downloads the stream.
func (s *Stream) Get(ctx context.Context) ([]byte, error) {
	return s.s.Download(ctx, s.URL)
}

// Download saves the stream to path.
func (s *Stream) Download(ctx context.Context, path string) error {
	return saveTo(path)(s.Get(ctx))
}

func saveTo(path string) func([]byte, error) error {
	return func(b []byte, err error) error {
		if err != nil {
			return err
		}
		return os.WriteFile(path, b, 0o644)
	}
}

// sessionOrNil lets models built without a client (tests) still construct.
func sessionOrNil(c *twitg0.Client) *core.Session {
	if c == nil {
		return nil
	}
	return core.From(c)
}
