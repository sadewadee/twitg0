package twitg0_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/users"
)

func TestSaveAndLoadSession(t *testing.T) {
	fx := fakex.New(t)
	c, err := twitg0.New(twitg0.WithHTTPClient(fx), twitg0.WithUserAgent("UA/1"), twitg0.WithLanguage("id"))
	if err != nil {
		t.Fatal(err)
	}
	c.SetCookies(map[string]string{"auth_token": "tok", "ct0": "csrf"})
	c.SetDelegateAccount("99")

	path := filepath.Join(t.TempDir(), "sub", "gopher.json")
	if err := c.SaveSession(path); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("session file mode %v, %v", fi.Mode(), err)
	}
	var raw map[string]any
	b, _ := os.ReadFile(path)
	if json.Unmarshal(b, &raw) != nil || raw["version"] != float64(1) || raw["user_agent"] != "UA/1" || raw["act_as"] != "99" {
		t.Fatalf("saved %s", b)
	}

	// A fresh client from the file speaks with the same voice.
	fx2 := fakex.New(t)
	loaded, err := twitg0.LoadSession(path, twitg0.WithHTTPClient(fx2))
	if err != nil {
		t.Fatal(err)
	}
	fx2.On("UserByScreenName", fakex.UserJSON)
	if _, err := users.GetByScreenName(context.Background(), loaded, "gopher"); err != nil {
		t.Fatal(err)
	}
	h := fx2.Last("UserByScreenName").Header
	if h.Get("User-Agent") != "UA/1" || h.Get("Accept-Language") != "id" || h.Get("X-Csrf-Token") != "csrf" || h.Get("X-Act-As-User-Id") != "99" {
		t.Errorf("restored headers: %v", h)
	}
	if loaded.Cookies()["auth_token"] != "tok" {
		t.Errorf("cookies: %v", loaded.Cookies())
	}

	// Options passed to LoadSession win over the saved ones.
	over, err := twitg0.LoadSession(path, twitg0.WithHTTPClient(fakex.New(t)), twitg0.WithLanguage("en-GB"))
	if err != nil || over.SessionState().Language != "en-GB" {
		t.Errorf("override: %+v, %v", over.SessionState(), err)
	}

	// The session file works wherever a cookie export does.
	c3, _ := twitg0.New(twitg0.WithHTTPClient(fakex.New(t)))
	if err := c3.LoadCookies(path); err != nil || c3.Cookies()["ct0"] != "csrf" {
		t.Errorf("LoadCookies on a session file: %v %v", c3.Cookies(), err)
	}
	// And a plain cookie export loads as a session.
	export := filepath.Join(t.TempDir(), "cookies.json")
	os.WriteFile(export, []byte(`[{"name":"auth_token","value":"a"},{"name":"ct0","value":"b"}]`), 0o600)
	if c4, err := twitg0.LoadSession(export, twitg0.WithHTTPClient(fakex.New(t))); err != nil || c4.Cookies()["ct0"] != "b" {
		t.Errorf("cookie export as session: %v", err)
	}
	// Refusals.
	future := filepath.Join(t.TempDir(), "future.json")
	os.WriteFile(future, []byte(`{"version":99,"cookies":{"a":"b"}}`), 0o600)
	if _, err := twitg0.LoadSession(future); err == nil {
		t.Error("a newer session format must be refused")
	}
	guest, _ := fakex.NewGuestClient(t)
	if err := guest.SaveSession(filepath.Join(t.TempDir(), "g.json")); err == nil {
		t.Error("a guest session must not be saved")
	}
}

// poolClient is a logged-in client whose UserByScreenName answers status.
func poolClient(t *testing.T, status int, header http.Header) (*twitg0.Client, *fakex.X) {
	c, fx := fakex.NewClient(t, twitg0.WithRetry(twitg0.Retry{}))
	fx.On("user_state.json", `{"userState":"normal"}`)
	if status == 200 {
		fx.On("UserByScreenName", fakex.UserJSON)
	} else {
		fx.OnResponse("UserByScreenName", status, header, `{"errors":[{"code":88,"message":"m"}]}`)
	}
	return c, fx
}

