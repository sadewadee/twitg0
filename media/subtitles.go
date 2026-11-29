package media

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// Caption is one cue of a video's subtitles.
type Caption struct {
	Start time.Duration
	End   time.Duration
	Text  string
}

const videoBaseURL = "https://video.twimg.com"

// GetSubtitles fetches the subtitles of a video. It returns nil without an
// error when the media is not a video or has no subtitles.
func (m *Media) GetSubtitles(ctx context.Context) ([]Caption, error) {
	if m.s == nil {
		return nil, twitg0.ErrDetached
	}
	var playlistURL string
	for _, v := range jsonx.Slice(m.Raw, "video_info", "variants") {
		if jsonx.Str(v, "content_type") == "application/x-mpegURL" {
			playlistURL = jsonx.Str(v, "url")
			break
		}
	}
	if playlistURL == "" {
		return nil, nil
	}
	master, err := m.fetchText(ctx, playlistURL)
	if err != nil {
		return nil, err
	}
	subsURI := hlsSubtitlesURI(master)
	if subsURI == "" {
		return nil, nil
	}
	subs, err := m.fetchText(ctx, videoBaseURL+subsURI)
	if err != nil {
		return nil, err
	}
	segment := hlsFirstSegment(subs)
	if segment == "" {
		return nil, nil
	}
	vtt, err := m.fetchText(ctx, videoBaseURL+segment)
	if err != nil {
		return nil, err
	}
	return parseWebVTT(vtt), nil
}

// fetchText gets a playlist the way the web client does: with a
// transaction id but none of the API headers.
func (m *Media) fetchText(ctx context.Context, rawURL string) (string, error) {
	data, resp, err := m.s.Get(ctx, rawURL, &core.Call{Header: http.Header{}})
	if err != nil {
		return "", err
	}
	if s, ok := data.(string); ok {
		return s, nil
	}
	return string(resp.Body), nil
}

var hlsAttrRe = regexp.MustCompile(`([A-Z0-9-]+)=("[^"]*"|[^,]*)`)

// hlsSubtitlesURI returns the URI of the first SUBTITLES rendition of an
// HLS master playlist, or "".
func hlsSubtitlesURI(playlist string) string {
	for _, line := range strings.Split(playlist, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "#EXT-X-MEDIA:") {
			continue
		}
		attrs := map[string]string{}
		for _, a := range hlsAttrRe.FindAllStringSubmatch(line[len("#EXT-X-MEDIA:"):], -1) {
			attrs[a[1]] = strings.Trim(a[2], `"`)
		}
		if attrs["TYPE"] == "SUBTITLES" {
			return attrs["URI"]
		}
	}
	return ""
}

// hlsFirstSegment returns the URI of the first segment of an HLS media
// playlist, or "".
func hlsFirstSegment(playlist string) string {
	for _, line := range strings.Split(playlist, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			return line
		}
	}
	return ""
}

// parseWebVTT extracts the cues of a WebVTT document. Header, NOTE and
// STYLE blocks and cue identifiers are skipped; cue settings are ignored.
func parseWebVTT(doc string) []Caption {
	doc = strings.ReplaceAll(strings.TrimPrefix(doc, "\ufeff"), "\r\n", "\n")
	var out []Caption
	for _, block := range strings.Split(doc, "\n\n") {
		lines := strings.Split(strings.Trim(block, "\n"), "\n")
		for i, line := range lines {
			from, to, ok := strings.Cut(line, "-->")
			if !ok {
				continue
			}
			start, ok1 := parseVTTTime(from)
			end, ok2 := parseVTTTime(strings.Fields(to + " x")[0])
			if ok1 && ok2 {
				out = append(out, Caption{Start: start, End: end, Text: strings.Join(lines[i+1:], "\n")})
			}
			break
		}
	}
	return out
}

// parseVTTTime parses "[hh:]mm:ss.mmm".
func parseVTTTime(s string) (time.Duration, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	secs, err := strconv.ParseFloat(parts[len(parts)-1], 64)
	if err != nil {
		return 0, false
	}
	d := time.Duration(secs * float64(time.Second))
	unit := time.Minute
	for i := len(parts) - 2; i >= 0; i-- {
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			return 0, false
		}
		d += time.Duration(n) * unit
		unit *= 60
	}
	return d, true
}
