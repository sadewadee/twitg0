package twitg0

import (
	"context"
	"os"
	"strings"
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

	// Raw is the media entity as X sent it (sizes, features, focus rects...).
	Raw map[string]any `json:"-"`

	s *session
}

// Stream is one encoded variant of a video or GIF.
type Stream struct {
	URL         string
	Bitrate     int
	ContentType string

	s *session
}

func newMedia(s *session, data map[string]any) *Media {
	m := &Media{
		s: s, Raw: data,
		ID:             getStr(data, "id_str"),
		Type:           getStr(data, "type"),
		DisplayURL:     getStr(data, "display_url"),
		ExpandedURL:    getStr(data, "expanded_url"),
		MediaURL:       getStr(data, "media_url_https"),
		URL:            getStr(data, "url"),
		SourceStatusID: getStr(data, "source_status_id_str"),
		SourceUserID:   getStr(data, "source_user_id_str"),
		Width:          int(getInt(data, "original_info", "width")),
		Height:         int(getInt(data, "original_info", "height")),
		DurationMillis: int(getInt(data, "video_info", "duration_millis")),
	}
	m.AspectRatio = [2]int{
		int(getInt(data, "video_info", "aspect_ratio", 0)),
		int(getInt(data, "video_info", "aspect_ratio", 1)),
	}
	for _, v := range getSlice(data, "video_info", "variants") {
		ct := firstNonEmpty(getStr(v, "content_type"), getStr(v, "content-type"))
		if m.Type == MediaVideo && !strings.HasPrefix(ct, "video") {
			continue
		}
		m.Streams = append(m.Streams, &Stream{s: s, URL: getStr(v, "url"), Bitrate: int(getInt(v, "bitrate")), ContentType: ct})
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
	return m.s.download(ctx, m.MediaURL)
}

// Download saves the media at MediaURL to path.
func (m *Media) Download(ctx context.Context, path string) error {
	return saveTo(path)(m.Get(ctx))
}

// Get downloads the stream.
func (s *Stream) Get(ctx context.Context) ([]byte, error) {
	return s.s.download(ctx, s.URL)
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
func (c *Client) sessionOrNil() *session {
	if c == nil {
		return nil
	}
	return c.session
}
