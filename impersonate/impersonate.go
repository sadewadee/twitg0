// Package impersonate provides an HTTP client that looks like a real
// browser on the wire, for use with twitg0.WithHTTPClient.
//
// Some X edges answer 403 with a Cloudflare page to clients that are not
// browsers at the TLS layer - Go's own client among them. This package
// reproduces a browser's TLS ClientHello and its HTTP/2 fingerprint
// (SETTINGS, window size, pseudo-header order).
//
//	chrome, err := impersonate.New("chrome124") // or impersonate.Chrome()
//	client, err := twitg0.New(twitg0.WithHTTPClient(chrome))
//
// No fingerprint helps when the block is on the IP address, as it often is
// for datacenter ranges.
package impersonate

import (
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tlsclient "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
	"golang.org/x/net/proxy"
)

// Client is an HTTP client with a browser fingerprint. It follows no
// redirects and keeps no cookies, which is the contract twitg0 expects of
// its transport. It is safe for concurrent use.
type Client struct {
	hc tlsclient.HttpClient
}

type config struct {
	proxy    string
	proxySet bool
	roots    *x509.CertPool
}

// Option configures a Client.
type Option func(*config) error

// WithProxy routes requests through a proxy: http://, https:// (CONNECT)
// or socks5://, with optional user:pass. Pass "" for a direct connection.
// Without this option the HTTPS_PROXY / NO_PROXY environment variables
// apply, as they do for net/http.
func WithProxy(proxyURL string) Option {
	return func(c *config) error {
		if proxyURL != "" {
			if u, err := url.Parse(proxyURL); err != nil || u.Host == "" {
				return fmt.Errorf("impersonate: invalid proxy url %q", proxyURL)
			}
		}
		c.proxy, c.proxySet = proxyURL, true
		return nil
	}
}

// WithRootCAs sets the certificate authorities used to verify servers, for
// networks that re-terminate TLS with their own CA. The default is the
// system pool.
func WithRootCAs(pool *x509.CertPool) Option {
	return func(c *config) error { c.roots = pool; return nil }
}

// Chrome returns a Client that impersonates a recent Chrome.
func Chrome(opts ...Option) (*Client, error) { return newClient(profiles.Chrome_146, opts) }

// Firefox returns a Client that impersonates a recent Firefox.
func Firefox(opts ...Option) (*Client, error) { return newClient(profiles.Firefox_147, opts) }

// Safari returns a Client that impersonates Safari on iOS.
func Safari(opts ...Option) (*Client, error) { return newClient(profiles.Safari_IOS_18_5, opts) }

// New returns a Client that impersonates the named browser build. Names
// are accepted both the curl_cffi way ("chrome124") and with an underscore ("chrome_124"); Profiles lists them.
func New(profile string, opts ...Option) (*Client, error) {
	p, ok := lookup(profile)
	if !ok {
		return nil, fmt.Errorf("impersonate: unknown profile %q (known: %s)", profile, strings.Join(Profiles(), ", "))
	}
	return newClient(p, opts)
}

// Profiles returns the names New accepts, sorted.
func Profiles() []string {
	names := make([]string, 0, len(profiles.MappedTLSClients))
	for name := range profiles.MappedTLSClients {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func lookup(name string) (profiles.ClientProfile, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	if p, ok := profiles.MappedTLSClients[name]; ok {
		return p, true
	}
	// "chrome124" -> "chrome_124": insert the underscore before the version.
	if i := strings.IndexAny(name, "0123456789"); i > 0 && name[i-1] != '_' {
		if p, ok := profiles.MappedTLSClients[name[:i]+"_"+name[i:]]; ok {
			return p, true
		}
	}
	return profiles.ClientProfile{}, false
}

func newClient(profile profiles.ClientProfile, opts []Option) (*Client, error) {
	var cfg config
	for _, o := range opts {
		if err := o(&cfg); err != nil {
			return nil, err
		}
	}
	if !cfg.proxySet {
		// The underlying client takes one proxy for everything, so the
		// environment is resolved once, for the host this is used with.
		if u, err := http.ProxyFromEnvironment(&http.Request{URL: &url.URL{Scheme: "https", Host: "x.com"}}); err == nil && u != nil {
			cfg.proxy = u.String()
		}
	}
	options := []tlsclient.HttpClientOption{
		tlsclient.WithClientProfile(profile),
		tlsclient.WithNotFollowRedirects(),
		// No overall timeout: it would cut long-lived streams. Callers
		// bound requests with their context.
		tlsclient.WithTimeoutSeconds(0),
		// HTTP/3 does not survive most proxies and X serves HTTP/2 fine.
		tlsclient.WithDisableHttp3(),
	}
	if cfg.proxy != "" {
		dialer, err := newProxyDialer(cfg.proxy)
		if err != nil {
			return nil, err
		}
		// A factory rather than the library's own proxy option: that one
		// ties the tunnel's dial timeout to the overall request timeout,
		// which is off here.
		options = append(options, tlsclient.WithProxyDialerFactory(
			func(string, time.Duration, *net.TCPAddr, fhttp.Header, tlsclient.Logger) (proxy.ContextDialer, error) {
				return dialer, nil
			}))
	}
	if cfg.roots != nil {
		options = append(options, tlsclient.WithTransportOptions(&tlsclient.TransportOptions{RootCAs: cfg.roots}))
	}
	hc, err := tlsclient.NewHttpClient(tlsclient.NewNoopLogger(), options...)
	if err != nil {
		return nil, fmt.Errorf("impersonate: %w", err)
	}
	return &Client{hc: hc}, nil
}

// Do sends the request. Redirects are returned to the caller, not followed.
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	freq, err := fhttp.NewRequestWithContext(req.Context(), req.Method, req.URL.String(), req.Body)
	if err != nil {
		return nil, err
	}
	freq.ContentLength = req.ContentLength
	freq.GetBody = req.GetBody
	if req.Host != "" {
		freq.Host = req.Host
	}
	for k, v := range req.Header {
		freq.Header[k] = append([]string(nil), v...)
	}
	fresp, err := c.hc.Do(freq)
	if err != nil {
		return nil, err
	}
	header := http.Header(fresp.Header)
	contentLength := fresp.ContentLength
	if fresp.Uncompressed {
		// The library decompressed the body. Its HTTP/1.1 path drops the
		// encoding headers when it does; its HTTP/2 path leaves them, and a
		// caller that trusts Content-Encoding would decode the body twice.
		header = header.Clone()
		header.Del("Content-Encoding")
		header.Del("Content-Length")
		contentLength = -1
	}
	return &http.Response{
		Status:           fresp.Status,
		StatusCode:       fresp.StatusCode,
		Proto:            fresp.Proto,
		ProtoMajor:       fresp.ProtoMajor,
		ProtoMinor:       fresp.ProtoMinor,
		Header:           header,
		Body:             fresp.Body,
		ContentLength:    contentLength,
		TransferEncoding: fresp.TransferEncoding,
		Uncompressed:     fresp.Uncompressed,
		Trailer:          http.Header(fresp.Trailer),
		Request:          req,
	}, nil
}

// CloseIdleConnections closes connections that are not in use.
func (c *Client) CloseIdleConnections() { c.hc.CloseIdleConnections() }
