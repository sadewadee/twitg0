package twitg0

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"sync"
	"weak"

	"golang.org/x/net/html"
)

const (
	unlockURL = "https://" + Domain + "/account/access"
	// unlockSiteKey is the Arkose public key of the unlock page.
	unlockSiteKey = "0152B4EB-D2DC-460A-89A1-629838B529C9"
	// The ui_metrics script deliberately stays on twitter.com.
	uiMetricsURL = "https://twitter.com/i/js_inst?c_name=ui_metrics"
)

// ErrCaptchaUnsolved is what a CaptchaSolver returns when one attempt at a
// challenge failed but another may succeed. Unlock moves on to its next
// attempt; any other solver error ends it.
var ErrCaptchaUnsolved = errors.New("captcha not solved")

// CaptchaChallenge is the Arkose (FunCaptcha) challenge X puts in front of
// a locked account.
type CaptchaChallenge struct {
	// SiteKey is the Arkose public key of the unlock page.
	SiteKey string
	// Blob is the data blob X attaches to this challenge, "" when the page
	// carried none.
	Blob string
	// UserAgent is the client's User-Agent.
	UserAgent string
	// Proxy is the proxy the client was configured with (WithProxy), ""
	// when there is none.
	Proxy string
}

// CaptchaSolver solves the challenge of a locked account. Capsolver is the
// implementation that ships with the package.
type CaptchaSolver interface {
	// MaxAttempts is how many times Unlock may ask for a solution before
	// it gives up.
	MaxAttempts() int
	// SolveFunCaptcha returns the token for the challenge. An error
	// matching ErrCaptchaUnsolved costs one attempt and lets Unlock try
	// again; any other error ends the unlock.
	SolveFunCaptcha(ctx context.Context, challenge CaptchaChallenge) (token string, err error)
}

// UIMetricsSolver evaluates the script X serves at /i/js_inst?c_name=ui_metrics
// and returns the value X expects back. uimetrics.Solve is the
// implementation; it lives in its own package because it links a
// JavaScript engine.
type UIMetricsSolver func(ctx context.Context, script string) (string, error)

// WithCaptchaSolver sets the solver Unlock uses.
//
// Unlock uses it. Without it a request answered with error code 326
// (account locked) fails with ErrAccountLocked and the caller decides.
func WithCaptchaSolver(solver CaptchaSolver) Option {
	return func(s *session) error { s.unlockConfig().captcha = solver; return nil }
}

// WithUIMetrics sets the function that runs X's ui_metrics script. Unlock
// needs it, and so does Login unless LoginOptions.DisableUIMetrics is set.
//
//	twitg0.New(twitg0.WithUIMetrics(uimetrics.Solve))
func WithUIMetrics(solve UIMetricsSolver) Option {
	return func(s *session) error { s.unlockConfig().uiMetrics = solve; return nil }
}

// unlockConfig is what a session was configured with for unlocking.
type unlockConfig struct {
	captcha   CaptchaSolver
	uiMetrics UIMetricsSolver
}

// unlockConfigs holds the unlockConfig of every session that has one. It
// stands in for two fields on session, which this file cannot add; the
// weak keys keep it from pinning sessions in memory.
var unlockConfigs sync.Map // weak.Pointer[session] -> *unlockConfig

// unlockConfig returns the session's configuration, never nil. It is only
// written by options, before the session is in use.
func (s *session) unlockConfig() *unlockConfig {
	key := weak.Make(s)
	if v, ok := unlockConfigs.Load(key); ok {
		return v.(*unlockConfig)
	}
	v, loaded := unlockConfigs.LoadOrStore(key, &unlockConfig{})
	if !loaded {
		runtime.AddCleanup(s, func(k weak.Pointer[session]) { unlockConfigs.Delete(k) }, key)
	}
	return v.(*unlockConfig)
}

// unlockingKey marks the context of requests made by an unlock in
// progress, so that one of them being answered with code 326 cannot start
// a second unlock inside the first.
type unlockingKey struct{}

// Unlock clears the lock X put on the account (error code 326,
// ErrAccountLocked) by walking the /account/access page with the solver
// set through WithCaptchaSolver. It also needs WithUIMetrics.
func (c *Client) Unlock(ctx context.Context) error { return c.session.unlock(ctx) }

func (s *session) unlock(ctx context.Context) error {
	solver := s.unlockConfig().captcha
	if solver == nil {
		return errors.New("twitg0: captcha solver is not provided (see WithCaptchaSolver)")
	}
	ctx = context.WithValue(ctx, unlockingKey{}, true)

	resp, page, err := s.unlockPage(ctx)
	if err != nil {
		return err
	}
	// X first makes the account delete what tripped the lock, then shows a
	// start (or straight away a finish) button; each is one form post.
	if page.deleteButton {
		if resp, page, err = s.confirmUnlock(ctx, page, "", true); err != nil {
			return err
		}
	}
	if page.startButton || page.finishButton {
		if resp, page, err = s.confirmUnlock(ctx, page, "", true); err != nil {
			return err
		}
	}

	backup := s.cookieSnapshot()
	for attempt, max := 0, solver.MaxAttempts(); attempt < max; attempt++ {
		if !page.hasAuthenticityToken {
			if resp, page, err = s.unlockPage(ctx); err != nil {
				return err
			}
		}
		token, err := solver.SolveFunCaptcha(ctx, CaptchaChallenge{
			SiteKey:   unlockSiteKey,
			Blob:      page.blob,
			UserAgent: s.userAgent,
			Proxy:     s.proxy,
		})
		if errors.Is(err, ErrCaptchaUnsolved) {
			continue
		}
		if err != nil {
			return err
		}
		s.restoreCookies(backup)
		if resp, page, err = s.confirmUnlock(ctx, page, token, false); err != nil {
			return err
		}
		if page.finishButton {
			if resp, page, err = s.confirmUnlock(ctx, page, "", true); err != nil {
				return err
			}
		}
		// X redirects home once the account is free again.
		if loc, err := url.Parse(resp.Header.Get("Location")); err == nil && (loc.Path == "/" || loc.Path == "/home") {
			return nil
		}
	}
	return newErr(ErrTwitter, "could not unlock the account")
}

