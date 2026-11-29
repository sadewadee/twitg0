package impersonate

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// helloServer is a local TLS server that records the ClientHello it sees.
func helloServer(t *testing.T, http2Enabled bool) (*httptest.Server, func() *tls.ClientHelloInfo) {
	t.Helper()
	var mu sync.Mutex
	var last *tls.ClientHelloInfo
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Proto", r.Proto)
		io.WriteString(w, r.Method+" "+string(body))
	}))
	srv.EnableHTTP2 = http2Enabled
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

func pool(srv *httptest.Server) *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(srv.Certificate())
	return p
}

func isGREASE(v uint16) bool { return v&0x0f0f == 0x0a0a && v>>8 == v&0xff }

func TestChromeHelloOverHTTP2(t *testing.T) {
	srv, hello := helloServer(t, true)
	c, err := Chrome(WithRootCAs(pool(srv)), direct)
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
	if resp.ProtoMajor != 2 || string(body) != "POST ping" {
		t.Fatalf("proto=%s body=%q", resp.Proto, body)
	}

	h := hello()
	// What a Chrome hello has and Go's own never does: GREASE values in the
	// cipher suites and versions, and h2 offered before http/1.1.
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

	// Baseline: the standard library's hello must differ, or the test
	// proves nothing.
	std := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool(srv)}}}
	r2, err := std.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if g := hello(); isGREASE(g.CipherSuites[0]) {
		t.Error("stdlib hello unexpectedly has GREASE")
	}
}

func TestFallsBackToHTTP1(t *testing.T) {
	srv, _ := helloServer(t, false)
	c, _ := Chrome(WithRootCAs(pool(srv)), direct)
	for i := 0; i < 2; i++ { // second round uses the remembered h1 route
		req, _ := http.NewRequest("POST", srv.URL, strings.NewReader("ping"))
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.ProtoMajor != 1 || string(body) != "POST ping" {
			t.Fatalf("round %d: proto=%s body=%q", i, resp.Proto, body)
		}
	}
}

func TestDoesNotFollowRedirects(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	c, _ := Chrome(WithRootCAs(pool(srv)), direct)
	req, _ := http.NewRequest("GET", srv.URL, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want the 302 itself", resp.StatusCode)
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
	srv, _ := helloServer(t, true)
	// "user:pass" in basic auth
	addr, tunnels := connectProxy(t, "Basic dXNlcjpwYXNz")
	c, err := Chrome(WithRootCAs(pool(srv)), WithProxy("http://user:pass@"+addr))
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

	bad, _ := Chrome(WithRootCAs(pool(srv)), WithProxy("http://wrong:creds@"+addr))
	req, _ = http.NewRequest("GET", srv.URL, nil)
	if _, err := bad.Do(req); err == nil || !strings.Contains(err.Error(), "refused CONNECT") {
		t.Fatalf("want a CONNECT refusal, got %v", err)
	}
}

func TestInvalidProxy(t *testing.T) {
	if _, err := Chrome(WithProxy("not a url")); err == nil {
		t.Fatal("want an error")
	}
}

// direct ignores proxy environment variables, so tests reach the local
// server even on machines that set HTTPS_PROXY.
func direct(c *Client) error {
	c.proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	return nil
}
