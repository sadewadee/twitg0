package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// stubDoer answers every request with a fixed response.
type stubDoer struct {
	body         []byte
	encoding     string
	uncompressed bool
}

func (d stubDoer) Do(req *http.Request) (*http.Response, error) {
	h := http.Header{}
	if d.encoding != "" {
		h.Set("Content-Encoding", d.encoding)
	}
	return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(bytes.NewReader(d.body)),
		Uncompressed: d.uncompressed, Request: req}, nil
}

func TestSendDecodesOnce(t *testing.T) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write([]byte(`{"ok":true}`))
	zw.Close()

	for _, tc := range []struct {
		name string
		doer stubDoer
	}{
		{"compressed", stubDoer{body: gz.Bytes(), encoding: "gzip"}},
		{"already decoded, header dropped", stubDoer{body: []byte(`{"ok":true}`)}},
		// A transport that decoded the body but kept the header must not
		// have it decoded a second time.
		{"already decoded, header kept", stubDoer{body: []byte(`{"ok":true}`), encoding: "gzip", uncompressed: true}},
	} {
		s, err := NewSession(false, []Option{WithHTTPClient(tc.doer)})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := s.Send(context.Background(), http.MethodGet, "https://example.com/", http.Header{}, nil, false)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if !strings.Contains(string(resp.Body), `"ok":true`) {
			t.Errorf("%s: body %q", tc.name, resp.Body)
		}
	}
}
