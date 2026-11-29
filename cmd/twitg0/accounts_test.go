package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0/internal/fakex"
)

func loggedInFake(t *testing.T) *fakex.X {
	fx := fakex.New(t)
	fx.On("account/settings.json", `{"screen_name":"gopher"}`)
	fx.On("UserByScreenName", fakex.UserJSON)
	fx.On("UserByRestId", fakex.UserJSON)
	return fx
}

func TestAccountCommands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TWITG0_HOME", home)
	export := filepath.Join(t.TempDir(), "cookies.json")
	os.WriteFile(export, []byte(`{"auth_token":"tok","ct0":"csrf"}`), 0o600)
	fx := loggedInFake(t)

	out, err := cli(t, fx, "account", "add", "main", export)
	if err != nil || !strings.Contains(out, "account main is @gopher") {
		t.Fatalf("add: %q, %v", out, err)
	}
	path := filepath.Join(home, "accounts", "main.json")
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("saved file: %v, %v", fi, err)
	}

	if out, err = cli(t, fx, "account", "list"); err != nil || !strings.Contains(out, "main") || !strings.Contains(out, "42") {
		t.Errorf("list: %q, %v", out, err)
	}

	// --account uses it, and writes refreshed cookies back.
	fx.OnFunc("UserByScreenName", func(fakex.Call) (int, string) { return 200, fakex.UserJSON })
	if out, err = cli(t, fx, "--account", "main", "user", "gopher"); err != nil || !strings.Contains(out, "@gopher") {
		t.Fatalf("--account: %q, %v", out, err)
	}
	if h := fx.Last("UserByScreenName").Header; h.Get("X-Csrf-Token") != "csrf" || h.Get("X-Guest-Token") != "" {
		t.Errorf("--account must log in: %v", h)
	}
	var st map[string]any
	b, _ := os.ReadFile(path)
	if json.Unmarshal(b, &st) != nil || st["version"] != float64(1) {
		t.Errorf("session after the run: %s", b)
	}

	if _, err = cli(t, fx, "--account", "nobody", "user", "gopher"); err == nil || !strings.Contains(err.Error(), "account add nobody") {
		t.Errorf("unknown account: %v", err)
	}
	if out, err = cli(t, fx, "account", "remove", "main"); err != nil || !strings.Contains(out, "removed main") {
		t.Errorf("remove: %q, %v", out, err)
	}
	if out, _ = cli(t, fx, "account", "list"); !strings.Contains(out, "no saved accounts") {
		t.Errorf("list after remove: %q", out)
	}
}

func TestAccountAddRefusesBadCookies(t *testing.T) {
	t.Setenv("TWITG0_HOME", t.TempDir())
	export := filepath.Join(t.TempDir(), "cookies.json")
	os.WriteFile(export, []byte(`{"auth_token":"bad","ct0":"x"}`), 0o600)
	fx := fakex.New(t)
	fx.OnStatus("account/settings.json", 401, `{"errors":[{"code":32,"message":"Could not authenticate you."}]}`)
	if _, err := cli(t, fx, "account", "add", "bad", export); err == nil || !strings.Contains(err.Error(), "do not work") {
		t.Errorf("want a refusal, got %v", err)
	}
	if _, err := cli(t, fx, "account", "add", "-no-check", "bad", export); err != nil {
		t.Errorf("-no-check: %v", err)
	}
}

func TestSourceFlags(t *testing.T) {
	fx := fakex.New(t)
	for _, args := range [][]string{
		{"--cookies", "a.json", "--account", "x", "user", "y"},
		{"--session", "s.json", "--cookies", "a.json", "user", "y"},
		{"--account", "a", "--account", "b", "user", "y"},
		{"account"},
		{"account", "remove"},
		{"account", "add", "only-name"},
	} {
		if _, err := cli(t, fx, args...); !errors.Is(err, errUsage) {
			t.Errorf("%q: want errUsage, got %v", args, err)
		}
	}
	t.Setenv("TWITG0_HOME", t.TempDir())
	if _, err := cli(t, fx, "--account", "../etc", "user", "y"); err == nil || errors.Is(err, errUsage) {
		t.Errorf("a path as an account name must be refused: %v", err)
	}
	if len(fx.Calls()) != 0 {
		t.Error("flag errors must not reach x.com")
	}
}

func TestSessionFlagSavesBack(t *testing.T) {
	session := filepath.Join(t.TempDir(), "s.json")
	os.WriteFile(session, []byte(`{"auth_token":"tok","ct0":"csrf"}`), 0o600)
	fx := loggedInFake(t)
	if _, err := cli(t, fx, "--session", session, "user", "gopher"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(session)
	if !strings.Contains(string(b), `"version": 1`) {
		t.Errorf("--session must be written back as a session: %s", b)
	}
}
