package media

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// Sensitive content warnings accepted by CreateMetadata.
const (
	MediaWarningAdultContent    = "adult_content"
	MediaWarningGraphicViolence = "graphic_violence"
	MediaWarningOther           = "other"
)

const (
	// mediaUploadSegmentSize is the largest APPEND segment X accepts (8 MB).
	mediaUploadSegmentSize = 8 * 1024 * 1024
	// mediaUploadParallel caps the APPEND requests in flight; each one holds
	// a copy of its segment in memory.
	mediaUploadParallel = 4
)

// UploadMediaOptions tunes Upload. The zero value (or nil) uploads
// without waiting and sniffs the media type from the content.
type UploadMediaOptions struct {
	// WaitForCompletion blocks until X has finished processing the upload.
	// It is ignored for still images, which have no processing status. A
	// GIF needs MediaCategory ("tweet_gif" or "dm_gif") to be waited on.
	WaitForCompletion bool
	// StatusCheckInterval is the pause between status checks; zero follows
	// the delay X asks for.
	StatusCheckInterval time.Duration
	// MediaType is the MIME type; sniffed from the content when empty.
	MediaType string
	// MediaCategory is X's media category, e.g. "tweet_video", "tweet_gif",
	// "dm_gif".
	MediaCategory string
	// IsLongVideo allows videos longer than 2:20 (Premium only).
	IsLongVideo bool
}

// MediaStatus is the processing state of an uploaded media.
type MediaStatus struct {
	MediaID string
	// State is "pending", "in_progress", "succeeded" or "failed"; empty when
	// X reports no processing at all.
	State           string
	CheckAfterSecs  int
	ProgressPercent int
	// Failed is true when processing ended with an error; ErrorName and
	// ErrorMessage describe it.
	Failed       bool
	ErrorName    string
	ErrorMessage string

	// Raw is the status payload as X sent it.
	Raw map[string]any `json:"-"`
}

func newMediaStatus(data map[string]any) *MediaStatus {
	info := jsonx.Map(data, "processing_info")
	return &MediaStatus{
		Raw:             data,
		MediaID:         jsonx.FirstNonEmpty(jsonx.Str(data, "media_id_string"), jsonx.Str(data, "media_id")),
		State:           jsonx.Str(info, "state"),
		CheckAfterSecs:  int(jsonx.Int(info, "check_after_secs")),
		ProgressPercent: int(jsonx.Int(info, "progress_percent")),
		Failed:          jsonx.Has(info, "error") || jsonx.Str(info, "state") == "failed",
		ErrorName:       jsonx.Str(info, "error", "name"),
		ErrorMessage:    jsonx.Str(info, "error", "message"),
	}
}

func mediaUploadEndpoint(isLongVideo bool) string {
	if isLongVideo {
		return api.V11UploadMedia2
	}
	return api.V11UploadMedia
}

// mediaUploadSniff guesses the MIME type of data, or "" when it does not
// look like an image or a video.
func mediaUploadSniff(data []byte) string {
	mt, _, _ := strings.Cut(http.DetectContentType(data), ";")
	// The stdlib only recognises an ISO media file when one of its brands
	// starts with "mp4", which leaves out QuickTime (.mov) and MP4 files
	// that declare only the generic brands.
	if mt == "application/octet-stream" && len(data) >= 12 && string(data[4:8]) == "ftyp" {
		switch brand := string(data[8:12]); {
		case brand == "qt  ":
			mt = "video/quicktime"
		case strings.HasPrefix(brand, "iso"), brand == "avc1", brand == "dash", brand == "mmp4", brand == "M4V ":
			mt = "video/mp4"
		}
	}
	if !strings.HasPrefix(mt, "image/") && !strings.HasPrefix(mt, "video/") {
		return ""
	}
	return mt
}

