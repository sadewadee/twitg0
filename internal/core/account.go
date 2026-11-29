package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"sync"

	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// The public twitg0.Client wraps a *Session in an unexported field. The
// feature packages receive a *twitg0.Client and reach its session through
// From, which twitg0 wires up with Register - so the plumbing stays out of
// the public API.
var (
	fromMu sync.RWMutex
	fromFn func(any) *Session
)

// Register installs the accessor From uses. twitg0 calls it from init.
func Register(f func(client any) *Session) {
	fromMu.Lock()
	fromFn = f
	fromMu.Unlock()
}

// From returns the session behind a *twitg0.Client. It panics on a nil
// client, the way a method call on one would.
func From(client any) *Session {
	fromMu.RLock()
	f := fromFn
	fromMu.RUnlock()
	s := f(client)
	if s == nil {
		panic("twitg0: nil Client")
	}
	return s
}

// Headers are the base headers for API requests.
func (s *Session) Headers() http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+s.token)
	h.Set("Content-Type", "application/json")
	h.Set("X-Twitter-Active-User", "yes")
	h.Set("User-Agent", s.userAgent)
	if s.language != "" {
		h.Set("Accept-Language", s.language)
		h.Set("X-Twitter-Client-Language", s.language)
	}
	s.mu.Lock()
	guestToken, actAs := s.guestToken, s.actAs
	s.mu.Unlock()
	if s.guest {
		h.Set("Referer", "https://"+api.Domain)
		if guestToken != "" {
			h.Set("X-Guest-Token", guestToken)
		}
		return h
	}
	h.Set("X-Twitter-Auth-Type", "OAuth2Session")
	h.Set("Referer", "https://"+api.Domain+"/")
	if ct0 := s.Cookie("ct0"); ct0 != "" {
		h.Set("X-Csrf-Token", ct0)
	}
	if actAs != "" {
		h.Set("X-Act-As-User-Id", actAs)
	}
	return h
}

// FormHeaders are the base headers with a urlencoded content type, for the
// v1.1 endpoints that take a form body.
func (s *Session) FormHeaders() http.Header {
	h := s.Headers()
	h.Set("Content-Type", "application/x-www-form-urlencoded")
	return h
}

// IsGuest reports whether the session is a guest session.
func (s *Session) IsGuest() bool { return s.guest }

// Activate obtains a guest token.
func (s *Session) Activate(ctx context.Context) error {
	if !s.guest {
		return errors.New("twitg0: Activate is for guest clients")
	}
	h := s.Headers()
	h.Del("X-Twitter-Active-User")
	h.Del("X-Guest-Token")
	resp, _, err := s.Post(ctx, api.V11GuestActivate, &Call{Header: h})
	if err != nil {
		return err
	}
	token := jsonx.Str(resp, "guest_token")
	if token == "" {
		return NewErr(ErrTwitter, "guest activation returned no token")
	}
	s.mu.Lock()
	s.guestToken = token
	s.mu.Unlock()
	return nil
}

// GuestToken is the token obtained by Activate, or "".
func (s *Session) GuestToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.guestToken
}

// SetCookies adds cookies; see twitg0.Client.SetCookies.
func (s *Session) SetCookies(cookies map[string]string) {
	for k, v := range cookies {
		s.SetCookie(k, v)
	}
	// Without a ct0 the first write request answers 403 code 353. X also
	// validates the shape: a self-generated value only passes at exactly
	// 32 hex characters.
	if s.Cookie("ct0") == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		s.SetCookie("ct0", hex.EncodeToString(b))
	}
	s.forgetAccount()
}

// ClearCookies drops every cookie.
func (s *Session) ClearCookies() {
	s.RestoreCookies(nil)
	s.forgetAccount()
}

// forgetAccount drops what belonged to the previous cookies: the memoised
// account, other packages' per-account state and the transaction keys.
func (s *Session) forgetAccount() {
	s.mu.Lock()
	s.userID = ""
	s.ext = nil
	s.mu.Unlock()
	s.tx.Reset()
}

// SetActAs sets the delegated account id; "" clears it.
func (s *Session) SetActAs(userID string) {
	s.mu.Lock()
	s.actAs = userID
	s.mu.Unlock()
}

// Ext returns the value stored under key, creating it with make on first
// use. It lets a feature package keep per-account state (a Spaces login,
// say) on the session; changing cookies drops it.
func (s *Session) Ext(key any, make func() any) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.ext[key]; ok {
		return v
	}
	if s.ext == nil {
		s.ext = map[any]any{}
	}
	v := make()
	s.ext[key] = v
	return v
}

// SetUserID records the id of the authenticated account, e.g. after a
// login flow told it, so UserID does not have to ask X.
func (s *Session) SetUserID(id string) {
	s.mu.Lock()
	s.userID = id
	s.mu.Unlock()
}

// UserID returns the id of the authenticated account.
func (s *Session) UserID(ctx context.Context) (string, error) {
	s.mu.Lock()
	id := s.userID
	s.mu.Unlock()
	if id != "" {
		return id, nil
	}
	settings, _, err := s.Get(ctx, api.V11Settings, nil)
	if err != nil {
		return "", err
	}
	screenName := jsonx.Str(settings, "screen_name")
	resp, _, err := s.GQLGet(ctx, api.GQLUserByScreenName,
		Vars{"screen_name": screenName, "withSafetyModeUserFields": false},
		api.UserFeatures,
		Vars{"fieldToggles": Vars{"withAuxiliaryUserLabels": false}})
	if err != nil {
		return "", err
	}
	id = jsonx.Str(resp, "data", "user", "result", "rest_id")
	if id == "" {
		return "", NewErr(ErrUserNotFound, "the user %q does not exist", screenName)
	}
	s.mu.Lock()
	s.userID = id
	s.mu.Unlock()
	return id, nil
}

// IsLoggedIn reports whether X still accepts the session cookies.
func (s *Session) IsLoggedIn(ctx context.Context) (bool, error) {
	data, _, err := s.Get(ctx, api.V11Settings, nil)
	if err != nil {
		for _, kind := range []error{ErrUnauthorized, ErrForbidden, ErrAccountLocked, ErrAccountSuspended, ErrClientTransaction} {
			if errors.Is(err, kind) {
				return false, nil
			}
		}
		return false, err
	}
	// A 200 that is not JSON is a Cloudflare interstitial, most often.
	return jsonx.Str(data, "screen_name") != "", nil
}

// Logout ends the session on X's side.
func (s *Session) Logout(ctx context.Context) error {
	_, _, err := s.Post(ctx, api.V11AccountLogout, nil)
	return err
}

// ErrNoCaptchaSolver: Unlock was called on a client without a captcha
// solver (see the captcha package).
var ErrNoCaptchaSolver = errors.New("twitg0: no captcha solver is set; see captcha.Use")

// SetUnlocker installs the account unlock the captcha package provides;
// with one set, a call answered "account locked" (code 326) unlocks the
// account and is made again.
func (s *Session) SetUnlocker(f func(ctx context.Context) error) {
	s.mu.Lock()
	s.unlock = f
	s.mu.Unlock()
}

func (s *Session) unlocker() func(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.unlock
}

// Unlock unlocks a locked account through the installed captcha solver.
func (s *Session) Unlock(ctx context.Context) error {
	f := s.unlocker()
	if f == nil {
		return ErrNoCaptchaSolver
	}
	return f(ctx)
}

// UserAgent is the User-Agent the session sends.
func (s *Session) UserAgent() string { return s.userAgent }
