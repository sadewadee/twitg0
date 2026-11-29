// Package captcha unlocks a locked account: it solves the Arkose
// FunCaptcha on x.com/account/access through a captcha-solving service
// (Capsolver is built in) and walks the unlock page to the end.
//
// Register a solver once and every call the client makes unlocks the
// account on its own when X answers "account locked" (code 326), then is
// made again:
//
//	captcha.Use(c, &captcha.Capsolver{APIKey: os.Getenv("CAPSOLVER_KEY")})
//
// Client.Unlock (or Unlock here) runs the unlock by hand.
package captcha

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/uimetrics"
	"golang.org/x/net/html"
)

const (
	// URL is the account unlock page.
	URL = "https://" + api.Domain + "/account/access"
	// SiteKey is the Arkose public key of the unlock page's captcha.
	SiteKey = "0152B4EB-D2DC-460A-89A1-629838B529C9"
)

// Result is a solving service's answer.
type Result struct {
	// ErrorID is 0 on success; 1 asks for another try.
	ErrorID int
	// Status is "ready" or "failed".
	Status string
	// Token is the solution, sent to X as the verification string.
	Token string
	// Raw is the service's whole answer.
	Raw map[string]any
}

// Solver solves the unlock page's FunCaptcha.
type Solver interface {
	// SolveFunCaptcha solves the captcha for the page's blob. proxy is the
	// client's proxy URL ("" when it goes direct) and userAgent its
	// User-Agent, for services that solve through the same identity.
	SolveFunCaptcha(ctx context.Context, blob, proxy, userAgent string) (Result, error)
	// MaxAttempts is how many captchas Unlock tries before giving up.
	MaxAttempts() int
}

// UnlockHTML is what the unlock page holds.
type UnlockHTML struct {
	AuthenticityToken string
	AssignmentToken   string
	// NeedsUnlock: the page has a verification_string field.
	NeedsUnlock bool
	// StartButton, FinishButton and DeleteButton: the page offers "Start",
	// "Continue to X" or "Delete".
	StartButton, FinishButton, DeleteButton bool
	// Blob is the captcha's data blob from the Arkose iframe, or "".
	Blob string
}

var blobPattern = regexp.MustCompile(`data=(.+)`)

// ParseUnlockHTML reads the unlock page.
func ParseUnlockHTML(page string) UnlockHTML {
	var h UnlockHTML
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		return h
	}
	seen := map[string]bool{}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			name, value, id, src := "", "", "", ""
			hasValue := false
			for _, a := range n.Attr {
				switch a.Key {
				case "name":
					name = a.Val
				case "value":
					value, hasValue = a.Val, true
				case "id":
					id = a.Val
				case "src":
					src = a.Val
				}
			}
			if n.Data == "input" {
				// The first matching field wins, as on a page read top down.
				if name == "authenticity_token" && !seen[name] {
					seen[name] = true
					h.AuthenticityToken = value
				}
				if name == "assignment_token" && !seen[name] {
					seen[name] = true
					h.AssignmentToken = value
				}
				if id == "verification_string" {
					h.NeedsUnlock = true
				}
				if hasValue {
					switch value {
					case "Start":
						h.StartButton = true
					case "Continue to X":
						h.FinishButton = true
					case "Delete":
						h.DeleteButton = true
					}
				}
			}
			if id == "arkose_iframe" && !seen["iframe"] {
				seen["iframe"] = true
				if m := blobPattern.FindStringSubmatch(src); m != nil {
					h.Blob = m[1]
				}
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	return h
}

// GetUnlockHTML loads the unlock page.
func GetUnlockHTML(ctx context.Context, c *twitg0.Client) (*core.Response, UnlockHTML, error) {
	s := core.From(c)
	h := http.Header{}
	h.Set("X-Twitter-Client-Language", "en-US")
	h.Set("User-Agent", s.UserAgent())
	h.Set("Upgrade-Insecure-Requests", "1")
	_, resp, err := s.Get(ctx, URL, &core.Call{Header: h, NoUnlock: true})
	if err != nil {
		return resp, UnlockHTML{}, err
	}
	return resp, ParseUnlockHTML(string(resp.Body)), nil
}

// ConfirmUnlock submits the unlock page: with a verificationString (the
// captcha's token) it answers the captcha, with uiMetrics it answers the
// page's instrumentation script.
func ConfirmUnlock(ctx context.Context, c *twitg0.Client, authenticityToken, assignmentToken, verificationString string, uiMetrics bool) (*core.Response, UnlockHTML, error) {
	s := core.From(c)
	form := url.Values{
		"authenticity_token": {authenticityToken},
		"assignment_token":   {assignmentToken},
		"lang":               {"en"},
		"flow":               {""},
	}
	var query url.Values
	if verificationString != "" {
		form.Set("verification_string", verificationString)
		form.Set("language_code", "en")
		query = url.Values{"lang": {"en"}}
	}
	if uiMetrics {
		m, err := uimetrics.FetchAndSolve(ctx, s)
		if err != nil {
			return nil, UnlockHTML{}, err
		}
		form.Set("ui_metrics", m)
	}
	h := http.Header{}
	h.Set("Content-Type", "application/x-www-form-urlencoded")
	h.Set("Upgrade-Insecure-Requests", "1")
	h.Set("Referer", URL)
	_, resp, err := s.Post(ctx, URL, &core.Call{Header: h, Query: query, Form: form, NoUnlock: true})
	if err != nil {
		return resp, UnlockHTML{}, err
	}
	return resp, ParseUnlockHTML(string(resp.Body)), nil
}

var uiMetrixPattern = regexp.MustCompile(`(?s)return ({.*?});`)

// UIMetrix returns the object literal the instrumentation script returns,
// unevaluated.
func UIMetrix(ctx context.Context, c *twitg0.Client) (string, error) {
	script, err := uimetrics.Fetch(ctx, core.From(c))
	if err != nil {
		return "", err
	}
	m := uiMetrixPattern.FindStringSubmatch(script)
	if m == nil {
		return "", &twitg0.APIError{Kind: twitg0.ErrTwitter, Message: "ui_metrics script returns no object"}
	}
	return m[1], nil
}
