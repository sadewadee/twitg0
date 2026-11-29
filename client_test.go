package twitg0

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"strings"
	"testing"
)

const userJSON = `{"data":{"user":{"result":{"__typename":"User","rest_id":"42",
 "core":{"name":"Gopher","screen_name":"gopher","created_at":"Thu Feb 11 18:04:38 +0000 2010"},
 "relationship_counts":{"followers":7,"following":0},
 "legacy":{"followers_count":1,"friends_count":3,"listed_count":9,"description":"hi"}}}}}`

func TestRequestPipeline(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("UserByScreenName", userJSON)
	u, err := c.GetUserByScreenName(context.Background(), "gopher")
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != "42" || u.Name != "Gopher" || u.FollowersCount != 7 || u.FollowingCount != 0 || u.ListedCount != 9 || u.Description != "hi" {
		t.Fatalf("bad user: %+v", u)
	}
	if u.CreatedAtTime().Year() != 2010 {
		t.Fatalf("bad time: %v", u.CreatedAtTime())
	}
	call := fx.last("UserByScreenName")
	if call.Header.Get("X-Client-Transaction-Id") == "" {
		t.Error("missing transaction id")
	}
	if call.Header.Get("X-Csrf-Token") != "csrf" || !strings.Contains(call.Header.Get("Cookie"), "auth_token=tok") {
		t.Errorf("missing auth: %v", call.Header)
	}
	if !strings.Contains(call.Query["variables"], `"screen_name":"gopher"`) {
		t.Errorf("variables = %s", call.Query["variables"])
	}
}

func TestErrorMapping(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()

	fx.onStatus("UserByScreenName", 404, `{}`)
	_, err := c.GetUserByScreenName(ctx, "x")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}

	fx.onStatus("UserByScreenName", 429, `{"errors":[{"code":88,"message":"Rate limit exceeded"}]}`)
	fx.on("user_state.json", `{"userState":"suspended"}`)
	_, err = c.GetUserByScreenName(ctx, "x")
	if !errors.Is(err, ErrAccountSuspended) {
		t.Fatalf("want ErrAccountSuspended, got %v", err)
	}
	fx.onStatus("user_state.json", 429, `{}`)
	_, err = c.GetUserByScreenName(ctx, "x")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !errors.Is(err, ErrTooManyRequests) || apiErr.Code != 88 {
		t.Fatalf("want ErrTooManyRequests code 88, got %v", err)
	}

	fx.on("UserByScreenName", `{"errors":[{"code":326,"message":"locked"}]}`)
	if _, err = c.GetUserByScreenName(ctx, "x"); !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("want ErrAccountLocked, got %v", err)
	}

	fx.on("UserByScreenName", `{"data":{}}`)
	if _, err = c.GetUserByScreenName(ctx, "x"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("want ErrUserNotFound, got %v", err)
	}
}

func TestCookiesNeverLeaveX(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("pbs.twimg.com", `img`)
	if _, err := c.download(context.Background(), "https://pbs.twimg.com/media/a.jpg"); err != nil {
		t.Fatal(err)
	}
	if got := fx.last("pbs.twimg.com").Header.Get("Cookie"); got != "" {
		t.Fatalf("cookie leaked to a third-party host: %q", got)
	}
}

func TestParseCookies(t *testing.T) {
	flat, err := ParseCookies([]byte(`{"auth_token":"a","ct0":"b"}`))
	if err != nil || flat["ct0"] != "b" {
		t.Fatal(flat, err)
	}
	list, err := ParseCookies([]byte(`[{"name":"auth_token","value":"a","domain":".x.com"},{"name":"ct0","value":"b"}]`))
	if err != nil || list["auth_token"] != "a" || len(list) != 2 {
		t.Fatal(list, err)
	}
}

func TestResultOverflow(t *testing.T) {
	fetched := 0
	var fetch pageFunc[int]
	fetch = func(_ context.Context, cursor string) (*Result[int], error) {
		fetched++
		return newResult([]int{6, 7}, 2, "", "", fetch), nil
	}
	r := newResult([]int{1, 2, 3, 4, 5}, 2, "next", "", fetch)
	var got []int
	for v, err := range r.All(context.Background()) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, v)
	}
	if len(got) != 7 || fetched != 1 {
		t.Fatalf("got %v after %d fetches", got, fetched)
	}
}

func TestDefaultHeadersAndDecoding(t *testing.T) {
	c, fx := newTestClient(t)
	var zbuf bytes.Buffer
	zw := gzip.NewWriter(&zbuf)
	zw.Write([]byte(userJSON))
	zw.Close()
	fx.onFunc("UserByScreenName", func(fakeCall) (int, string) { return 200, zbuf.String() })
	fx.encoding = "gzip"
	u, err := c.GetUserByScreenName(context.Background(), "gopher")
	if err != nil || u.ID != "42" {
		t.Fatalf("gzip body not decoded: %v %+v", err, u)
	}
	h := fx.last("UserByScreenName").Header
	if h.Get("Accept") != "*/*" || h.Get("Accept-Encoding") != "gzip, deflate" || h.Get("Connection") != "keep-alive" {
		t.Errorf("httpx default headers missing: %v", h)
	}
}

func TestSetProxy(t *testing.T) {
	c, err := New(WithProxy("http://127.0.0.1:8080"))
	if err != nil || c.Proxy() != "http://127.0.0.1:8080" {
		t.Fatal(c.Proxy(), err)
	}
	if err := c.SetProxy("socks5://127.0.0.1:1080"); err != nil || c.Proxy() != "socks5://127.0.0.1:1080" {
		t.Fatal(c.Proxy(), err)
	}
	if err := c.SetProxy("not a url"); err == nil {
		t.Error("an invalid proxy must be refused")
	}
	if _, err := New(WithProxy("not a url")); err == nil {
		t.Error("an invalid proxy must be refused")
	}
	own, _ := newTestClient(t)
	if err := own.SetProxy("http://127.0.0.1:8080"); err == nil {
		t.Error("SetProxy must not silently do nothing on a custom transport")
	}
}
