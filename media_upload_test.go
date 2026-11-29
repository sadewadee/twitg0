package twitg0

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var pngHeader = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

// uploadPart decodes the single multipart part of an APPEND request.
func uploadPart(t *testing.T, call fakeCall) (name, filename, ctype string, data []byte) {
	t.Helper()
	mt, params, err := mime.ParseMediaType(call.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" {
		t.Fatalf("APPEND content type = %q (%v)", call.Header.Get("Content-Type"), err)
	}
	r := multipart.NewReader(strings.NewReader(call.Body), params["boundary"])
	part, err := r.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	data, err = io.ReadAll(part)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.NextPart(); err != io.EOF {
		t.Fatalf("want a single part, got err=%v", err)
	}
	return part.FormName(), part.FileName(), part.Header.Get("Content-Type"), data
}

func TestUploadMediaImage(t *testing.T) {
	c, fx := newTestClient(t)
	// The numeric id is beyond float64 precision on purpose.
	fx.on("command=INIT", `{"media_id":1234567890123456789}`)
	fx.on("command=APPEND", ``)
	fx.on("command=FINALIZE", `{"media_id_string":"1234567890123456789"}`)

	// Waiting is dropped for a still image: no STATUS route is registered,
	// so polling would fail the test.
	id, err := c.UploadMedia(context.Background(), pngHeader, &UploadMediaOptions{WaitForCompletion: true})
	if err != nil {
		t.Fatal(err)
	}
	if id != "1234567890123456789" {
		t.Fatalf("media id = %q", id)
	}

	init := fx.last("command=INIT")
	if init.Method != "POST" || !strings.HasPrefix(init.URL, v11UploadMedia+"?") {
		t.Errorf("INIT went to %s %s", init.Method, init.URL)
	}
	if init.Query["total_bytes"] != strconv.Itoa(len(pngHeader)) || init.Query["media_type"] != "image/png" {
		t.Errorf("INIT query = %v", init.Query)
	}
	if _, ok := init.Query["media_category"]; ok {
		t.Errorf("media_category sent without being set: %v", init.Query)
	}
	if init.Body != "" {
		t.Errorf("INIT carried a body: %q", init.Body)
	}

	app := fx.last("command=APPEND")
	if app.Query["media_id"] != id || app.Query["segment_index"] != "0" {
		t.Errorf("APPEND query = %v", app.Query)
	}
	if app.Header.Get("X-Csrf-Token") != "csrf" || app.Header.Get("Authorization") == "" {
		t.Errorf("APPEND lost the base headers: %v", app.Header)
	}
	name, filename, ctype, data := uploadPart(t, app)
	if name != "media" || filename != "blob" || ctype != "application/octet-stream" || !bytes.Equal(data, pngHeader) {
		t.Errorf("part = %q %q %q, %d bytes", name, filename, ctype, len(data))
	}

	if fin := fx.last("command=FINALIZE"); fin.Method != "POST" || fin.Query["media_id"] != id {
		t.Errorf("FINALIZE = %s %v", fin.Method, fin.Query)
	}
	if n := fx.count("upload"); n != 3 {
		t.Errorf("%d upload requests, want 3", n)
	}
}

