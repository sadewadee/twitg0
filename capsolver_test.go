package twitg0

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type capsolverServer struct {
	*httptest.Server
	mu    sync.Mutex
	paths []string
	reqs  []map[string]any
}

func newCapsolverServer(t *testing.T, create string, results ...string) *capsolverServer {
	s := &capsolverServer{}
	polls := 0
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		s.mu.Lock()
		s.paths = append(s.paths, r.Method+" "+r.URL.Path+" "+r.Header.Get("Content-Type"))
		s.reqs = append(s.reqs, m)
		s.mu.Unlock()
		switch r.URL.Path {
		case "/createTask":
			_, _ = io.WriteString(w, create)
		case "/getTaskResult":
			polls++
			_, _ = io.WriteString(w, results[min(polls, len(results))-1])
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func testCapsolver(url string) *Capsolver {
	c := NewCapsolver("KEY")
	c.BaseURL, c.PollInterval = url, time.Millisecond
	return c
}

func TestCapsolverProxyless(t *testing.T) {
	s := newCapsolverServer(t, `{"errorId":0,"taskId":"T1"}`,
		`{"errorId":0,"status":"processing"}`,
		`{"errorId":0,"status":"ready","solution":{"token":"SOL"}}`)
	got, err := testCapsolver(s.URL).SolveFunCaptcha(context.Background(),
		CaptchaChallenge{SiteKey: "SK", Blob: "BLOB", UserAgent: "UA"})
	if err != nil || got != "SOL" {
		t.Fatalf("got %q, %v", got, err)
	}
	if len(s.paths) != 3 || s.paths[0] != "POST /createTask application/json" || s.paths[1] != "POST /getTaskResult application/json" {
		t.Fatalf("requests: %v", s.paths)
	}
	create := s.reqs[0]
	task := create["task"].(map[string]any)
	if create["clientKey"] != "KEY" || len(task) != 5 || task["type"] != "FunCaptchaTaskProxyLess" ||
		task["websiteURL"] != "https://iframe.arkoselabs.com" || task["websitePublicKey"] != "SK" ||
		task["funcaptchaApiJSSubdomain"] != "https://client-api.arkoselabs.com" {
		t.Errorf("createTask: %v", create)
	}
	if v, present := task["proxy"]; !present || v != nil {
		t.Errorf("proxy should be an explicit null: %v", task)
	}
	if s.reqs[1]["clientKey"] != "KEY" || s.reqs[1]["taskId"] != "T1" || len(s.reqs[1]) != 2 {
		t.Errorf("getTaskResult: %v", s.reqs[1])
	}
}

func TestCapsolverProxyAndBlob(t *testing.T) {
	s := newCapsolverServer(t, `{"taskId":"T1"}`, `{"status":"ready","solution":{"token":"SOL"}}`)
	c := testCapsolver(s.URL)
	c.UseBlobData = true
	if _, err := c.SolveFunCaptcha(context.Background(),
		CaptchaChallenge{SiteKey: "SK", Blob: "BLOB", UserAgent: "UA", Proxy: "http://u:p@h:1"}); err != nil {
		t.Fatal(err)
	}
	task := s.reqs[0]["task"].(map[string]any)
	if task["type"] != "FunCaptchaTask" || task["proxy"] != "http://u:p@h:1" ||
		task["data"] != `{"blob":"BLOB"}` || task["userAgent"] != "UA" {
		t.Errorf("task: %v", task)
	}
}

func TestCapsolverFailures(t *testing.T) {
	s := newCapsolverServer(t, `{"taskId":"T1"}`, `{"errorId":1,"status":"failed","errorDescription":"bad"}`)
	_, err := testCapsolver(s.URL).SolveFunCaptcha(context.Background(), CaptchaChallenge{})
	if !errors.Is(err, ErrCaptchaUnsolved) {
		t.Errorf("failed task: want ErrCaptchaUnsolved, got %v", err)
	}

	s = newCapsolverServer(t, `{"errorId":1,"errorCode":"ERROR_KEY_DENIED","errorDescription":"key denied"}`)
	_, err = testCapsolver(s.URL).SolveFunCaptcha(context.Background(), CaptchaChallenge{})
	if err == nil || errors.Is(err, ErrCaptchaUnsolved) {
		t.Errorf("createTask error must end the unlock, got %v", err)
	}

	s = newCapsolverServer(t, `{"taskId":"T1"}`, `{"errorId":0,"status":"processing"}`)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err = testCapsolver(s.URL).SolveFunCaptcha(ctx, CaptchaChallenge{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("polling must stop with the context, got %v", err)
	}
}

func TestCapsolverDefaults(t *testing.T) {
	c := NewCapsolver("k")
	if c.MaxAttempts() != 3 || c.PollInterval != time.Second || c.UseBlobData {
		t.Errorf("%+v", c)
	}
	var _ CaptchaSolver = c
}
