package twitg0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const capsolverBase = "https://api.capsolver.com"

// Capsolver is a CaptchaSolver backed by https://capsolver.com. Get an API
// key there, then:
//
//	solver := twitg0.NewCapsolver("your_api_key")
//	client, _ := twitg0.New(twitg0.WithCaptchaSolver(solver), twitg0.WithUIMetrics(uimetrics.Solve))
type Capsolver struct {
	// APIKey is the Capsolver API key.
	APIKey string
	// Attempts is the number of tries to solve the captcha (default 3).
	Attempts int
	// PollInterval is the wait before each look at the task result
	// (default one second).
	PollInterval time.Duration
	// UseBlobData also sends X's data blob and the User-Agent with the
	// task. Off by default, as in the original.
	UseBlobData bool
	// HTTPClient sends the requests; nil means http.DefaultClient.
	HTTPClient interface {
		Do(*http.Request) (*http.Response, error)
	}
	// BaseURL replaces https://api.capsolver.com, for tests.
	BaseURL string
}

// NewCapsolver returns a Capsolver with the original's defaults: 3
// attempts, polling every second, no blob data.
func NewCapsolver(apiKey string) *Capsolver {
	return &Capsolver{APIKey: apiKey, Attempts: 3, PollInterval: time.Second}
}

// MaxAttempts implements CaptchaSolver. Unlike the original, a zero (or
// negative) Attempts means the default of 3 rather than "never try".
func (c *Capsolver) MaxAttempts() int {
	if c.Attempts <= 0 {
		return 3
	}
	return c.Attempts
}

// SolveFunCaptcha implements CaptchaSolver: it creates a FunCaptcha task,
// polls it until Capsolver reports "ready" or "failed", and returns the
// token. A failed task (errorId 1) is ErrCaptchaUnsolved.
func (c *Capsolver) SolveFunCaptcha(ctx context.Context, ch CaptchaChallenge) (string, error) {
	taskType := "FunCaptchaTaskProxyLess"
	var proxy any // JSON null for the proxyless task, as the original sends
	if ch.Proxy != "" {
		taskType = "FunCaptchaTask"
		proxy = ch.Proxy
	}
	task := map[string]any{
		"type":                     taskType,
		"websiteURL":               "https://iframe.arkoselabs.com",
		"websitePublicKey":         ch.SiteKey,
		"funcaptchaApiJSSubdomain": "https://client-api.arkoselabs.com",
		"proxy":                    proxy,
	}
	if c.UseBlobData {
		blob := ch.Blob
		if blob == "" {
			blob = "None" // what the original's %s of a missing blob prints
		}
		task["data"] = `{"blob":"` + blob + `"}`
		task["userAgent"] = ch.UserAgent
	}
	created, err := c.call(ctx, "createTask", map[string]any{"clientKey": c.APIKey, "task": task})
	if err != nil {
		return "", err
	}
	// The original indexes taskId without looking at errorId, so an
	// error here ends the unlock; so it does here.
	taskID, ok := created["taskId"].(string)
	if !ok {
		return "", fmt.Errorf("twitg0: capsolver createTask: %s", capsolverFailure(created))
	}
	interval := c.PollInterval
	if interval <= 0 {
		interval = time.Second
	}
	for {
		select {
		case <-time.After(interval):
		case <-ctx.Done():
			return "", ctx.Err()
		}
		res, err := c.call(ctx, "getTaskResult", map[string]any{"clientKey": c.APIKey, "taskId": taskID})
		if err != nil {
			return "", err
		}
		status, _ := res["status"].(string)
		if status != "ready" && status != "failed" {
			continue
		}
		if n, _ := res["errorId"].(json.Number); n.String() == "1" {
			return "", fmt.Errorf("%w: %s", ErrCaptchaUnsolved, capsolverFailure(res))
		}
		token, _ := dig(res, "solution", "token").(string)
		if token == "" {
			return "", fmt.Errorf("twitg0: capsolver returned no token: %s", capsolverFailure(res))
		}
		return token, nil
	}
}

func capsolverFailure(m map[string]any) string {
	return firstNonEmpty(getStr(m, "errorDescription"), getStr(m, "errorCode"), getStr(m, "status"), "no details")
}

func (c *Capsolver) call(ctx context.Context, method string, payload map[string]any) (map[string]any, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	base := c.BaseURL
	if base == "" {
		base = capsolverBase
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/"+method, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	doer := c.HTTPClient
	if doer == nil {
		doer = http.DefaultClient
	}
	resp, err := doer.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	v, err := decodeJSON(raw)
	m, ok := v.(map[string]any)
	if err != nil || !ok {
		return nil, errors.New("twitg0: capsolver " + method + ": answer is not a JSON object: " + truncate(string(raw), 200))
	}
	return m, nil
}
