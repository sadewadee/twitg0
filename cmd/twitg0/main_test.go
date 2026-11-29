package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
)

// cli runs the command against a fake x.com and returns stdout.
func cli(t *testing.T, fx *fakex.X, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := run(context.Background(), args, &out, &errOut, twitg0.WithHTTPClient(fx))
	return out.String(), err
}

func guestFake(t *testing.T) *fakex.X {
	fx := fakex.New(t)
	fx.On("guest/activate.json", `{"guest_token":"g1"}`)
	return fx
}

func TestUserCommand(t *testing.T) {
	fx := guestFake(t)
	fx.On("UserByScreenName", fakex.UserJSON)

	out, err := cli(t, fx, "user", "@gopher")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"@gopher (Gopher)  id 42", "joined 2010-02-11", "followers 7", "hi"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if v := fx.Last("UserByScreenName").Query["variables"]; !strings.Contains(v, `"screen_name":"gopher"`) {
		t.Errorf("the @ must be dropped: %s", v)
	}

	out, err = cli(t, fx, "--json", "user", "gopher")
	var raw map[string]any
	if err != nil || json.Unmarshal([]byte(out), &raw) != nil || raw["rest_id"] != "42" {
		t.Fatalf("json output %q, %v", out, err)
	}
}

func TestTweetCommand(t *testing.T) {
	fx := guestFake(t)
	fx.On("/TweetResultByRestId?", `{"data":{"tweetResult":{"result":`+fakex.TweetReadResultJSON("20", "12")+`}}}`)

	out, err := cli(t, fx, "tweet", "20")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "@user12") || !strings.Contains(out, "text 20") || !strings.Contains(out, "/status/20") {
		t.Errorf("output:\n%s", out)
	}
	if out, err = cli(t, fx, "tweet", "https://x.com/user12/status/20"); err != nil || !strings.Contains(out, "text 20") {
		t.Errorf("by url: %q, %v", out, err)
	}
}

func TestSearchCommand(t *testing.T) {
	fx := guestFake(t)
	if _, err := cli(t, fx, "search", "golang"); err == nil || !strings.Contains(err.Error(), "--cookies") {
		t.Fatalf("a guest search must ask for cookies, got %v", err)
	}

	cookies := filepath.Join(t.TempDir(), "cookies.json")
	if err := os.WriteFile(cookies, []byte(`{"auth_token":"tok","ct0":"csrf"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fx.On("SearchTimeline", `{"data":{"search_by_raw_query":{"search_timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[`+
		fakex.TweetReadEntryJSON("tweet-1", fakex.TweetReadItemContentJSON("1", "A", "Tweet"))+`,`+
		fakex.TweetReadEntryJSON("tweet-2", fakex.TweetReadItemContentJSON("2", "B", "Tweet"))+`,`+
		fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM")+`]}]}}}}}`)

	out, err := cli(t, fx, "--cookies", cookies, "search", "-n", "1", "-top", "go", "lang")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "text 1") || strings.Contains(out, "text 2") {
		t.Errorf("want exactly the first tweet:\n%s", out)
	}
	v := fakex.TweetReadVars(t, fx.Last("SearchTimeline"))
	if v["rawQuery"] != "go lang" || v["product"] != "Top" {
		t.Errorf("variables = %v", v)
	}
	if h := fx.Last("SearchTimeline").Header; h.Get("X-Csrf-Token") != "csrf" || h.Get("X-Guest-Token") != "" {
		t.Errorf("search must run logged in: %v", h)
	}
}

func TestUsageErrors(t *testing.T) {
	fx := fakex.New(t)
	for _, args := range [][]string{{}, {"nope"}, {"user"}, {"--no-such-flag", "user", "x"}} {
		if _, err := cli(t, fx, args...); !errors.Is(err, errUsage) {
			t.Errorf("%q: want errUsage, got %v", args, err)
		}
	}
	if out, err := cli(t, fx, "version"); err != nil || !strings.HasPrefix(out, "twitg0 ") {
		t.Errorf("version: %q, %v", out, err)
	}
	if len(fx.Calls()) != 0 {
		t.Error("usage errors must not reach x.com")
	}
}

func TestParseDelay(t *testing.T) {
	for in, want := range map[string][2]time.Duration{
		"2s":         {2 * time.Second, 2 * time.Second},
		"1s-3s":      {time.Second, 3 * time.Second},
		"500ms - 1s": {500 * time.Millisecond, time.Second},
	} {
		lo, hi, err := parseDelay(in)
		if err != nil || lo != want[0] || hi != want[1] {
			t.Errorf("%q: %v %v %v", in, lo, hi, err)
		}
	}
	for _, bad := range []string{"x", "3s-1s", "1s-y"} {
		if _, _, err := parseDelay(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}