// mediaUploadSleep waits for d or until ctx is done.
func mediaUploadSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Upload uploads an image, GIF or video and returns its media id, to be
// passed to tweets.Create, tweets.CreateScheduled or a direct message.
func Upload(ctx context.Context, c *twitg0.Client, data []byte, opts *UploadMediaOptions) (string, error) {
	var o UploadMediaOptions
	if opts != nil {
		o = *opts
	}
	if len(data) == 0 {
		return "", fmt.Errorf("twitg0: no media data to upload")
	}
	if o.MediaType == "" {
		if o.MediaType = mediaUploadSniff(data); o.MediaType == "" {
			return "", fmt.Errorf("twitg0: cannot detect the media type; set UploadMediaOptions.MediaType")
		}
	}
	wait := o.WaitForCompletion
	if wait {
		switch {
		case o.MediaType == "image/gif":
			if o.MediaCategory == "" {
				return "", fmt.Errorf("twitg0: MediaCategory (\"tweet_gif\" or \"dm_gif\") is required to wait for a GIF upload")
			}
		case strings.HasPrefix(o.MediaType, "image"):
			// A still image finishes within the upload itself and has no
			// status to poll (STATUS answers 404 for it).
			wait = false
		}
	}
	endpoint := mediaUploadEndpoint(o.IsLongVideo)

	// INIT
	q := url.Values{}
	q.Set("command", "INIT")
	q.Set("total_bytes", strconv.Itoa(len(data)))
	q.Set("media_type", o.MediaType)
	if o.MediaCategory != "" {
		q.Set("media_category", o.MediaCategory)
	}
	resp, _, err := core.From(c).Post(ctx, endpoint, &core.Call{Query: q})
	if err != nil {
		return "", err
	}
	mediaID := jsonx.FirstNonEmpty(jsonx.Str(resp, "media_id_string"), jsonx.Str(resp, "media_id"))
	if mediaID == "" {
		return "", core.NewErr(twitg0.ErrTwitter, "media upload INIT returned no media id")
	}

	// APPEND
	if err := mediaUploadAppendAll(ctx, c, endpoint, mediaID, data); err != nil {
		return "", err
	}

	// FINALIZE
	q = url.Values{}
	q.Set("command", "FINALIZE")
	q.Set("media_id", mediaID)
	if _, _, err := core.From(c).Post(ctx, endpoint, &core.Call{Query: q}); err != nil {
		return "", err
	}

	for wait {
		st, err := CheckStatus(ctx, c, mediaID, o.IsLongVideo)
		if err != nil {
			return "", err
		}
		if st.Failed {
			return "", core.NewErr(twitg0.ErrInvalidMedia, "%s", jsonx.FirstNonEmpty(st.ErrorMessage, st.ErrorName, "media processing failed"))
		}
		// No processing_info at all means there is nothing left to wait for.
		if st.State == "succeeded" || st.State == "" {
			break
		}
		pause := o.StatusCheckInterval
		if pause <= 0 {
			pause = time.Duration(st.CheckAfterSecs) * time.Second
		}
		if pause <= 0 {
			pause = time.Second
		}
		if err := mediaUploadSleep(ctx, pause); err != nil {
			return "", err
		}
	}
	return mediaID, nil
}

// UploadFile uploads the file at path; see Upload.
func UploadFile(ctx context.Context, c *twitg0.Client, path string, opts *UploadMediaOptions) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return Upload(ctx, c, data, opts)
}

// mediaUploadAppendAll sends data in segments, a few at a time, and stops at
// the first failure.
func mediaUploadAppendAll(ctx context.Context, c *twitg0.Client, endpoint, mediaID string, data []byte) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg       sync.WaitGroup
		once     sync.Once
		firstErr error
		slots    = make(chan struct{}, mediaUploadParallel)
	)
	for index, off := 0, 0; off < len(data); index, off = index+1, off+mediaUploadSegmentSize {
		slots <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(index int, segment []byte) {
			defer wg.Done()
			defer func() { <-slots }()
			if err := mediaUploadAppend(ctx, c, endpoint, mediaID, index, segment); err != nil {
				once.Do(func() { firstErr = err; cancel() })
			}
		}(index, data[off:min(off+mediaUploadSegmentSize, len(data))])
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

func mediaUploadAppend(ctx context.Context, c *twitg0.Client, endpoint, mediaID string, index int, segment []byte) error {
	var body bytes.Buffer
	body.Grow(len(segment) + 512)
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("media", "blob")
	if err != nil {
		return err
	}
	if _, err := part.Write(segment); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	q := url.Values{}
	q.Set("command", "APPEND")
	q.Set("media_id", mediaID)
	q.Set("segment_index", strconv.Itoa(index))
	// The JSON content type of the base headers must go: the request has to
	// carry the multipart one, boundary included.
	h := core.From(c).Headers()
	h.Del("Content-Type")
	_, _, err = core.From(c).Post(ctx, endpoint, &core.Call{Header: h, Query: q, Body: body.Bytes(), ContentType: w.FormDataContentType()})
	return err
}

// CheckStatus reports the processing state of an uploaded media. Pass
// the same isLongVideo the upload used.
//
// The status only exists for chunk-processed media (videos, GIFs with a
// category): a still image finishes in one request, and asking about one
// fails with ErrNotFound. That is why Upload does not wait for images.
func CheckStatus(ctx context.Context, c *twitg0.Client, mediaID string, isLongVideo bool) (*MediaStatus, error) {
	q := url.Values{}
	q.Set("command", "STATUS")
	q.Set("media_id", mediaID)
	resp, _, err := core.From(c).Get(ctx, mediaUploadEndpoint(isLongVideo), &core.Call{Query: q})
	if err != nil {
		return nil, err
	}
	return newMediaStatus(jsonx.Map(resp)), nil
}

// CreateMetadata attaches alt text and / or sensitive content warnings
// (the MediaWarning constants) to an uploaded media. Pass "" and nil for the
// parts to leave out; a non-nil empty slice is sent as an empty list.
func CreateMetadata(ctx context.Context, c *twitg0.Client, mediaID, altText string, sensitiveWarning []string) error {
	body := core.Vars{"media_id": mediaID}
	if altText != "" {
		body["alt_text"] = core.Vars{"text": altText}
	}
	if sensitiveWarning != nil {
		body["sensitive_media_warning"] = sensitiveWarning
	}
	_, _, err := core.From(c).Post(ctx, api.V11CreateMediaMetadata, &core.Call{JSON: body})
	return err
}
