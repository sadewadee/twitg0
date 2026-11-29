// Package impersonate provides an HTTP client whose TLS handshake looks like
// Chrome's, for use with twitg0.WithHTTPClient.
//
// Some X edges answer 403 with a Cloudflare page to clients whose TLS
// fingerprint is not a browser's - Go's among them. This client sends
// Chrome's ClientHello (via uTLS) and speaks HTTP/2 like Chrome does.
//
//	hc, err := impersonate.Chrome()
//	client, err := twitg0.New(twitg0.WithHTTPClient(hc))
//
// What it does not do: it does not reproduce Chrome's HTTP/2 SETTINGS and
// header order, only the TLS layer. And it cannot help when the block is on
// the IP address (datacenter ranges) rather than the fingerprint.
package impersonate

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	utls "github.com/refraction-networking/utls"
	"golang.org/x/net/http2"
	"golang.org/x/net/proxy"
)

// Client is an HTTP client with a browser TLS fingerprint. It follows no
// redirects and keeps no cookies, which is the contract twitg0 expects of
// its transport. It is safe for concurrent use.
type Client struct {
	hello   utls.ClientHelloID
	proxy   func(*http.Request) (*url.URL, error)
	roots   *x509.CertPool
	timeout time.Duration

	h2 *http2.Transport
	h1 *http.Transport
	// h1Hosts remembers the hosts that did not negotiate HTTP/2.
	h1Hosts sync.Map
}

// Option configures a Client.
type Option func(*Client) error

// WithProxy routes connections through a proxy: http://, https:// (CONNECT)
// or socks5:// / socks5h://, with optional user:pass. Without it the
// HTTPS_PROXY / NO_PROXY environment variables are honoured, as net/http
// does.
func WithProxy(proxyURL string) Option {
	return func(c *Client) error {
		u, err := url.Parse(proxyURL)
		if err != nil || u.Host == "" {
			return fmt.Errorf("impersonate: invalid proxy url %q", proxyURL)
		}
		c.proxy = http.ProxyURL(u)
		return nil
	}
}

// WithRootCAs sets the certificate authorities used to verify servers, for
// networks that re-terminate TLS with their own CA. The default is the
// system pool.
func WithRootCAs(pool *x509.CertPool) Option {
	return func(c *Client) error { c.roots = pool; return nil }
}

// WithDialTimeout bounds connecting and the TLS handshake (default 30s).
func WithDialTimeout(d time.Duration) Option {
	return func(c *Client) error { c.timeout = d; return nil }
}

// Chrome returns a Client that presents a recent Chrome's TLS fingerprint.
func Chrome(opts ...Option) (*Client, error) {
	return newClient(utls.HelloChrome_Auto, opts)
}

// Firefox returns a Client that presents a recent Firefox's TLS fingerprint.
func Firefox(opts ...Option) (*Client, error) {
	return newClient(utls.HelloFirefox_Auto, opts)
}

func newClient(hello utls.ClientHelloID, opts []Option) (*Client, error) {
	c := &Client{hello: hello, proxy: http.ProxyFromEnvironment, timeout: 30 * time.Second}
	for _, o := range opts {
		if err := o(c); err != nil {
			return nil, err
		}
	}
	c.h2 = &http2.Transport{
		DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
			conn, proto, err := c.dialTLS(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if proto != http2.NextProtoTLS {
				conn.Close()
				c.h1Hosts.Store(addr, true)
				return nil, errNotH2
			}
			return conn, nil
		},
		ReadIdleTimeout: 30 * time.Second, // notice dead connections
	}
	c.h1 = &http.Transport{
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, _, err := c.dialTLS(ctx, network, addr)
			return conn, err
		},
		Proxy:                 c.proxy, // plain http:// requests only
		ResponseHeaderTimeout: 60 * time.Second,
	}
	return c, nil
}

var errNotH2 = errors.New("impersonate: server did not negotiate HTTP/2")

