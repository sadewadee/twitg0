package media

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

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/fakex"
)

var pngHeader = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

// uploadPart decodes the single multipart part of an APPEND request.
func uploadPart(t *testing.T, call fakex.Call) (name, filename, ctype string, data []byte) {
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
	c, fx := fakex.NewClient(t)
	// The numeric id is beyond float64 precision on purpose.
	fx.On("command=INIT", `{"media_id":1234567890123456789}`)
	fx.On("command=APPEND", ``)
	fx.On("command=FINALIZE", `{"media_id_string":"1234567890123456789"}`)

	// Waiting is dropped for a still image: no STATUS route is registered,
	// so polling would fail the test.
	id, err := Upload(context.Background(), c, pngHeader, &UploadMediaOptions{WaitForCompletion: true})
	if err != nil {
		t.Fatal(err)
	}
	if id != "1234567890123456789" {
		t.Fatalf("media id = %q", id)
	}

	init := fx.Last("command=INIT")
	if init.Method != "POST" || !strings.HasPrefix(init.URL, api.V11UploadMedia+"?") {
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

	app := fx.Last("command=APPEND")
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

	if fin := fx.Last("command=FINALIZE"); fin.Method != "POST" || fin.Query["media_id"] != id {
		t.Errorf("FINALIZE = %s %v", fin.Method, fin.Query)
	}
	if n := fx.Count("upload"); n != 3 {
		t.Errorf("%d upload requests, want 3", n)
	}
}

func TestUploadMediaVideoSegmentsAndWait(t *testing.T) {
	c, fx := fakex.NewClient(t)
	video := bytes.Repeat([]byte("0123456789abcdef"), mediaUploadSegmentSize/16*2)
	video = append(video, "tail"...) // two full segments and a short third

	fx.On("command=INIT", `{"media_id_string":"77"}`)
	var mu sync.Mutex
	segments := map[string][]byte{}
	fx.OnFunc("command=APPEND", func(call fakex.Call) (int, string) {
		_, _, _, data := uploadPart(t, call)
		mu.Lock()
		segments[call.Query["segment_index"]] = data
		mu.Unlock()
		return 204, ``
	})
	fx.On("command=FINALIZE", `{"media_id_string":"77","processing_info":{"state":"pending","check_after_secs":1}}`)
	polls := 0
	fx.OnFunc("command=STATUS", func(fakex.Call) (int, string) {
		polls++
		if polls < 3 {
			return 200, `{"media_id_string":"77","processing_info":{"state":"in_progress","check_after_secs":30,"progress_percent":40}}`
		}
		return 200, `{"media_id_string":"77","processing_info":{"state":"succeeded","progress_percent":100}}`
	})

	id, err := Upload(context.Background(), c, video, &UploadMediaOptions{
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

	init := fx.Last("command=INIT")
	if init.Query["media_category"] != "tweet_video" || init.Query["media_type"] != "video/mp4" {
		t.Errorf("INIT query = %v", init.Query)
	}
	for _, cmd := range []string{"INIT", "APPEND", "FINALIZE", "STATUS"} {
		if call := fx.Last("command=" + cmd); !strings.HasPrefix(call.URL, api.V11UploadMedia2+"?") {
			t.Errorf("%s did not use the long video endpoint: %s", cmd, call.URL)
		}
	}
	if st := fx.Last("command=STATUS"); st.Method != "GET" || st.Query["media_id"] != "77" {
		t.Errorf("STATUS = %s %v", st.Method, st.Query)
	}
}

func TestUploadMediaProcessingFailed(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("command=INIT", `{"media_id_string":"5"}`)
	fx.On("command=APPEND", ``)
	fx.On("command=FINALIZE", `{}`)
	fx.On("command=STATUS", `{"processing_info":{"state":"failed","error":{"code":1,"name":"InvalidMedia","message":"Unsupported video format"}}}`)

	_, err := Upload(context.Background(), c, []byte("xx"), &UploadMediaOptions{WaitForCompletion: true, MediaType: "video/mp4"})
	if !errors.Is(err, twitg0.ErrInvalidMedia) || !strings.Contains(err.Error(), "Unsupported video format") {
		t.Fatalf("want ErrInvalidMedia with X's message, got %v", err)
	}

	// A status without processing_info has nothing left to wait for.
	fx.On("command=STATUS", `{"media_id_string":"5"}`)
	if _, err = Upload(context.Background(), c, []byte("xx"), &UploadMediaOptions{WaitForCompletion: true, MediaType: "video/mp4"}); err != nil {
		t.Fatal(err)
	}
}

func TestUploadMediaWaitHonoursContext(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("command=INIT", `{"media_id_string":"5"}`)
	fx.On("command=APPEND", ``)
	fx.On("command=FINALIZE", `{}`)
	ctx, cancel := context.WithCancel(context.Background())
	fx.OnFunc("command=STATUS", func(fakex.Call) (int, string) {
		cancel() // the next pause would be an hour
		return 200, `{"processing_info":{"state":"in_progress","check_after_secs":3600}}`
	})
	done := make(chan error, 1)
	go func() {
		_, err := Upload(ctx, c, []byte("xx"), &UploadMediaOptions{WaitForCompletion: true, MediaType: "video/mp4"})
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
	c, fx := fakex.NewClient(t)
	fx.On("command=INIT", `{"media_id_string":"5"}`)
	fx.OnStatus("command=APPEND", 400, `{"errors":[{"code":324,"message":"bad segment"}]}`)
	_, err := Upload(context.Background(), c, []byte("xx"), &UploadMediaOptions{MediaType: "video/mp4"})
	if !errors.Is(err, twitg0.ErrBadRequest) {
		t.Fatalf("want ErrBadRequest, got %v", err)
	}
	if n := fx.Count("command=FINALIZE"); n != 0 {
		t.Fatalf("FINALIZE sent after a failed APPEND")
	}
}

func TestUploadMediaArguments(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	for name, data := range map[string][]byte{"empty": nil, "undetectable": []byte("just some text")} {
		_, err := Upload(ctx, c, data, nil)
		var apiErr *twitg0.APIError
		if err == nil || errors.As(err, &apiErr) {
			t.Errorf("%s: want an argument error, got %v", name, err)
		}
	}
	// twifork raises TwitterException for this one.
	if _, err := Upload(ctx, c, []byte("GIF89a..."), &UploadMediaOptions{WaitForCompletion: true}); !errors.Is(err, twitg0.ErrTwitter) {
		t.Errorf("gif wait without a category: want ErrTwitter, got %v", err)
	}
	if n := fx.Count("upload"); n != 0 {
		t.Fatalf("%d requests sent for invalid arguments", n)
	}

	// Only guessing the type needs content: with an explicit type an empty
	// upload is X's to refuse.
	fx.On("command=INIT", `{"media_id_string":"5"}`)
	fx.On("command=FINALIZE", `{}`)
	if id, err := Upload(ctx, c, nil, &UploadMediaOptions{MediaType: "video/mp4"}); err != nil || id != "5" {
		t.Fatal(id, err)
	}
	if q := fx.Last("command=INIT").Query; q["total_bytes"] != "0" || fx.Count("command=APPEND") != 0 {
		t.Errorf("INIT query = %v, %d APPEND requests", q, fx.Count("command=APPEND"))
	}
}

// Every segment is in flight at once, as with twifork's asyncio.gather.
func TestUploadMediaAppendsInParallel(t *testing.T) {
	c, fx := fakex.NewClient(t)
	const segments = 12
	var arrived sync.WaitGroup
	arrived.Add(segments)
	all := make(chan struct{})
	go func() { arrived.Wait(); close(all) }()
	fx.OnFunc("command=APPEND", func(fakex.Call) (int, string) {
		arrived.Done()
		select {
		case <-all:
			return 204, ``
		case <-time.After(5 * time.Second):
			return 500, `segments were not sent in parallel`
		}
	})
	if err := mediaUploadAppendAll(context.Background(), c, api.V11UploadMedia, "5", make([]byte, segments), 1); err != nil {
		t.Fatal(err)
	}
	if n := fx.Count("command=APPEND"); n != segments {
		t.Fatalf("%d APPEND requests, want %d", n, segments)
	}
}

func TestUploadMediaFile(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("command=INIT", `{"media_id_string":"9"}`)
	fx.On("command=APPEND", ``)
	fx.On("command=FINALIZE", `{}`)
	path := filepath.Join(t.TempDir(), "a.gif")
	if err := os.WriteFile(path, []byte("GIF89a-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := UploadFile(context.Background(), c, path, &UploadMediaOptions{MediaCategory: "tweet_gif"})
	if err != nil || id != "9" {
		t.Fatal(id, err)
	}
	if q := fx.Last("command=INIT").Query; q["media_type"] != "image/gif" || q["media_category"] != "tweet_gif" {
		t.Errorf("INIT query = %v", q)
	}
	if _, err := UploadFile(context.Background(), c, filepath.Join(t.TempDir(), "missing"), nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("want os.ErrNotExist, got %v", err)
	}
}

// The expected types are what the Python `filetype` package answers for the
// same bytes, quirks included.
func TestMediaUploadSniff(t *testing.T) {
	ftyp := func(brands string) []byte {
		return append([]byte{0, 0, 0, byte(8 + len(brands))}, "ftyp"+brands...)
	}
	pngChunk := func(kind string, data string) string {
		return string([]byte{0, 0, 0, byte(len(data))}) + kind + data + "\x00\x00\x00\x00"
	}
	png := "\x89PNG\r\n\x1a\n" + pngChunk("IHDR", "0123456789abc")
	dicom := append(make([]byte, 128), "DICM\x02"...)
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"png", pngHeader, "image/png"},
		{"png with image data", []byte(png + pngChunk("IDAT", "xx") + pngChunk("acTL", "")), "image/png"},
		{"animated png", []byte(png + pngChunk("acTL", "12345678") + pngChunk("IDAT", "xx")), "image/apng"},
		{"jpeg", []byte("\xff\xd8\xff\xe0"), "image/jpeg"},
		{"gif", []byte("GIF89a"), "image/gif"},
		{"webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), "image/webp"},
		{"tiff", []byte("II*\x00\x08\x00\x00\x00\x00\x00"), "image/tiff"},
		{"tiff too short", []byte("II*\x00\x08\x00\x00\x00\x00"), ""},
		{"canon raw", []byte("MM\x00*\x00\x00\x00\x10CR\x02"), "image/x-canon-cr2"},
		{"bmp", []byte("BM...."), "image/bmp"},
		{"heic", ftyp("heic\x00\x00\x00\x00mif1heic"), "image/heic"},
		{"heic by compatible brand", ftyp("mif1\x00\x00\x00\x00mif1heic"), "image/heic"},
		{"avif", ftyp("avif\x00\x00\x00\x00avifmif1"), "image/avif"},
		{"dicom", dicom, "application/dicom"},
		{"mp3", []byte("ID3\x04"), "audio/mpeg"},
		{"m4a", ftyp("M4A \x00\x00\x00\x00M4A mp42isom"), "audio/mp4"},
		{"wav", []byte("RIFF\x00\x00\x00\x00WAVEfmt "), "audio/x-wav"},
		{"mp4", ftyp("mp42\x00\x00\x00\x00mp42isom"), "video/mp4"},
		{"mp4 generic brands", ftyp("isom\x00\x00\x02\x00isomiso2avc1"), "video/mp4"},
		{"mp4 by compatible brand", ftyp("iso5\x00\x00\x00\x00iso6mp41"), "video/mp4"},
		{"mp4 without a known brand", ftyp("iso5\x00\x00\x00\x00iso6dash"), ""},
		{"mp4 cut inside the ftyp box", ftyp("mp42\x00\x00\x00\x00mp42isom")[:20], ""},
		{"m4v", append([]byte{0, 0, 0, 0x1c}, "ftypM4V \x00\x00\x00\x00M4V M4A iso2"...), "video/x-m4v"},
		{"quicktime", ftyp("qt  \x00\x00\x00\x00qt  "), "video/quicktime"},
		{"3gp", ftyp("3gp4\x00\x00\x00\x003gp4"), ""},
		{"webm", []byte("\x1a\x45\xdf\xa3\x9f\x42\x82\x84webm"), "video/webm"},
		{"matroska", []byte("\x1a\x45\xdf\xa3\x9f\x42\x82\x88matroska"), "video/x-matroska"},
		{"avi", []byte("RIFF\x00\x00\x00\x00AVI LIST"), "video/x-msvideo"},
		{"mpeg", []byte("\x00\x00\x01\xba"), "video/mpeg"},
		{"text", []byte("hello"), ""},
		{"binary", []byte{1, 2, 3, 4}, ""},
		{"empty", nil, ""},
	}
	for _, tc := range cases {
		if got := mediaUploadSniff(tc.data); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCheckMediaStatus(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("command=STATUS", `{"media_id":12,"media_id_string":"12","processing_info":{"state":"in_progress","check_after_secs":3,"progress_percent":42}}`)
	st, err := CheckStatus(context.Background(), c, "12", false)
	if err != nil {
		t.Fatal(err)
	}
	if st.MediaID != "12" || st.State != "in_progress" || st.CheckAfterSecs != 3 || st.ProgressPercent != 42 || st.Failed || st.Raw == nil {
		t.Fatalf("bad status: %+v", st)
	}
	if call := fx.Last("command=STATUS"); !strings.HasPrefix(call.URL, api.V11UploadMedia+"?") {
		t.Errorf("STATUS url = %s", call.URL)
	}

	fx.OnStatus("command=STATUS", 404, ``)
	if _, err = CheckStatus(context.Background(), c, "12", false); !errors.Is(err, twitg0.ErrNotFound) {
		t.Fatalf("want ErrNotFound for media without a status, got %v", err)
	}
}

func TestCreateMediaMetadata(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("media/metadata/create.json", ``)
	ctx := context.Background()

	if err := CreateMetadata(ctx, c, "12", Metadata{AltText: "a gopher", SensitiveWarning: []string{MediaWarningOther}}); err != nil {
		t.Fatal(err)
	}
	call := fx.Last("media/metadata/create.json")
	if want := `{"alt_text":{"text":"a gopher"},"media_id":"12","sensitive_media_warning":["other"]}`; call.Body != want {
		t.Errorf("body = %s\nwant   %s", call.Body, want)
	}
	if call.Method != "POST" || call.Header.Get("Content-Type") != "application/json" {
		t.Errorf("%s with content type %q", call.Method, call.Header.Get("Content-Type"))
	}

	if err := CreateMetadata(ctx, c, "12", Metadata{}); err != nil {
		t.Fatal(err)
	}
	if body := fx.Last("media/metadata/create.json").Body; body != `{"media_id":"12"}` {
		t.Errorf("body = %s", body)
	}
}