func lookup(ctx context.Context, p *twitg0.Pool) (string, error) {
	var who string
	err := p.Do(ctx, func(c *twitg0.Client) error {
		_, err := users.GetByScreenName(ctx, c, "gopher")
		if err == nil {
			who = c.Cookies()["auth_token"]
		}
		return err
	})
	return who, err
}

func TestPoolRotates(t *testing.T) {
	ctx := context.Background()
	a, _ := poolClient(t, 200, nil)
	b, _ := poolClient(t, 200, nil)
	a.SetCookies(map[string]string{"auth_token": "A"})
	b.SetCookies(map[string]string{"auth_token": "B"})
	p := twitg0.NewPool()
	p.Add("a", a)
	p.Add("b", b)
	var got []string
	for range 4 {
		who, err := lookup(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, who)
	}
	if want := []string{"A", "B", "A", "B"}; !equal(got, want) {
		t.Errorf("round robin: %v", got)
	}
}

func TestPoolRestsAThrottledAccount(t *testing.T) {
	ctx := context.Background()
	reset := time.Now().Add(10 * time.Minute).Unix()
	limited, fxA := poolClient(t, 429, http.Header{"X-Rate-Limit-Reset": {strconv.FormatInt(reset, 10)}})
	ok, _ := poolClient(t, 200, nil)
	ok.SetCookies(map[string]string{"auth_token": "OK"})
	p := twitg0.NewPool()
	p.Add("limited", limited)
	p.Add("ok", ok)

	for range 3 {
		if who, err := lookup(ctx, p); err != nil || who != "OK" {
			t.Fatalf("%q, %v", who, err)
		}
	}
	if n := fxA.Count("UserByScreenName"); n != 1 {
		t.Errorf("a resting account must not be called again: %d calls", n)
	}
	acc := p.Accounts()
	if acc[0].PausedUntil.Unix() != reset || !errors.Is(acc[0].Err, twitg0.ErrTooManyRequests) || acc[1].Err != nil {
		t.Errorf("accounts: %+v", acc)
	}
	p.Restore("limited")
	if p.Accounts()[0].PausedUntil != (time.Time{}) {
		t.Error("Restore must put the account back")
	}
}

func TestPoolExhausted(t *testing.T) {
	ctx := context.Background()
	limited, _ := poolClient(t, 429, nil)
	broken, fxB := fakex.NewClient(t, twitg0.WithRetry(twitg0.Retry{}))
	fxB.OnStatus("UserByScreenName", 401, `{"errors":[{"code":32,"message":"Could not authenticate you."}]}`)
	p := twitg0.NewPool()
	p.Cooldown = time.Hour
	p.Add("limited", limited)
	p.Add("broken", broken)

	_, err := lookup(ctx, p)
	if !errors.Is(err, twitg0.ErrPoolExhausted) {
		t.Fatalf("want ErrPoolExhausted, got %v", err)
	}
	acc := p.Accounts()
	if acc[0].PausedUntil.IsZero() || acc[0].OutOfService || !acc[1].OutOfService {
		t.Errorf("accounts: %+v", acc)
	}
	// Nothing left to try: the error says why, and still classifies.
	_, err = lookup(ctx, p)
	if !errors.Is(err, twitg0.ErrPoolExhausted) || !twitg0.IsThrottled(err) {
		t.Errorf("resting pool: %v", err)
	}
	if _, err := lookup(ctx, twitg0.NewPool()); !errors.Is(err, twitg0.ErrPoolExhausted) {
		t.Errorf("empty pool: %v", err)
	}
}

func TestPoolPassesOtherErrors(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("UserByScreenName", `{"data":{}}`)
	other, fxO := poolClient(t, 200, nil)
	p := twitg0.NewPool()
	p.Add("a", c)
	p.Add("b", other)
	if _, err := lookup(context.Background(), p); !errors.Is(err, twitg0.ErrUserNotFound) {
		t.Fatalf("want ErrUserNotFound, got %v", err)
	}
	if fxO.Count("UserByScreenName") != 0 {
		t.Error("an ordinary error must not move the call to another account")
	}
}

func TestPoolConcurrent(t *testing.T) {
	p := twitg0.NewPool()
	for i := range 3 {
		c, _ := poolClient(t, 200, nil)
		p.Add(strconv.Itoa(i), c)
	}
	var wg sync.WaitGroup
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := lookup(context.Background(), p); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