func TestUploadMediaVideoSegmentsAndWait(t *testing.T) {
	c, fx := newTestClient(t)
	video := bytes.Repeat([]byte("0123456789abcdef"), mediaUploadSegmentSize/16*2)
	video = append(video, "tail"...) // two full segments and a short third

	fx.on("command=INIT", `{"media_id_string":"77"}`)
	var mu sync.Mutex
	segments := map[string][]byte{}
	fx.onFunc("command=APPEND", func(call fakeCall) (int, string) {
		_, _, _, data := uploadPart(t, call)
		mu.Lock()
		segments[call.Query["segment_index"]] = data
		mu.Unlock()
		return 204, ``
	})
	fx.on("command=FINALIZE", `{"media_id_string":"77","processing_info":{"state":"pending","check_after_secs":1}}`)
	polls := 0
	fx.onFunc("command=STATUS", func(fakeCall) (int, string) {
		polls++
		if polls < 3 {
			return 200, `{"media_id_string":"77","processing_info":{"state":"in_progress","check_after_secs":30,"progress_percent":40}}`
		}
		return 200, `{"media_id_string":"77","processing_info":{"state":"succeeded","progress_percent":100}}`
	})

	id, err := c.UploadMedia(context.Background(), video, &UploadMediaOptions{
		WaitForCompletion:   true,
		StatusCheckInterval: time.Millisecond, // overrides check_after_secs
		MediaType:           "video/mp4",
		MediaCategory:       "tweet_video",
		IsLongVideo:         true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if id != "77" || polls != 3 {
		t.Fatalf("id = %q after %d polls", id, polls)
	}
	if len(segments) != 3 {
		t.Fatalf("%d segments, want 3", len(segments))
	}
	joined := append(append(append([]byte(nil), segments["0"]...), segments["1"]...), segments["2"]...)
	if !bytes.Equal(joined, video) || len(segments["0"]) != mediaUploadSegmentSize || string(segments["2"]) != "tail" {
		t.Fatalf("segments do not rebuild the upload: %d + %d + %d bytes", len(segments["0"]), len(segments["1"]), len(segments["2"]))
	}

	init := fx.last("command=INIT")
	if init.Query["media_category"] != "tweet_video" || init.Query["media_type"] != "video/mp4" {
		t.Errorf("INIT query = %v", init.Query)
	}
	for _, cmd := range []string{"INIT", "APPEND", "FINALIZE", "STATUS"} {
		if call := fx.last("command=" + cmd); !strings.HasPrefix(call.URL, v11UploadMedia2+"?") {
			t.Errorf("%s did not use the long video endpoint: %s", cmd, call.URL)
		}
	}
	if st := fx.last("command=STATUS"); st.Method != "GET" || st.Query["media_id"] != "77" {
		t.Errorf("STATUS = %s %v", st.Method, st.Query)
	}
}

func TestUploadMediaProcessingFailed(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("command=INIT", `{"media_id_string":"5"}`)
	fx.on("command=APPEND", ``)
	fx.on("command=FINALIZE", `{}`)
	fx.on("command=STATUS", `{"processing_info":{"state":"failed","error":{"code":1,"name":"InvalidMedia","message":"Unsupported video format"}}}`)

	_, err := c.UploadMedia(context.Background(), []byte("xx"), &UploadMediaOptions{WaitForCompletion: true, MediaType: "video/mp4"})
	if !errors.Is(err, ErrInvalidMedia) || !strings.Contains(err.Error(), "Unsupported video format") {
		t.Fatalf("want ErrInvalidMedia with X's message, got %v", err)
	}

	// A status without processing_info has nothing left to wait for.
	fx.on("command=STATUS", `{"media_id_string":"5"}`)
	if _, err = c.UploadMedia(context.Background(), []byte("xx"), &UploadMediaOptions{WaitForCompletion: true, MediaType: "video/mp4"}); err != nil {
		t.Fatal(err)
	}
}

func TestUploadMediaWaitHonoursContext(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("command=INIT", `{"media_id_string":"5"}`)
	fx.on("command=APPEND", ``)
	fx.on("command=FINALIZE", `{}`)
	ctx, cancel := context.WithCancel(context.Background())
	fx.onFunc("command=STATUS", func(fakeCall) (int, string) {
		cancel() // the next pause would be an hour
		return 200, `{"processing_info":{"state":"in_progress","check_after_secs":3600}}`
	})
	done := make(chan error, 1)
	go func() {
		_, err := c.UploadMedia(ctx, []byte("xx"), &UploadMediaOptions{WaitForCompletion: true, MediaType: "video/mp4"})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("UploadMedia kept waiting after the context was cancelled")
	}
}

func TestUploadMediaStopsOnAppendError(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("command=INIT", `{"media_id_string":"5"}`)
	fx.onStatus("command=APPEND", 400, `{"errors":[{"code":324,"message":"bad segment"}]}`)
	_, err := c.UploadMedia(context.Background(), []byte("xx"), &UploadMediaOptions{MediaType: "video/mp4"})
	if !errors.Is(err, ErrBadRequest) {
		t.Fatalf("want ErrBadRequest, got %v", err)
	}
	if n := fx.count("command=FINALIZE"); n != 0 {
		t.Fatalf("FINALIZE sent after a failed APPEND")
	}
}

func TestUploadMediaArguments(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	cases := map[string]struct {
		data []byte
		opts *UploadMediaOptions
	}{
		"empty":                {nil, nil},
		"undetectable":         {[]byte("just some text"), nil},
		"gif wait no category": {[]byte("GIF89a..."), &UploadMediaOptions{WaitForCompletion: true}},
	}
	for name, tc := range cases {
		_, err := c.UploadMedia(ctx, tc.data, tc.opts)
		var apiErr *APIError
		if err == nil || errors.As(err, &apiErr) {
			t.Errorf("%s: want an argument error, got %v", name, err)
		}
	}
	if n := fx.count("upload"); n != 0 {
		t.Fatalf("%d requests sent for invalid arguments", n)
	}
}

func TestUploadMediaFile(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("command=INIT", `{"media_id_string":"9"}`)
	fx.on("command=APPEND", ``)
	fx.on("command=FINALIZE", `{}`)
	path := filepath.Join(t.TempDir(), "a.gif")
	if err := os.WriteFile(path, []byte("GIF89a-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := c.UploadMediaFile(context.Background(), path, &UploadMediaOptions{MediaCategory: "tweet_gif"})
	if err != nil || id != "9" {
		t.Fatal(id, err)
	}
	if q := fx.last("command=INIT").Query; q["media_type"] != "image/gif" || q["media_category"] != "tweet_gif" {
		t.Errorf("INIT query = %v", q)
	}
	if _, err := c.UploadMediaFile(context.Background(), filepath.Join(t.TempDir(), "missing"), nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("want os.ErrNotExist, got %v", err)
	}
}

func TestMediaUploadSniff(t *testing.T) {
	ftyp := func(brands string) []byte {
		return append([]byte{0, 0, 0, byte(8 + len(brands))}, "ftyp"+brands...)
	}
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"png", pngHeader, "image/png"},
		{"jpeg", []byte("\xff\xd8\xff\xe0"), "image/jpeg"},
		{"gif", []byte("GIF89a"), "image/gif"},
		{"webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), "image/webp"},
		{"mp4", ftyp("mp42\x00\x00\x00\x00mp42isom"), "video/mp4"},
		{"mp4 generic brands", ftyp("isom\x00\x00\x02\x00isomiso2avc1"), "video/mp4"},
		{"quicktime", ftyp("qt  \x00\x00\x00\x00qt  "), "video/quicktime"},
		{"heic is not a video", ftyp("heic\x00\x00\x00\x00mif1heic"), ""},
		{"text", []byte("hello"), ""},
		{"binary", []byte{1, 2, 3, 4}, ""},
	}
	for _, tc := range cases {
		if got := mediaUploadSniff(tc.data); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCheckMediaStatus(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("command=STATUS", `{"media_id":12,"media_id_string":"12","processing_info":{"state":"in_progress","check_after_secs":3,"progress_percent":42}}`)
	st, err := c.CheckMediaStatus(context.Background(), "12", false)
	if err != nil {
		t.Fatal(err)
	}
	if st.MediaID != "12" || st.State != "in_progress" || st.CheckAfterSecs != 3 || st.ProgressPercent != 42 || st.Failed || st.Raw == nil {
		t.Fatalf("bad status: %+v", st)
	}
	if call := fx.last("command=STATUS"); !strings.HasPrefix(call.URL, v11UploadMedia+"?") {
		t.Errorf("STATUS url = %s", call.URL)
	}

	fx.onStatus("command=STATUS", 404, ``)
	if _, err = c.CheckMediaStatus(context.Background(), "12", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound for media without a status, got %v", err)
	}
}

func TestCreateMediaMetadata(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("media/metadata/create.json", ``)
	ctx := context.Background()

	if err := c.CreateMediaMetadata(ctx, "12", "a gopher", []string{MediaWarningOther}); err != nil {
		t.Fatal(err)
	}
	call := fx.last("media/metadata/create.json")
	if want := `{"alt_text":{"text":"a gopher"},"media_id":"12","sensitive_media_warning":["other"]}`; call.Body != want {
		t.Errorf("body = %s\nwant   %s", call.Body, want)
	}
	if call.Method != "POST" || call.Header.Get("Content-Type") != "application/json" {
		t.Errorf("%s with content type %q", call.Method, call.Header.Get("Content-Type"))
	}

	if err := c.CreateMediaMetadata(ctx, "12", "", nil); err != nil {
		t.Fatal(err)
	}
	if body := fx.last("media/metadata/create.json").Body; body != `{"media_id":"12"}` {
		t.Errorf("body = %s", body)
	}
}
