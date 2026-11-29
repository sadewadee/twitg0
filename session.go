package twitg0

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sadewadee/twitg0/internal/core"
)

// SessionState is what SaveSession writes: the cookies, the settings X
// sees (user agent, language, proxy) and the account id. Keeping them
// together keeps an account looking the same from run to run, which X
// likes better than a fresh fingerprint every time.
type SessionState = core.State

// SessionState returns the client's current state. Cookies X refreshed
// during the run are included.
func (c *Client) SessionState() SessionState { return c.s.State() }

// SaveSession writes the session to path as JSON, readable by the owner
// only. The file is replaced atomically, so a crash never leaves half a
// session behind. Save again after a run: X refreshes cookies as it goes.
func (c *Client) SaveSession(path string) error {
	if c.IsGuest() {
		return errors.New("twitg0: a guest session has nothing worth saving")
	}
	b, err := json.MarshalIndent(c.SessionState(), "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".session-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// LoadSession builds a logged-in Client from a file SaveSession wrote. The
// saved user agent, language and proxy are applied first; opts come after
// and override them. A plain cookie export is accepted too.
func LoadSession(path string, opts ...Option) (*Client, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	st, err := parseState(b)
	if err != nil {
		return nil, fmt.Errorf("twitg0: %s: %w", path, err)
	}
	return NewFromSession(st, opts...)
}

// NewFromSession builds a logged-in Client from a SessionState; see
// LoadSession.
func NewFromSession(st SessionState, opts ...Option) (*Client, error) {
	if len(st.Cookies) == 0 {
		return nil, errors.New("twitg0: the session has no cookies")
	}
	var saved []Option
	if st.UserAgent != "" {
		saved = append(saved, WithUserAgent(st.UserAgent))
	}
	if st.Language != "" {
		saved = append(saved, WithLanguage(st.Language))
	}
	if st.Proxy != "" {
		saved = append(saved, WithProxy(st.Proxy))
	}
	c, err := New(append(saved, opts...)...)
	if err != nil {
		return nil, err
	}
	c.s.RestoreState(st)
	return c, nil
}

// parseState reads a session file, or a cookie export as a session with
// nothing but cookies.
func parseState(b []byte) (SessionState, error) {
	var st SessionState
	if err := json.Unmarshal(b, &st); err == nil && st.Cookies != nil {
		if st.Version > core.StateVersion {
			return st, fmt.Errorf("session format %d is newer than this build understands (%d)", st.Version, core.StateVersion)
		}
		return st, nil
	}
	cookies, err := ParseCookies(b)
	if err != nil {
		return st, err
	}
	return SessionState{Version: core.StateVersion, Cookies: cookies}, nil
}
