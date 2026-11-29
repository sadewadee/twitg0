package core

// StateVersion is the format version State is written with.
const StateVersion = 1

// State is everything needed to pick a logged-in session up again later:
// the cookies plus the settings X sees, which should stay stable for an
// account. It is what twitg0.Client.SaveSession writes.
type State struct {
	Version   int               `json:"version"`
	Cookies   map[string]string `json:"cookies"`
	UserAgent string            `json:"user_agent,omitempty"`
	Language  string            `json:"language,omitempty"`
	Proxy     string            `json:"proxy,omitempty"`
	UserID    string            `json:"user_id,omitempty"`
	ActAs     string            `json:"act_as,omitempty"`
}

// State returns the session's current state.
func (s *Session) State() State {
	s.mu.Lock()
	userID, actAs := s.userID, s.actAs
	s.mu.Unlock()
	return State{
		Version:   StateVersion,
		Cookies:   s.Cookies(),
		UserAgent: s.userAgent,
		Language:  s.language,
		Proxy:     s.Proxy(),
		UserID:    userID,
		ActAs:     actAs,
	}
}

// RestoreState puts saved cookies, the account id and the delegation back.
// User agent, language and proxy are construction options; the caller
// passes them to NewSession.
func (s *Session) RestoreState(st State) {
	s.SetCookies(st.Cookies)
	s.mu.Lock()
	s.userID = st.UserID
	s.actAs = st.ActAs
	s.mu.Unlock()
}
