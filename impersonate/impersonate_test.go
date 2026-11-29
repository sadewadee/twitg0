package impersonate

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// helloServer is a local HTTPS server that records the ClientHello it sees.
func helloServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, func() *tls.ClientHelloInfo) {
	t.Helper()
	var mu sync.Mutex
	var last *tls.ClientHelloInfo
	if handler == nil {
		handler = func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			io.WriteString(w, r.Method+" "+string(body))
		}
	}
	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = true
	srv.TLS = &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		mu.Lock()
		last = h
		mu.Unlock()
		return nil, nil
	}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, func() *tls.ClientHelloInfo {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
}

func pool(cert *x509.Certificate) *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(cert)
	return p
}

// direct keeps tests off any proxy the environment configures.
var direct = WithProxy("")

func isGREASE(v uint16) bool { return v&0x0f0f == 0x0a0a && v>>8 == v&0xff }

func TestChromeTLSHello(t *testing.T) {
	srv, hello := helloServer(t, nil)
	c, err := Chrome(WithRootCAs(pool(srv.Certificate())), direct)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/x", strings.NewReader("ping"))
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.ProtoMajor != 2 || string(body) != "POST ping" || resp.Request != req {
		t.Fatalf("proto=%s body=%q", resp.Proto, body)
	}

	h := hello()
	// What a Chrome hello has and Go's own never does: GREASE values among
	// the cipher suites and versions, and h2 offered before http/1.1.
	if len(h.CipherSuites) == 0 || !isGREASE(h.CipherSuites[0]) {
		t.Errorf("first cipher suite is not GREASE: %#04x", h.CipherSuites)
	}
	grease := false
	for _, v := range h.SupportedVersions {
		grease = grease || isGREASE(v)
	}
	if !grease {
		t.Errorf("no GREASE in supported versions: %#04x", h.SupportedVersions)
	}
	if len(h.SupportedProtos) < 2 || h.SupportedProtos[0] != "h2" || h.SupportedProtos[1] != "http/1.1" {
		t.Errorf("ALPN = %v", h.SupportedProtos)
	}

	// Baseline: the standard library's hello must differ, or the
	// assertions above prove nothing.
	std := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool(srv.Certificate())}}}
	r2, err := std.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if g := hello(); isGREASE(g.CipherSuites[0]) {
		t.Error("stdlib hello unexpectedly has GREASE")
	}
}

// h2Fingerprint is what a client reveals in the first frames of an HTTP/2
// connection.
type h2Fingerprint struct {
	settings     map[http2.SettingID]uint32
	windowUpdate uint32
	pseudo       []string
}

// captureH2 runs a bare HTTP/2 server for one connection, records the
// client's SETTINGS, connection WINDOW_UPDATE and pseudo-header order, and
// answers the first request with 200.
func captureH2(t *testing.T) (addr string, cert *x509.Certificate, got <-chan h2Fingerprint) {
	t.Helper()
	ts := httptest.NewUnstartedServer(nil) // only used to mint a certificate
	ts.StartTLS()
	tlsCert := ts.TLS.Certificates[0]
	cert = ts.Certificate()
	ts.Close()

	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{tlsCert}, NextProtos: []string{"h2"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ch := make(chan h2Fingerprint, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		preface := make([]byte, len(http2.ClientPreface))
		if _, err := io.ReadFull(conn, preface); err != nil {
			return
		}
		fp := h2Fingerprint{settings: map[http2.SettingID]uint32{}}
		fr := http2.NewFramer(conn, conn)
		fr.WriteSettings()
		dec := hpack.NewDecoder(65536, func(f hpack.HeaderField) {
			if strings.HasPrefix(f.Name, ":") {
				fp.pseudo = append(fp.pseudo, f.Name)
			}
		})
		for {
			f, err := fr.ReadFrame()
			if err != nil {
				return
			}
			switch f := f.(type) {
			case *http2.SettingsFrame:
				if f.IsAck() {
					continue
				}
				f.ForeachSetting(func(s http2.Setting) error { fp.settings[s.ID] = s.Val; return nil })
				fr.WriteSettingsAck()
			case *http2.WindowUpdateFrame:
				if f.StreamID == 0 {
					fp.windowUpdate = f.Increment
				}
			case *http2.HeadersFrame:
				dec.Write(f.HeaderBlockFragment())
				var buf bytes.Buffer
				hpack.NewEncoder(&buf).WriteField(hpack.HeaderField{Name: ":status", Value: "200"})
				fr.WriteHeaders(http2.HeadersFrameParam{StreamID: f.StreamID, BlockFragment: buf.Bytes(), EndHeaders: true, EndStream: true})
				ch <- fp
				return
			}
		}
	}()
	return ln.Addr().String(), cert, ch
}

func TestChromeHTTP2Fingerprint(t *testing.T) {
	addr, cert, got := captureH2(t)
	c, err := New("chrome124", WithRootCAs(pool(cert)), direct)
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(addr)
	req, _ := http.NewRequest("GET", "https://127.0.0.1:"+port+"/", nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	fp := <-got
	// Chrome's well-known HTTP/2 fingerprint; Go's own client sends
	// different SETTINGS, a 1 GB window update and a different header order.
	want := map[http2.SettingID]uint32{
		http2.SettingHeaderTableSize:   65536,
		http2.SettingEnablePush:        0,
		http2.SettingInitialWindowSize: 6291456,
		http2.SettingMaxHeaderListSize: 262144,
	}
	for id, v := range want {
		if fp.settings[id] != v {
			t.Errorf("SETTINGS %v = %d, want %d", id, fp.settings[id], v)
		}
	}
	if fp.windowUpdate != 15663105 {
		t.Errorf("WINDOW_UPDATE = %d, want 15663105", fp.windowUpdate)
	}
	if strings.Join(fp.pseudo, " ") != ":method :authority :scheme :path" {
		t.Errorf("pseudo-header order = %v", fp.pseudo)
	}
}

func TestDoesNotFollowRedirects(t *testing.T) {
	srv, _ := helloServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "a", Value: "b"})
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	})
	c, _ := Chrome(WithRootCAs(pool(srv.Certificate())), direct)
	req, _ := http.NewRequest("GET", srv.URL, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || len(resp.Cookies()) != 1 {
		t.Fatalf("status = %d cookies = %v, want the 302 itself with its Set-Cookie", resp.StatusCode, resp.Cookies())
	}
}