// Do sends the request. Redirects are returned to the caller, not followed.
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		return c.h1.RoundTrip(req)
	}
	if _, ok := c.h1Hosts.Load(canonicalAddr(req.URL)); ok {
		return c.h1.RoundTrip(req)
	}
	resp, err := c.h2.RoundTrip(req)
	if err == nil || !errors.Is(err, errNotH2) {
		return resp, err
	}
	// The dial failed before anything was written, so the body is intact
	// unless it was a one-shot reader that the transport already wrapped.
	if req.Body != nil && req.Body != http.NoBody {
		if req.GetBody == nil {
			return nil, err
		}
		body, gerr := req.GetBody()
		if gerr != nil {
			return nil, gerr
		}
		req = req.Clone(req.Context())
		req.Body = body
	}
	return c.h1.RoundTrip(req)
}

// CloseIdleConnections closes connections that are not in use.
func (c *Client) CloseIdleConnections() {
	c.h2.CloseIdleConnections()
	c.h1.CloseIdleConnections()
}

func canonicalAddr(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// dialTLS connects to addr (through the proxy, if any), performs the
// browser-shaped handshake and reports the negotiated ALPN protocol.
func (c *Client) dialTLS(ctx context.Context, network, addr string) (net.Conn, string, error) {
	if c.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, "", err
	}
	raw, err := c.dialRaw(ctx, network, addr)
	if err != nil {
		return nil, "", err
	}
	uconn := utls.UClient(raw, &utls.Config{ServerName: host, RootCAs: c.roots}, c.hello)
	if err := uconn.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, "", fmt.Errorf("impersonate: tls handshake with %s: %w", addr, err)
	}
	return uconn, uconn.ConnectionState().NegotiatedProtocol, nil
}

func (c *Client) dialRaw(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	pu, err := c.proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: addr}})
	if err != nil {
		return nil, err
	}
	if pu == nil {
		return d.DialContext(ctx, network, addr)
	}
	switch pu.Scheme {
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if pu.User != nil {
			pass, _ := pu.User.Password()
			auth = &proxy.Auth{User: pu.User.Username(), Password: pass}
		}
		sd, err := proxy.SOCKS5("tcp", pu.Host, auth, &d)
		if err != nil {
			return nil, err
		}
		return sd.(proxy.ContextDialer).DialContext(ctx, network, addr)
	case "http", "https":
		return dialConnect(ctx, &d, pu, addr)
	}
	return nil, fmt.Errorf("impersonate: unsupported proxy scheme %q", pu.Scheme)
}

// dialConnect opens a tunnel to addr through an HTTP(S) proxy.
func dialConnect(ctx context.Context, d *net.Dialer, pu *url.URL, addr string) (net.Conn, error) {
	paddr := pu.Host
	if pu.Port() == "" {
		paddr = net.JoinHostPort(pu.Hostname(), map[string]string{"http": "80", "https": "443"}[pu.Scheme])
	}
	conn, err := d.DialContext(ctx, "tcp", paddr)
	if err != nil {
		return nil, err
	}
	if pu.Scheme == "https" {
		// The hop to the proxy is ordinary TLS; only the tunnelled
		// handshake needs the browser fingerprint.
		tc := tls.Client(conn, &tls.Config{ServerName: pu.Hostname()})
		if err := tc.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, err
		}
		conn = tc
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
		defer conn.SetDeadline(time.Time{})
	}
	req := "CONNECT " + addr + " HTTP/1.1\r\nHost: " + addr + "\r\n"
	if pu.User != nil {
		pass, _ := pu.User.Password()
		cred := base64.StdEncoding.EncodeToString([]byte(pu.User.Username() + ":" + pass))
		req += "Proxy-Authorization: Basic " + cred + "\r\n"
	}
	if _, err := conn.Write([]byte(req + "\r\n")); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("impersonate: proxy CONNECT: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("impersonate: proxy refused CONNECT to %s: %s", addr, resp.Status)
	}
	if br.Buffered() > 0 {
		// The proxy sent tunnel bytes along with its answer; keep them.
		return &bufferedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }
