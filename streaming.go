package twitg0

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"iter"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// TopicTweetEngagement is the streaming topic for the engagement counters
// of a tweet.
func TopicTweetEngagement(tweetID string) string { return "/tweet_engagement/" + tweetID }

// TopicDMUpdate is the streaming topic for new messages in a conversation.
// conversationID is the group id, or "partnerID-yourID" for a one-to-one
// conversation.
func TopicDMUpdate(conversationID string) string { return "/dm_update/" + conversationID }

// TopicDMTyping is the streaming topic for typing indicators in a
// conversation. conversationID is as for TopicDMUpdate.
func TopicDMTyping(conversationID string) string { return "/dm_typing/" + conversationID }

// ErrStreamClosed is returned by a StreamingSession that was closed.
var ErrStreamClosed = errors.New("twitg0: streaming session closed")

// ConfigEvent opens every streaming connection.
type ConfigEvent struct {
	SessionID             string
	SubscriptionTTLMillis int
	HeartbeatMillis       int
}

// SubscriptionsEvent reports the outcome of a subscription change.
type SubscriptionsEvent struct {
	Errors []any
}

// TweetEngagementEvent carries new engagement counters of a tweet. X only
// sends the counters that changed; the others are nil.
type TweetEngagementEvent struct {
	LikeCount      *int
	RetweetCount   *int
	QuoteCount     *int
	ReplyCount     *int
	ViewCount      *int
	ViewCountState string
}

// DMUpdateEvent says UserID sent a message in a conversation.
type DMUpdateEvent struct {
	ConversationID string
	UserID         string
}

// DMTypingEvent says UserID is typing in a conversation.
type DMTypingEvent struct {
	ConversationID string
	UserID         string
}

// Payload holds the events of one stream message; the ones it does not
// carry are nil.
type Payload struct {
	Config          *ConfigEvent
	Subscriptions   *SubscriptionsEvent
	TweetEngagement *TweetEngagementEvent
	DMUpdate        *DMUpdateEvent
	DMTyping        *DMTypingEvent

	// Raw is the payload as X sent it, including event kinds this package
	// does not know.
	Raw map[string]any `json:"-"`
}

// StreamEvent is one message of the stream: a payload and the topic it was
// published on ("" for the config event).
type StreamEvent struct {
	Topic   string
	Payload Payload
}

func streamCount(data map[string]any, path ...any) *int {
	n, ok := lookupInt(data, path...)
	if !ok {
		return nil
	}
	v := int(n)
	return &v
}

// streamPayload builds a Payload from an object keyed by event name.
func streamPayload(data map[string]any) Payload {
	p := Payload{Raw: data}
	for name := range data {
		ev := getMap(data, name)
		switch name {
		case "config":
			p.Config = &ConfigEvent{
				SessionID:             getStr(ev, "session_id"),
				SubscriptionTTLMillis: int(getInt(ev, "subscription_ttl_millis")),
				HeartbeatMillis:       int(getInt(ev, "heartbeat_millis")),
			}
		case "subscriptions":
			p.Subscriptions = &SubscriptionsEvent{Errors: getSlice(ev, "errors")}
		case "tweet_engagement":
			p.TweetEngagement = &TweetEngagementEvent{
				LikeCount:      streamCount(ev, "like_count"),
				RetweetCount:   streamCount(ev, "retweet_count"),
				QuoteCount:     streamCount(ev, "quote_count"),
				ReplyCount:     streamCount(ev, "reply_count"),
				ViewCount:      streamCount(ev, "view_count_info", "count"),
				ViewCountState: getStr(ev, "view_count_info", "state"),
			}
		case "dm_update":
			p.DMUpdate = &DMUpdateEvent{ConversationID: getStr(ev, "conversation_id"), UserID: getStr(ev, "user_id")}
		case "dm_typing":
			p.DMTyping = &DMTypingEvent{ConversationID: getStr(ev, "conversation_id"), UserID: getStr(ev, "user_id")}
		}
	}
	return p
}

// streamConn is one open live_pipeline response.
type streamConn struct {
	body   io.ReadCloser
	r      *bufio.Reader
	cancel context.CancelFunc
}

func (sc *streamConn) close() {
	sc.cancel()
	sc.body.Close()
}

// next returns the next event. The stream is one JSON object per line;
// heartbeats and anything else that is not an event are skipped.
func (sc *streamConn) next() (StreamEvent, error) {
	for {
		line, err := sc.r.ReadBytes('\n')
		if data, jerr := decodeJSON(bytes.TrimSpace(line)); jerr == nil {
			if payload := getMap(data, "payload"); payload != nil {
				return StreamEvent{Topic: getStr(data, "topic"), Payload: streamPayload(payload)}, nil
			}
		}
		if err != nil {
			return StreamEvent{}, err
		}
	}
}

// streamDoer is the transport for the stream request. http.Client.Timeout
// covers reading the body, so the 60 s the default client is built with
// would cut every stream after a minute; the stream gets a copy without it
// (sharing the transport and its connections), as the Python original does
// with timeout=None for this one request. A custom Doer is used as is.
func (s *session) streamDoer() Doer {
	if hc, ok := s.http.(*http.Client); ok && hc.Timeout != 0 {
		clone := *hc
		clone.Timeout = 0
		return &clone
	}
	return s.http
}

// streamOpen connects to the event stream and reads the config event every
// connection starts with. ctx bounds only that: the connection it returns
// outlives ctx and ends with streamConn.close.
func (c *Client) streamOpen(ctx context.Context, topics []string) (*streamConn, StreamEvent, error) {
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	fail := func(err error) (*streamConn, StreamEvent, error) {
		cancel()
		if cerr := ctx.Err(); cerr != nil {
			err = cerr
		}
		return nil, StreamEvent{}, err
	}

	u := v11LivePipelineEvents + "?" + url.Values{"topics": {strings.Join(topics, ",")}}.Encode()
	req, err := http.NewRequestWithContext(sctx, http.MethodGet, u, nil)
	if err != nil {
		return fail(err)
	}
	// session.send reads whole bodies, so the request is built here: the
	// base headers and, the host being an x.com one, the session cookies.
	req.Header = c.headers()
	req.Header.Del("Content-Type")
	if ch := c.cookieHeader(); ch != "" {
		req.Header.Set("Cookie", ch)
	}
	resp, err := c.streamDoer().Do(req)
	if err != nil {
		return fail(err)
	}
	c.storeResponseCookies(resp)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
		resp.Body.Close()
		data, _ := decodeJSON(body)
		return fail(&APIError{
			Kind:       statusKind(resp.StatusCode),
			StatusCode: resp.StatusCode,
			Code:       int(getInt(data, "errors", 0, "code")),
			Message:    string(body),
			Header:     resp.Header,
		})
	}
	conn := &streamConn{body: resp.Body, r: bufio.NewReader(resp.Body), cancel: cancel}
	ev, err := conn.next()
	switch {
	case err == io.EOF:
		err = newErr(ErrTwitter, "the stream ended before its config event")
	case err == nil && ev.Payload.Config == nil:
		err = newErr(ErrTwitter, "the stream did not open with a config event")
	}
	if err != nil {
		conn.close()
		return fail(err)
	}
	return conn, ev, nil
}

// StreamingSession is a live connection to X's event stream. It is safe to
// call Close, Reconnect and UpdateSubscriptions while another goroutine
// ranges over Events; Events itself is for one goroutine at a time.
type StreamingSession struct {
	// AutoReconnect makes Events open a new connection when X ends the
	// stream. GetStreamingSession sets it; change it before calling Events.
	AutoReconnect bool

	client *Client

	mu     sync.Mutex
	id     string
	topics []string
	conn   *streamConn
	closed bool
}

// GetStreamingSession opens the event stream for the given topics (see
// TopicTweetEngagement, TopicDMUpdate and TopicDMTyping).
//
//	session, err := client.GetStreamingSession(ctx, twitg0.TopicDMUpdate(conversationID))
//	if err != nil { ... }
//	defer session.Close()
//	for ev, err := range session.Events(ctx) {
//	    if err != nil { ... break }
//	    if u := ev.Payload.DMUpdate; u != nil {
//	        fmt.Println(u.UserID, "sent a message in", u.ConversationID)
//	    }
//	}
//
// ctx bounds connecting only; the stream then lives until Close.
//
// The response is read for as long as the session lives, which a transport
// with an overall timeout cannot do. The default client's 60 s
// http.Client.Timeout is lifted for this one request; a Doer passed to
// WithHTTPClient must not impose one, and must hand the body over as it
// arrives rather than buffer it.
func (c *Client) GetStreamingSession(ctx context.Context, topics ...string) (*StreamingSession, error) {
	s := &StreamingSession{client: c, AutoReconnect: true}
	for _, t := range topics {
		s.addTopic(t)
	}
	if _, err := s.Reconnect(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// ID is the id of the current connection's session; it changes on every
// reconnect.
func (s *StreamingSession) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id
}

// Topics are the topics the session is subscribed to.
func (s *StreamingSession) Topics() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.topics...)
}

