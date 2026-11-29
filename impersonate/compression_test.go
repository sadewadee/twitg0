package impersonate

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/core"
)

// gzipServer answers every request with a gzip-encoded JSON body, over
// HTTP/2 or HTTP/1.1.
func gzipServer(t *testing.T, h2 bool) *httptest.Server {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write([]byte(`{"ok":true}`))
	zw.Close()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(buf.Bytes())
	}))
	srv.EnableHTTP2 = h2
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

// A body the transport already decompressed must not be decoded again: the
// client asks for gzip itself and decodes whatever still says
// Content-Encoding. The HTTP/2 path of the underlying library decompresses
// but leaves that header in place, which broke every request over HTTP/2.
func TestCompressedResponses(t *testing.T) {
	for _, tc := range []struct {
		name string
		h2   bool
	}{{"http2", true}, {"http1", false}} {
		t.Run(tc.name, func(t *testing.T) {
			srv := gzipServer(t, tc.h2)
			chrome, err := Chrome(WithRootCAs(pool(srv.Certificate())), direct)
			if err != nil {
				t.Fatal(err)
			}

			req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
			req.Header.Set("Accept-Encoding", "gzip, deflate")
			resp, err := chrome.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if wantProto := map[bool]int{true: 2, false: 1}[tc.h2]; resp.ProtoMajor != wantProto {
				t.Fatalf("spoke HTTP/%d, want HTTP/%d", resp.ProtoMajor, wantProto)
			}
			if ce := resp.Header.Get("Content-Encoding"); ce != "" && resp.Uncompressed {
				t.Errorf("decompressed body still labelled Content-Encoding: %s", ce)
			}

			// End to end through the client's own request path.
			c, err := twitg0.New(twitg0.WithHTTPClient(chrome))
			if err != nil {
				t.Fatal(err)
			}
			got, err := core.From(c).Send(context.Background(), http.MethodGet, srv.URL, http.Header{}, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			if string(got.Body) != `{"ok":true}` {
				t.Errorf("body = %q", got.Body)
			}
		})
	}
}
