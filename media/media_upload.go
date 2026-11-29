package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"mime/multipart"
	"net/url"
	"os"
	"slices"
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
	// mediaUploadParallel caps the APPEND requests in flight. twifork starts
	// every segment at once and is only held back by its HTTP connection
	// pool, which allows 100 connections; the same ceiling applies here.
	mediaUploadParallel = 100
)

// UploadMediaOptions tunes Upload. The zero value (or nil) uploads
// without waiting and guesses the media type from the content.
type UploadMediaOptions struct {
	// WaitForCompletion blocks until X has finished processing the upload.
	// It is ignored for still images, which have no processing status. A
	// GIF needs MediaCategory ("tweet_gif" or "dm_gif") to be waited on.
	WaitForCompletion bool
	// StatusCheckInterval is the pause between status checks; zero follows
	// the delay X asks for.
	StatusCheckInterval time.Duration
	// MediaType is the MIME type; guessed from the content when empty.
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

// mediaUploadKind is one file signature: a MIME type and the test that
// recognises it.
type mediaUploadKind struct {
	mime  string
	match func(b []byte) bool
}

// mediaUploadSig reports whether b is at least minLen bytes long and holds
// sig at offset off.
func mediaUploadSig(minLen, off int, sig string) func([]byte) bool {
	return func(b []byte) bool {
		return len(b) >= minLen && len(b) >= off+len(sig) && string(b[off:off+len(sig)]) == sig
	}
}

// mediaUploadFtyp reads the ftyp box that opens an ISO base media file
// (MP4, MOV, HEIC, AVIF): its major brand and compatible brands. ok is false
// when b does not start with a complete one.
func mediaUploadFtyp(b []byte) (major string, compatible []string, ok bool) {
	if len(b) < 16 || string(b[4:8]) != "ftyp" {
		return "", nil, false
	}
	size := int(binary.BigEndian.Uint32(b))
	if len(b) < size {
		return "", nil, false
	}
	for i := 16; i < size; i += 4 {
		compatible = append(compatible, string(b[i:min(i+4, len(b))]))
	}
	return string(b[8:12]), compatible, true
}

// mediaUploadBrand recognises an ISO base media file by its major brand, or
// by one of the compatible brands when the major brand is a generic HEIF one.
func mediaUploadBrand(brand string) func([]byte) bool {
	return func(b []byte) bool {
		major, compatible, ok := mediaUploadFtyp(b)
		return ok && (major == brand ||
			((major == "mif1" || major == "msf1") && slices.Contains(compatible, brand)))
	}
}

func mediaUploadIsTIFF(b []byte) bool {
	return len(b) > 9 && (string(b[:4]) == "II*\x00" || string(b[:4]) == "MM\x00*")
}

func mediaUploadIsCR2(b []byte) bool { return mediaUploadIsTIFF(b) && string(b[8:10]) == "CR" }

// mediaUploadIsAPNG walks the PNG chunks looking for the animation control
// chunk, which has to come before the image data.
func mediaUploadIsAPNG(b []byte) bool {
	if len(b) <= 8 || string(b[:8]) != "\x89PNG\r\n\x1a\n" {
		return false
	}
	// Each chunk is a 4-byte length, a 4-byte type, the data and a CRC.
	for i := int64(8); i+8 <= int64(len(b)); {
		switch string(b[i+4 : i+8]) {
		case "IDAT", "IEND":
			return false
		case "acTL":
			return true
		}
		i += 8 + int64(binary.BigEndian.Uint32(b[i:])) + 4
	}
	return false
}

func mediaUploadIsMP4(b []byte) bool {
	major, compatible, ok := mediaUploadFtyp(b)
	if !ok {
		return false
	}
	for _, brand := range append(compatible, major) {
		if brand == "mp41" || brand == "mp42" || brand == "isom" {
			return true
		}
	}
	return false
}

// mediaUploadEBML recognises a Matroska container with the given doctype
// element.
func mediaUploadEBML(doctype string) func([]byte) bool {
	return func(b []byte) bool {
		return bytes.HasPrefix(b, []byte("\x1a\x45\xdf\xa3")) && bytes.Contains(b, []byte(doctype))
	}
}

func mediaUploadAny(tests ...func([]byte) bool) func([]byte) bool {
	return func(b []byte) bool {
		for _, t := range tests {
			if t(b) {
				return true
			}
		}
		return false
	}
}

// mediaUploadKinds are the image, audio and video signatures of the Python
// `filetype` package (1.2.0), in the order it tries them: twifork guesses
// the media type with it, and INIT has to carry the same type for the same
// bytes. The quirks are kept on purpose - an animated PNG reads as
// image/apng, an MP4 is only one with an mp41 / mp42 / isom brand, and the
// 3GP test looks at offset 0 and so never fires.
var mediaUploadKinds = []mediaUploadKind{
	{"image/vnd.dwg", mediaUploadSig(0, 0, "AC10")},
	{"image/x-xcf", mediaUploadSig(0, 0, "gimp xcf v")},
	{"image/jpeg", mediaUploadSig(0, 0, "\xff\xd8\xff")},
	{"image/jpx", func(b []byte) bool {
		return mediaUploadSig(51, 0, "\x00\x00\x00\x0c")(b) && string(b[16:24]) == "ftypjp2 "
	}},
	{"image/apng", mediaUploadIsAPNG},
	{"image/png", mediaUploadSig(0, 0, "\x89PNG")},
	{"image/gif", mediaUploadSig(0, 0, "GIF")},
	{"image/webp", func(b []byte) bool { return mediaUploadSig(0, 0, "RIFF")(b) && mediaUploadSig(0, 8, "WEBPVP")(b) }},
	{"image/tiff", func(b []byte) bool { return mediaUploadIsTIFF(b) && !mediaUploadIsCR2(b) }},
	{"image/x-canon-cr2", mediaUploadIsCR2},
	{"image/bmp", mediaUploadSig(0, 0, "BM")},
	{"image/vnd.ms-photo", mediaUploadSig(0, 0, "II\xbc")},
	{"image/vnd.adobe.photoshop", mediaUploadSig(0, 0, "8BPS")},
	{"image/x-icon", mediaUploadSig(0, 0, "\x00\x00\x01\x00")},
	{"image/heic", mediaUploadBrand("heic")},
	{"application/dicom", mediaUploadSig(133, 128, "DICM")},
	{"image/avif", mediaUploadBrand("avif")},

	{"audio/aac", mediaUploadAny(mediaUploadSig(0, 0, "\xff\xf1"), mediaUploadSig(0, 0, "\xff\xf9"))},
	{"audio/midi", mediaUploadSig(0, 0, "MThd")},
	{"audio/mpeg", mediaUploadAny(mediaUploadSig(3, 0, "ID3"), mediaUploadSig(3, 0, "\xff\xf2"),
		mediaUploadSig(3, 0, "\xff\xf3"), mediaUploadSig(3, 0, "\xff\xfb"))},
	{"audio/mp4", mediaUploadAny(mediaUploadSig(11, 4, "ftypM4A"), mediaUploadSig(11, 0, "M4A "))},
	{"audio/ogg", mediaUploadSig(0, 0, "OggS")},
	{"audio/x-flac", mediaUploadSig(0, 0, "fLaC")},
	{"audio/x-wav", func(b []byte) bool { return mediaUploadSig(0, 0, "RIFF")(b) && mediaUploadSig(0, 8, "WAVE")(b) }},
	{"audio/amr", mediaUploadSig(12, 0, "#!AMR\n")},
	{"audio/x-aiff", func(b []byte) bool { return mediaUploadSig(0, 0, "FORM")(b) && mediaUploadSig(0, 8, "AIFF")(b) }},

	{"video/3gpp", mediaUploadSig(0, 0, "ftyp3gp")},
	{"video/mp4", mediaUploadIsMP4},
	{"video/x-m4v", mediaUploadSig(0, 0, "\x00\x00\x00\x1cftypM4V")},
	{"video/x-matroska", mediaUploadEBML("\x42\x82\x88matroska")},
	{"video/quicktime", func(b []byte) bool { major, _, ok := mediaUploadFtyp(b); return ok && major == "qt  " }},
	{"video/x-msvideo", func(b []byte) bool { return mediaUploadSig(0, 0, "RIFF")(b) && mediaUploadSig(0, 8, "AVI ")(b) }},
	{"video/x-ms-wmv", mediaUploadSig(0, 0, "\x30\x26\xb2\x75\x8e\x66\xcf\x11\xa6\xd9")},
	{"video/mpeg", func(b []byte) bool {
		return mediaUploadSig(4, 0, "\x00\x00\x01")(b) && b[3] >= 0xb0 && b[3] <= 0xbf
	}},
	{"video/webm", mediaUploadEBML("\x42\x82\x84webm")},
	{"video/x-flv", mediaUploadSig(0, 0, "FLV\x01")},
}

// mediaUploadSniff guesses the MIME type of data from its first 8192 bytes,
// or "" when it is not an image, audio or video format the table knows.
func mediaUploadSniff(data []byte) string {
	head := data[:min(len(data), 8192)]
	for _, k := range mediaUploadKinds {
		if k.match(head) {
			return k.mime
		}
	}
	return ""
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
//
// Waiting for a GIF without a MediaCategory fails with ErrTwitter before
// anything is sent; a processing failure reported by X is ErrInvalidMedia.
func Upload(ctx context.Context, c *twitg0.Client, data []byte, opts *UploadMediaOptions) (string, error) {
	var o UploadMediaOptions
	if opts != nil {
		o = *opts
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
				return "", core.NewErr(twitg0.ErrTwitter, "MediaCategory (\"tweet_gif\" or \"dm_gif\") is required to wait for a GIF upload")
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
	if err := mediaUploadAppendAll(ctx, c, endpoint, mediaID, data, mediaUploadSegmentSize); err != nil {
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
		// No processing_info at all means there is nothing left to wait
		// for: the media is uploaded, and failing here would lose its id.
		// (twifork dies on a KeyError there; this is a kept deviation.)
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

// mediaUploadAppendAll sends data in segments of size bytes, all of them in
// parallel (up to mediaUploadParallel), and stops at the first failure.
func mediaUploadAppendAll(ctx context.Context, c *twitg0.Client, endpoint, mediaID string, data []byte, size int) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg       sync.WaitGroup
		once     sync.Once
		firstErr error
		slots    = make(chan struct{}, mediaUploadParallel)
	)
	for index, off := 0, 0; off < len(data); index, off = index+1, off+size {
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
		}(index, data[off:min(off+size, len(data))])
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

// Metadata is what CreateMetadata attaches to an uploaded media. A zero
// field is left out of the request.
type Metadata struct {
	// AltText is the alternative text describing the media.
	AltText string
	// SensitiveWarning lists the sensitive content warnings (the
	// MediaWarning constants). A non-nil empty slice is sent as an empty
	// list.
	SensitiveWarning []string
}

// CreateMetadata attaches alt text and / or sensitive content warnings to an
// uploaded media.
func CreateMetadata(ctx context.Context, c *twitg0.Client, mediaID string, m Metadata) error {
	body := core.Vars{"media_id": mediaID}
	if m.AltText != "" {
		body["alt_text"] = core.Vars{"text": m.AltText}
	}
	if m.SensitiveWarning != nil {
		body["sensitive_media_warning"] = m.SensitiveWarning
	}
	_, _, err := core.From(c).Post(ctx, api.V11CreateMediaMetadata, &core.Call{JSON: body})
	return err
}