func TestSendsNoCookiesOfItsOwn(t *testing.T) {
	var seen []string
	srv, _ := helloServer(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Cookie"))
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "1"})
	})
	c, _ := Chrome(WithRootCAs(pool(srv.Certificate())), direct)
	for i := 0; i < 2; i++ {
		req, _ := http.NewRequest("GET", srv.URL, nil)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if len(seen) != 2 || seen[1] != "" {
		t.Fatalf("the client replayed a cookie on its own: %q", seen)
	}
}

// connectProxy is a minimal HTTP CONNECT proxy that counts its tunnels.
func connectProxy(t *testing.T, wantAuth string) (addr string, tunnels func() int) {
	t.Helper()
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Header.Get("Proxy-Authorization") != wantAuth {
			http.Error(w, "no", http.StatusProxyAuthRequired)
			return
		}
		up, err := net.Dial("tcp", r.Host)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		mu.Lock()
		n++
		mu.Unlock()
		down, _, _ := w.(http.Hijacker).Hijack()
		down.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() { io.Copy(up, down); up.Close() }()
		go func() { io.Copy(down, up); down.Close() }()
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://"), func() int { mu.Lock(); defer mu.Unlock(); return n }
}

func TestThroughConnectProxy(t *testing.T) {
	srv, _ := helloServer(t, nil)
	addr, tunnels := connectProxy(t, "Basic dXNlcjpwYXNz") // user:pass
	c, err := Chrome(WithRootCAs(pool(srv.Certificate())), WithProxy("http://user:pass@"+addr))
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", srv.URL, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.ProtoMajor != 2 || tunnels() != 1 {
		t.Fatalf("proto=%s tunnels=%d", resp.Proto, tunnels())
	}

	bad, _ := Chrome(WithRootCAs(pool(srv.Certificate())), WithProxy("http://wrong:creds@"+addr))
	req, _ = http.NewRequest("GET", srv.URL, nil)
	if _, err := bad.Do(req); err == nil || !strings.Contains(err.Error(), "refused CONNECT") {
		t.Fatalf("want a CONNECT refusal, got %v", err)
	}
	if _, err := Chrome(WithProxy("ftp://example.com")); err == nil {
		t.Error("an unsupported proxy scheme must be refused")
	}
}

func TestProfiles(t *testing.T) {
	for _, name := range []string{"chrome124", "chrome_124", "Chrome131", "firefox_133", "safari_ios_18_0"} {
		if _, err := New(name, direct); err != nil {
			t.Errorf("New(%q): %v", name, err)
		}
	}
	if _, err := New("netscape4", direct); err == nil || !strings.Contains(err.Error(), "chrome_124") {
		t.Errorf("unknown profile: %v", err)
	}
	if _, err := Chrome(WithProxy("not a url")); err == nil {
		t.Error("an invalid proxy must be refused")
	}
}
