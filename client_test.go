package twitg0_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/users"
)

func TestRequestPipeline(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("UserByScreenName", fakex.UserJSON)
	u, err := users.GetByScreenName(context.Background(), c, "gopher")
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != "42" || u.Name != "Gopher" || u.FollowersCount != 7 || u.FollowingCount != 0 || u.ListedCount != 9 || u.Description != "hi" {
		t.Fatalf("bad user: %+v", u)
	}
	if u.CreatedAtTime().Year() != 2010 {
		t.Fatalf("bad time: %v", u.CreatedAtTime())
	}
	call := fx.Last("UserByScreenName")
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
	c, fx := fakex.NewClient(t)
	ctx := context.Background()

	fx.OnStatus("UserByScreenName", 404, `{}`)
	_, err := users.GetByScreenName(ctx, c, "x")
	if !errors.Is(err, twitg0.ErrNotFound) {
		t.Fatalf("want twitg0.ErrNotFound, got %v", err)
	}

	fx.OnStatus("UserByScreenName", 429, `{"errors":[{"code":88,"message":"Rate limit exceeded"}]}`)
	fx.On("user_state.json", `{"userState":"suspended"}`)
	_, err = users.GetByScreenName(ctx, c, "x")
	if !errors.Is(err, twitg0.ErrAccountSuspended) {
		t.Fatalf("want twitg0.ErrAccountSuspended, got %v", err)
	}
	fx.OnStatus("user_state.json", 429, `{}`)
	_, err = users.GetByScreenName(ctx, c, "x")
	var apiErr *twitg0.APIError
	if !errors.As(err, &apiErr) || !errors.Is(err, twitg0.ErrTooManyRequests) || apiErr.Code != 88 {
		t.Fatalf("want twitg0.ErrTooManyRequests code 88, got %v", err)
	}

	fx.On("UserByScreenName", `{"errors":[{"code":326,"message":"locked"}]}`)
	if _, err = users.GetByScreenName(ctx, c, "x"); !errors.Is(err, twitg0.ErrAccountLocked) {
		t.Fatalf("want twitg0.ErrAccountLocked, got %v", err)
	}

	fx.On("UserByScreenName", `{"data":{}}`)
	if _, err = users.GetByScreenName(ctx, c, "x"); !errors.Is(err, twitg0.ErrUserNotFound) {
		t.Fatalf("want twitg0.ErrUserNotFound, got %v", err)
	}
}

func TestCookiesNeverLeaveX(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("pbs.twimg.com", `img`)
	if _, err := core.From(c).Download(context.Background(), "https://pbs.twimg.com/media/a.jpg"); err != nil {
		t.Fatal(err)
	}
	if got := fx.Last("pbs.twimg.com").Header.Get("Cookie"); got != "" {
		t.Fatalf("cookie leaked to a third-party host: %q", got)
	}
}

func TestParseCookies(t *testing.T) {
	flat, err := twitg0.ParseCookies([]byte(`{"auth_token":"a","ct0":"b"}`))
	if err != nil || flat["ct0"] != "b" {
		t.Fatal(flat, err)
	}
	list, err := twitg0.ParseCookies([]byte(`[{"name":"auth_token","value":"a","domain":".x.com"},{"name":"ct0","value":"b"}]`))
	if err != nil || list["auth_token"] != "a" || len(list) != 2 {
		t.Fatal(list, err)
	}
}

func TestDefaultHeadersAndDecoding(t *testing.T) {
	c, fx := fakex.NewClient(t)
	var zbuf bytes.Buffer
	zw := gzip.NewWriter(&zbuf)
	zw.Write([]byte(fakex.UserJSON))
	zw.Close()
	fx.OnFunc("UserByScreenName", func(fakex.Call) (int, string) { return 200, zbuf.String() })
	fx.Encoding = "gzip"
	u, err := users.GetByScreenName(context.Background(), c, "gopher")
	if err != nil || u.ID != "42" {
		t.Fatalf("gzip body not decoded: %v %+v", err, u)
	}
	h := fx.Last("UserByScreenName").Header
	if h.Get("Accept") != "*/*" || h.Get("Accept-Encoding") != "gzip, deflate" || h.Get("Connection") != "keep-alive" {
		t.Errorf("default headers missing: %v", h)
	}
}

func TestSetProxy(t *testing.T) {
	c, err := twitg0.New(twitg0.WithProxy("http://127.0.0.1:8080"))
	if err != nil || c.Proxy() != "http://127.0.0.1:8080" {
		t.Fatal(c.Proxy(), err)
	}
	if err := c.SetProxy("socks5://127.0.0.1:1080"); err != nil || c.Proxy() != "socks5://127.0.0.1:1080" {
		t.Fatal(c.Proxy(), err)
	}
	if err := c.SetProxy("not a url"); err == nil {
		t.Error("an invalid proxy must be refused")
	}
	if _, err := twitg0.New(twitg0.WithProxy("not a url")); err == nil {
		t.Error("an invalid proxy must be refused")
	}
	own, _ := fakex.NewClient(t)
	if err := own.SetProxy("http://127.0.0.1:8080"); err == nil {
		t.Error("SetProxy must not silently do nothing on a custom transport")
	}
}

func TestGuestClient(t *testing.T) {
	c, fx := fakex.NewGuestClient(t)
	if !c.IsGuest() {
		t.Fatal("NewGuest must make a guest client")
	}
	fx.On("guest/activate.json", `{"guest_token":"g123"}`)
	if err := c.Activate(context.Background()); err != nil || c.GuestToken() != "g123" {
		t.Fatalf("activate: %q, %v", c.GuestToken(), err)
	}
	if h := fx.Last("guest/activate.json").Header; h.Get("X-Guest-Token") != "" || h.Get("X-Csrf-Token") != "" {
		t.Errorf("activation headers: %v", h)
	}
	fx.On("UserByScreenName", fakex.UserJSON)
	if _, err := users.GetByScreenName(context.Background(), c, "gopher"); err != nil {
		t.Fatal(err)
	}
	h := fx.Last("UserByScreenName").Header
	if h.Get("X-Guest-Token") != "g123" || h.Get("X-Twitter-Auth-Type") != "" || h.Get("X-Csrf-Token") != "" {
		t.Errorf("guest headers: %v", h)
	}

	logged, _ := fakex.NewClient(t)
	if logged.IsGuest() || logged.Activate(context.Background()) == nil {
		t.Error("Activate is for guest clients only")
	}
}

func TestExtDroppedOnAccountSwitch(t *testing.T) {
	c, _ := fakex.NewClient(t)
	s := core.From(c)
	type key struct{}
	made := 0
	get := func() any { return s.Ext(key{}, func() any { made++; return made }) }
	first := get()
	second := get() // a second call must not make a new value
	if first != 1 || second != 1 {
		t.Fatal("Ext must cache")
	}
	c.SetCookies(map[string]string{"auth_token": "other"})
	if get() != 2 {
		t.Error("SetCookies must drop per-account state")
	}
	c.ClearCookies()
	if get() != 3 {
		t.Error("ClearCookies must drop per-account state")
	}
}
