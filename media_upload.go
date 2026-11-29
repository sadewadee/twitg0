package twitg0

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
)

// Sensitive content warnings accepted by CreateMediaMetadata.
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

// UploadMediaOptions tunes UploadMedia. The zero value (or nil) uploads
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
	info := getMap(data, "processing_info")
	return &MediaStatus{
		Raw:             data,
		MediaID:         firstNonEmpty(getStr(data, "media_id_string"), getStr(data, "media_id")),
		State:           getStr(info, "state"),
		CheckAfterSecs:  int(getInt(info, "check_after_secs")),
		ProgressPercent: int(getInt(info, "progress_percent")),
		Failed:          has(info, "error") || getStr(info, "state") == "failed",
		ErrorName:       getStr(info, "error", "name"),
		ErrorMessage:    getStr(info, "error", "message"),
	}
}

func mediaUploadEndpoint(isLongVideo bool) string {
	if isLongVideo {
		return v11UploadMedia2
	}
	return v11UploadMedia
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

// UploadMedia uploads an image, GIF or video and returns its media id, to be
// passed to CreateTweet, CreateScheduledTweet or a direct message.
func (c *Client) UploadMedia(ctx context.Context, data []byte, opts *UploadMediaOptions) (string, error) {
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
	resp, _, err := c.post(ctx, endpoint, &call{Query: q})
	if err != nil {
		return "", err
	}
	mediaID := firstNonEmpty(getStr(resp, "media_id_string"), getStr(resp, "media_id"))
	if mediaID == "" {
		return "", newErr(ErrTwitter, "media upload INIT returned no media id")
	}

	// APPEND
	if err := c.mediaUploadAppendAll(ctx, endpoint, mediaID, data); err != nil {
		return "", err
	}

	// FINALIZE
	q = url.Values{}
	q.Set("command", "FINALIZE")
	q.Set("media_id", mediaID)
	if _, _, err := c.post(ctx, endpoint, &call{Query: q}); err != nil {
		return "", err
	}

	for wait {
		st, err := c.CheckMediaStatus(ctx, mediaID, o.IsLongVideo)
		if err != nil {
			return "", err
		}
		if st.Failed {
			return "", newErr(ErrInvalidMedia, "%s", firstNonEmpty(st.ErrorMessage, st.ErrorName, "media processing failed"))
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

// UploadMediaFile uploads the file at path; see UploadMedia.
func (c *Client) UploadMediaFile(ctx context.Context, path string, opts *UploadMediaOptions) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return c.UploadMedia(ctx, data, opts)
}

// mediaUploadAppendAll sends data in segments, a few at a time, and stops at
// the first failure.
func (c *Client) mediaUploadAppendAll(ctx context.Context, endpoint, mediaID string, data []byte) error {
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
			if err := c.mediaUploadAppend(ctx, endpoint, mediaID, index, segment); err != nil {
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

func (c *Client) mediaUploadAppend(ctx context.Context, endpoint, mediaID string, index int, segment []byte) error {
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
	h := c.headers()
	h.Del("Content-Type")
	_, _, err = c.post(ctx, endpoint, &call{Header: h, Query: q, Body: body.Bytes(), ContentType: w.FormDataContentType()})
	return err
}

// CheckMediaStatus reports the processing state of an uploaded media. Pass
// the same isLongVideo the upload used.
//
// The status only exists for chunk-processed media (videos, GIFs with a
// category): a still image finishes in one request, and asking about one
// fails with ErrNotFound. That is why UploadMedia does not wait for images.
func (c *Client) CheckMediaStatus(ctx context.Context, mediaID string, isLongVideo bool) (*MediaStatus, error) {
	q := url.Values{}
	q.Set("command", "STATUS")
	q.Set("media_id", mediaID)
	resp, _, err := c.get(ctx, mediaUploadEndpoint(isLongVideo), &call{Query: q})
	if err != nil {
		return nil, err
	}
	return newMediaStatus(getMap(resp)), nil
}

// CreateMediaMetadata attaches alt text and / or sensitive content warnings
// (the MediaWarning constants) to an uploaded media. Pass "" and nil for the
// parts to leave out; a non-nil empty slice is sent as an empty list.
func (c *Client) CreateMediaMetadata(ctx context.Context, mediaID, altText string, sensitiveWarning []string) error {
	body := vars{"media_id": mediaID}
	if altText != "" {
		body["alt_text"] = vars{"text": altText}
	}
	if sensitiveWarning != nil {
		body["sensitive_media_warning"] = sensitiveWarning
	}
	_, _, err := c.post(ctx, v11CreateMediaMetadata, &call{JSON: body})
	return err
}