func (s *StreamingSession) String() string { return `<StreamingSession id="` + s.ID() + `">` }

// addTopic is called with mu held, or before the session is shared.
func (s *StreamingSession) addTopic(topic string) {
	if !slices.Contains(s.topics, topic) {
		s.topics = append(s.topics, topic)
	}
}

// Reconnect replaces the connection with a new one and returns the config
// event it opens with. Events does this by itself, see AutoReconnect.
func (s *StreamingSession) Reconnect(ctx context.Context) (StreamEvent, error) {
	if _, closed := s.current(); closed {
		return StreamEvent{}, ErrStreamClosed
	}
	conn, ev, err := s.client.streamOpen(ctx, s.Topics())
	if err != nil {
		return StreamEvent{}, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		conn.close()
		return StreamEvent{}, ErrStreamClosed
	}
	old := s.conn
	s.conn, s.id = conn, ev.Payload.Config.SessionID
	s.mu.Unlock()
	if old != nil {
		old.close()
	}
	return ev, nil
}

func (s *StreamingSession) current() (conn *streamConn, closed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn, s.closed
}

// drop closes conn, or the current connection when conn is nil, and reports
// whether the session was still using it.
func (s *StreamingSession) drop(conn *streamConn) bool {
	s.mu.Lock()
	if conn == nil {
		conn = s.conn
	}
	wasCurrent := conn != nil && conn == s.conn
	if wasCurrent {
		s.conn = nil
	}
	s.mu.Unlock()
	if conn != nil {
		conn.close()
	}
	return wasCurrent
}

// Close ends the session and closes its connection; a pending Events loop
// ends. It always returns nil.
func (s *StreamingSession) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.drop(nil)
	return nil
}

// Events iterates over the stream:
//
//	for ev, err := range session.Events(ctx) { ... }
//
// The iteration ends, with the connection closed, when ctx is done (the
// last value is ctx's error), when the stream fails (the last value is that
// error), when Close is called, and when X ends the stream while
// AutoReconnect is off. With AutoReconnect on, the end of the stream opens
// a new connection instead and its config event is yielded like any other.
//
// Breaking out of the loop leaves the connection open, so Events can be
// called again to carry on; either way call Close when done. Called on a
// session whose connection has ended, Events connects again first.
func (s *StreamingSession) Events(ctx context.Context) iter.Seq2[StreamEvent, error] {
	return func(yield func(StreamEvent, error) bool) {
		// A read blocked on the network only returns once the connection
		// is closed.
		stop := context.AfterFunc(ctx, func() { s.drop(nil) })
		defer stop()
		for {
			if err := ctx.Err(); err != nil {
				s.drop(nil)
				yield(StreamEvent{}, err)
				return
			}
			conn, closed := s.current()
			if closed {
				return
			}
			if conn == nil {
				ev, err := s.Reconnect(ctx)
				if errors.Is(err, ErrStreamClosed) {
					return
				}
				if err != nil {
					yield(StreamEvent{}, err)
					return
				}
				if !yield(ev, nil) {
					return
				}
				continue
			}
			ev, err := conn.next()
			if err == nil {
				if !yield(ev, nil) {
					return
				}
				continue
			}
			if !s.drop(conn) {
				// Closed under the read by ctx, Close or Reconnect; the
				// top of the loop sorts out which.
				continue
			}
			if err != io.EOF {
				yield(StreamEvent{}, err)
				return
			}
			if !s.AutoReconnect {
				return
			}
		}
	}
}

// UpdateSubscriptions adds and removes topics on the live session and
// returns X's answer (its Subscriptions event lists what was refused).
// Either list may be nil.
//
// X does not accept dm_update and dm_typing topics here; open the session
// with them instead.
func (s *StreamingSession) UpdateSubscriptions(ctx context.Context, subscribe, unsubscribe []string) (Payload, error) {
	header := s.client.formHeaders()
	header.Set("LivePipeline-Session", s.ID())
	resp, _, err := s.client.post(ctx, v11LivePipelineUpdateSubscriptions, &call{
		Header: header,
		Form: url.Values{
			"sub_topics":   {strings.Join(subscribe, ",")},
			"unsub_topics": {strings.Join(unsubscribe, ",")},
		},
	})
	if err != nil {
		return Payload{}, err
	}
	s.mu.Lock()
	for _, t := range subscribe {
		s.addTopic(t)
	}
	s.topics = slices.DeleteFunc(s.topics, func(t string) bool { return slices.Contains(unsubscribe, t) })
	s.mu.Unlock()
	return streamPayload(getMap(resp)), nil
}