// unlockPage fetches the unlock page.
func (s *session) unlockPage(ctx context.Context) (*Response, unlockHTML, error) {
	h := http.Header{}
	h.Set("X-Twitter-Client-Language", "en-US")
	h.Set("User-Agent", s.userAgent)
	h.Set("Upgrade-Insecure-Requests", "1")
	_, resp, err := s.get(ctx, unlockURL, &call{Header: h})
	if err != nil {
		return nil, unlockHTML{}, err
	}
	return resp, parseUnlockHTML(resp.Body), nil
}

// confirmUnlock posts the unlock form of page: with the captcha token as
// verification string, with the ui_metrics result, or with neither.
func (s *session) confirmUnlock(ctx context.Context, page unlockHTML, verification string, uiMetrics bool) (*Response, unlockHTML, error) {
	form := url.Values{
		"authenticity_token": {page.authenticityToken},
		"assignment_token":   {page.assignmentToken},
		"lang":               {"en"},
		"flow":               {""},
	}
	var query url.Values
	if verification != "" {
		form.Set("verification_string", verification)
		form.Set("language_code", "en")
		query = url.Values{"lang": {"en"}}
	}
	if uiMetrics {
		metrics, err := s.solveUIMetrics(ctx)
		if err != nil {
			return nil, unlockHTML{}, err
		}
		form.Set("ui_metrics", metrics)
	}
	// As in the original, this is the whole header set: no User-Agent.
	h := http.Header{}
	h.Set("Content-Type", "application/x-www-form-urlencoded")
	h.Set("Upgrade-Insecure-Requests", "1")
	h.Set("Referer", unlockURL)
	_, resp, err := s.post(ctx, unlockURL, &call{Header: h, Query: query, Form: form})
	if err != nil {
		return nil, unlockHTML{}, err
	}
	return resp, parseUnlockHTML(resp.Body), nil
}

// solveUIMetrics fetches X's ui_metrics script and runs it through the
// configured solver.
func (s *session) solveUIMetrics(ctx context.Context) (string, error) {
	solve := s.unlockConfig().uiMetrics
	if solve == nil {
		return "", errors.New("twitg0: no ui_metrics solver is configured; pass WithUIMetrics(uimetrics.Solve) to New")
	}
	// The request carries no headers of its own, only the transaction id.
	_, resp, err := s.get(ctx, uiMetricsURL, &call{Header: http.Header{}})
	if err != nil {
		return "", err
	}
	out, err := solve(ctx, string(resp.Body))
	if err != nil {
		return "", fmt.Errorf("twitg0: ui_metrics: %w", err)
	}
	return out, nil
}

// unlockHTML is what the unlock flow reads off the /account/access page.
type unlockHTML struct {
	authenticityToken string
	// hasAuthenticityToken is false when the page has no such field (or
	// one without a value): the page is not a form to post back.
	hasAuthenticityToken bool
	assignmentToken      string
	needsUnlock          bool // the captcha step is on the page
	startButton          bool
	finishButton         bool
	deleteButton         bool
	blob                 string // Arkose data blob, "" when absent
}

var unlockBlobRe = regexp.MustCompile(`data=(.+)`)

func parseUnlockHTML(page []byte) unlockHTML {
	var out unlockHTML
	doc, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return out
	}
	var seenAuth, seenAssign, seenFrame bool
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			id, _ := unlockAttr(n, "id")
			if n.Data == "input" {
				name, _ := unlockAttr(n, "name")
				value, hasValue := unlockAttr(n, "value")
				// Only the first field of each name counts, valued or not.
				if name == "authenticity_token" && !seenAuth {
					seenAuth = true
					out.authenticityToken, out.hasAuthenticityToken = value, hasValue
				}
				if name == "assignment_token" && !seenAssign {
					seenAssign = true
					out.assignmentToken = value
				}
				out.needsUnlock = out.needsUnlock || id == "verification_string"
				out.startButton = out.startButton || value == "Start"
				out.finishButton = out.finishButton || value == "Continue to X"
				out.deleteButton = out.deleteButton || value == "Delete"
			}
			if id == "arkose_iframe" && !seenFrame {
				seenFrame = true
				src, _ := unlockAttr(n, "src")
				if m := unlockBlobRe.FindStringSubmatch(src); m != nil {
					out.blob = m[1]
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out
}

func unlockAttr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}
