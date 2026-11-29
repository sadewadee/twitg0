package captcha

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/sadewadee/twitg0/internal/jsonx"
)

// Capsolver solves captchas with https://capsolver.com.
//
//	captcha.Use(c, &captcha.Capsolver{APIKey: key, Attempts: 10})
type Capsolver struct {
	// APIKey is the Capsolver API key.
	APIKey string
	// Attempts is the number of captchas to try; 0 means 3.
	Attempts int
	// GetResultInterval is the wait between result polls; 0 means 1s.
	GetResultInterval time.Duration
	// UseBlobData sends the page's blob and the client's User-Agent along
	// with the task.
	UseBlobData bool
	// HTTPClient talks to Capsolver; nil means http.DefaultClient.
	HTTPClient *http.Client
	// BaseURL is Capsolver's API root; "" means https://api.capsolver.com.
	BaseURL string
}

// MaxAttempts implements Solver.
func (cs *Capsolver) MaxAttempts() int {
	if cs.Attempts <= 0 {
		return 3
	}
	return cs.Attempts
}

func (cs *Capsolver) call(ctx context.Context, path string, payload map[string]any) (map[string]any, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	base := cs.BaseURL
	if base == "" {
		base = "https://api.capsolver.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	hc := cs.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	data, err := jsonx.Decode(raw)
	if err != nil {
		return nil, fmt.Errorf("capsolver %s: HTTP %d: %w", path, resp.StatusCode, err)
	}
	m, ok := data.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("capsolver %s: HTTP %d: not an object", path, resp.StatusCode)
	}
	return m, nil
}

// CreateTask creates a task and returns Capsolver's answer.
func (cs *Capsolver) CreateTask(ctx context.Context, task map[string]any) (map[string]any, error) {
	return cs.call(ctx, "/createTask", map[string]any{"clientKey": cs.APIKey, "task": task})
}

// GetTaskResult returns Capsolver's answer for a task.
func (cs *Capsolver) GetTaskResult(ctx context.Context, taskID string) (map[string]any, error) {
	return cs.call(ctx, "/getTaskResult", map[string]any{"clientKey": cs.APIKey, "taskId": taskID})
}

// SolveFunCaptcha implements Solver: it creates a FunCaptcha task and
// polls until it is ready or failed.
func (cs *Capsolver) SolveFunCaptcha(ctx context.Context, blob, proxy, userAgent string) (Result, error) {
	kind := "FunCaptchaTaskProxyLess"
	if proxy != "" {
		kind = "FunCaptchaTask"
	}
	task := map[string]any{
		"type":                     kind,
		"websiteURL":               "https://iframe.arkoselabs.com",
		"websitePublicKey":         SiteKey,
		"funcaptchaApiJSSubdomain": "https://client-api.arkoselabs.com",
	}
	if proxy != "" {
		task["proxy"] = proxy
	}
	if cs.UseBlobData {
		task["data"] = fmt.Sprintf(`{"blob":"%s"}`, blob)
		task["userAgent"] = userAgent
	}
	created, err := cs.CreateTask(ctx, task)
	if err != nil {
		return Result{}, err
	}
	taskID := jsonx.Str(created, "taskId")
	if taskID == "" {
		// No task: the answer is the error (errorId, errorDescription).
		return toResult(created), nil
	}
	interval := cs.GetResultInterval
	if interval <= 0 {
		interval = time.Second
	}
	t := time.NewTimer(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-t.C:
		}
		res, err := cs.GetTaskResult(ctx, taskID)
		if err != nil {
			return Result{}, err
		}
		if st := jsonx.Str(res, "status"); st == "ready" || st == "failed" {
			return toResult(res), nil
		}
		t.Reset(interval)
	}
}

func toResult(m map[string]any) Result {
	return Result{
		ErrorID: int(jsonx.Int(m, "errorId")),
		Status:  jsonx.Str(m, "status"),
		Token:   jsonx.Str(m, "solution", "token"),
		Raw:     m,
	}
}
