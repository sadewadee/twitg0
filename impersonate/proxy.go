package impersonate

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"golang.org/x/net/proxy"
)

// dialTimeout bounds reaching the proxy and opening the tunnel. The
// library's own proxy dialer ties this to the overall request timeout,
// which has to stay off for long-lived streams.
const dialTimeout = 30 * time.Second

// proxyDialer opens connections through an HTTP(S) CONNECT or SOCKS5 proxy.
type proxyDialer struct {
	proxy *url.URL
}

func newProxyDialer(proxyURL string) (*proxyDialer, error) {
	u, err := url.Parse(proxyURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("impersonate: invalid proxy url %q", proxyURL)
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
		return &proxyDialer{proxy: u}, nil
	}
	return nil, fmt.Errorf("impersonate: unsupported proxy scheme %q", u.Scheme)
}

func (p *proxyDialer) Dial(network, addr string) (net.Conn, error) {
	return p.DialContext(context.Background(), network, addr)
}

func (p *proxyDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var d net.Dialer
	if p.proxy.Scheme == "socks5" || p.proxy.Scheme == "socks5h" {
		var auth *proxy.Auth
		if p.proxy.User != nil {
			pass, _ := p.proxy.User.Password()
			auth = &proxy.Auth{User: p.proxy.User.Username(), Password: pass}
		}
		sd, err := proxy.SOCKS5("tcp", p.proxy.Host, auth, &d)
		if err != nil {
			return nil, err
		}
		return sd.(proxy.ContextDialer).DialContext(ctx, network, addr)
	}
	return p.connect(ctx, &d, addr)
}

// connect opens a tunnel to addr with an HTTP CONNECT request.
func (p *proxyDialer) connect(ctx context.Context, d *net.Dialer, addr string) (net.Conn, error) {
	paddr := p.proxy.Host
	if p.proxy.Port() == "" {
		paddr = net.JoinHostPort(p.proxy.Hostname(), map[string]string{"http": "80", "https": "443"}[p.proxy.Scheme])
	}
	conn, err := d.DialContext(ctx, "tcp", paddr)
	if err != nil {
		return nil, err
	}
	if p.proxy.Scheme == "https" {
		// The hop to the proxy is ordinary TLS; only the tunnelled
		// handshake carries the browser fingerprint.
		tc := tls.Client(conn, &tls.Config{ServerName: p.proxy.Hostname()})
		if err := tc.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, err
		}
		conn = tc
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	req := "CONNECT " + addr + " HTTP/1.1\r\nHost: " + addr + "\r\n"
	if p.proxy.User != nil {
		pass, _ := p.proxy.User.Password()
		cred := base64.StdEncoding.EncodeToString([]byte(p.proxy.User.Username() + ":" + pass))
		req += "Proxy-Authorization: Basic " + cred + "\r\n"
	}
	if _, err := conn.Write([]byte(req + "\r\n")); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := fhttp.ReadResponse(br, &fhttp.Request{Method: fhttp.MethodConnect})
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("impersonate: proxy CONNECT: %w", err)
	}
	if resp.StatusCode != fhttp.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("impersonate: proxy refused CONNECT to %s: %s", addr, resp.Status)
	}
	conn.SetDeadline(time.Time{})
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
