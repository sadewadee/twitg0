package streaming

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

const streamConfigLine = `{"topic":"/system/config","payload":{"config":{"session_id":"s1","subscription_ttl_millis":120000,"heartbeat_millis":25000}}}`

func TestStreamPayload(t *testing.T) {
	data, err := jsonx.Decode([]byte(`{
	 "config":{"session_id":"s1","subscription_ttl_millis":120000,"heartbeat_millis":25000},
	 "subscriptions":{"errors":[{"topic":"/x","code":1}]},
	 "tweet_engagement":{"like_count":"12","retweet_count":3,"view_count_info":{"count":"900","state":"EnabledWithCount"}},
	 "dm_update":{"conversation_id":"7-42","user_id":"7"},
	 "dm_typing":{"conversation_id":"G1","user_id":"8"},
	 "something_new":{"a":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	p := streamPayload(jsonx.Map(data))
	if p.Config == nil || *p.Config != (ConfigEvent{SessionID: "s1", SubscriptionTTLMillis: 120000, HeartbeatMillis: 25000}) {
		t.Errorf("config = %+v", p.Config)
	}
	if p.Subscriptions == nil || len(p.Subscriptions.Errors) != 1 {
		t.Errorf("subscriptions = %+v", p.Subscriptions)
	}
	e := p.TweetEngagement
	if e == nil || e.LikeCount == nil || *e.LikeCount != 12 || e.RetweetCount == nil || *e.RetweetCount != 3 ||
		e.ViewCount == nil || *e.ViewCount != 900 || e.ViewCountState != "EnabledWithCount" {
		t.Fatalf("tweet engagement = %+v", e)
	}
	if e.QuoteCount != nil || e.ReplyCount != nil {
		t.Errorf("counters X did not send must stay nil: %+v", e)
	}
	if p.DMUpdate == nil || *p.DMUpdate != (DMUpdateEvent{ConversationID: "7-42", UserID: "7"}) {
		t.Errorf("dm update = %+v", p.DMUpdate)
	}
	if p.DMTyping == nil || *p.DMTyping != (DMTypingEvent{ConversationID: "G1", UserID: "8"}) {
		t.Errorf("dm typing = %+v", p.DMTyping)
	}
	if !jsonx.Has(p.Raw, "something_new") {
		t.Error("unknown events must stay reachable through Raw")
	}

	if p = streamPayload(nil); p.Config != nil || p.DMUpdate != nil {
		t.Errorf("empty payload = %+v", p)
	}
	if TopicTweetEngagement("1") != "/tweet_engagement/1" || TopicDMUpdate("7-42") != "/dm_update/7-42" || TopicDMTyping("G1") != "/dm_typing/G1" {
		t.Error("bad topic")
	}
}

// collect drains Events and returns what it yielded.
func collectStream(ctx context.Context, s *StreamingSession) (events []StreamEvent, last error) {
	for ev, err := range s.Events(ctx) {
		if err != nil {
			return events, err
		}
		events = append(events, ev)
	}
	return events, nil
}

func TestStreamingSession(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("live_pipeline/events", streamConfigLine+"\r\n"+
		"\r\n"+ // heartbeat
		"not json\n"+
		`{"topic":"/noise"}`+"\n"+
		`{"topic":"/tweet_engagement/1","payload":{"tweet_engagement":{"like_count":"5"}}}`+"\n"+
		`{"topic":"/dm_update/7-42","payload":{"dm_update":{"conversation_id":"7-42","user_id":"7"}}}`) // no final newline

	topics := []string{TopicTweetEngagement("1"), TopicDMUpdate("7-42"), TopicTweetEngagement("1")}
	s, err := Open(ctx, c, topics...)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.ID() != "s1" || strings.Join(s.Topics(), " ") != "/tweet_engagement/1 /dm_update/7-42" {
		t.Fatalf("session id=%q topics=%v", s.ID(), s.Topics())
	}
	call := fx.Last("live_pipeline/events")
	if call.Method != "GET" || !strings.HasPrefix(call.URL, "https://api.x.com/live_pipeline/events?") ||
		call.Query["topics"] != "/tweet_engagement/1,/dm_update/7-42" {
		t.Errorf("stream request = %s %s", call.Method, call.URL)
	}
	if !strings.Contains(call.Header.Get("Cookie"), "auth_token=tok") || call.Header.Get("X-Csrf-Token") != "csrf" ||
		!strings.HasPrefix(call.Header.Get("Authorization"), "Bearer ") || call.Header.Get("Content-Type") != "" {
		t.Errorf("stream headers = %v", call.Header)
	}

	s.AutoReconnect = false
	events, err := collectStream(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v", events)
	}
	if e := events[0]; e.Topic != "/tweet_engagement/1" || e.Payload.TweetEngagement == nil || *e.Payload.TweetEngagement.LikeCount != 5 {
		t.Errorf("event 0 = %+v", e)
	}
	if e := events[1]; e.Topic != "/dm_update/7-42" || e.Payload.DMUpdate == nil || e.Payload.DMUpdate.UserID != "7" {
		t.Errorf("event 1 = %+v", e)
	}
	if fx.Count("live_pipeline/events") != 1 {
		t.Error("reconnected with AutoReconnect off")
	}

	// The connection has ended; asking for events again opens a new one.
	events, err = collectStream(ctx, s)
	if err != nil || len(events) != 3 || events[0].Payload.Config == nil || fx.Count("live_pipeline/events") != 2 {
		t.Fatalf("second run: %+v %v", events, err)
	}

	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	events, err = collectStream(ctx, s)
	if err != nil || len(events) != 0 || fx.Count("live_pipeline/events") != 2 {
		t.Fatalf("a closed session must stay closed: %+v %v", events, err)
	}
	if _, err = s.Reconnect(ctx); !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("want ErrStreamClosed, got %v", err)
	}
}

func TestStreamingAutoReconnect(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	n := 0
	fx.OnFunc("live_pipeline/events", func(fakex.Call) (int, string) {
		n++
		switch n {
		case 1:
			return 200, streamConfigLine + "\n" + `{"topic":"/a","payload":{"dm_typing":{"conversation_id":"c","user_id":"1"}}}` + "\n"
		case 2:
			return 200, strings.Replace(streamConfigLine, "s1", "s2", 1) + "\n" + `{"topic":"/b","payload":{"dm_typing":{"conversation_id":"c","user_id":"2"}}}` + "\n"
		}
		return 200, "\n"
	})
	s, err := Open(ctx, c, TopicDMTyping("c"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	events, err := collectStream(ctx, s)
	if !errors.Is(err, twitg0.ErrTwitter) {
		t.Fatalf("a stream that ends before its config event must fail, got %v", err)
	}
	if len(events) != 3 || events[0].Topic != "/a" || events[1].Payload.Config == nil || events[1].Payload.Config.SessionID != "s2" || events[2].Topic != "/b" {
		t.Fatalf("events = %+v", events)
	}
	if s.ID() != "s2" {
		t.Errorf("session id not refreshed on reconnect: %q", s.ID())
	}
}

func TestStreamingOpenErrors(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()

	fx.OnStatus("live_pipeline/events", 403, `{"errors":[{"code":353,"message":"csrf"}]}`)
	var apiErr *twitg0.APIError
	if _, err := Open(ctx, c, "/t"); !errors.As(err, &apiErr) || !errors.Is(err, twitg0.ErrForbidden) || apiErr.Code != 353 {
		t.Fatalf("want ErrForbidden code 353, got %v", err)
	}
	fx.On("live_pipeline/events", `{"topic":"/t","payload":{"dm_update":{"conversation_id":"c","user_id":"1"}}}`+"\n")
	if _, err := Open(ctx, c, "/t"); !errors.Is(err, twitg0.ErrTwitter) {
		t.Fatalf("want ErrTwitter without a config event, got %v", err)
	}
}

// streamPipe is a Doer that serves live_pipeline/events from a pipe the test
// writes to, and everything else from a fakeX. Like a real transport it
// fails the body when the request context is cancelled.
type streamPipe struct {
	fx *fakex.X

	mu      sync.Mutex
	writers []*io.PipeWriter
}

func (p *streamPipe) Do(req *http.Request) (*http.Response, error) {
	if !strings.Contains(req.URL.Path, "live_pipeline/events") {
		return p.fx.Do(req)
	}
	pr, pw := io.Pipe()
	context.AfterFunc(req.Context(), func() { pw.CloseWithError(req.Context().Err()) })
	p.mu.Lock()
	p.writers = append(p.writers, pw)
	p.mu.Unlock()
	go io.WriteString(pw, streamConfigLine+"\n")
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: pr, Request: req}, nil
}

// writer is the server side of the n-th stream connection.
func (p *streamPipe) writer(n int) *io.PipeWriter {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.writers[n]
}

func newStreamPipeClient(t *testing.T) (*twitg0.Client, *streamPipe) {
	t.Helper()
	p := &streamPipe{fx: fakex.New(t)}
	c, err := twitg0.New(twitg0.WithHTTPClient(p))
	if err != nil {
		t.Fatal(err)
	}
	c.SetCookies(map[string]string{"auth_token": "tok", "ct0": "csrf"})
	return c, p
}

const streamTypingLine = `{"topic":"/dm_typing/c","payload":{"dm_typing":{"conversation_id":"c","user_id":"1"}}}` + "\n"

func TestStreamingCancel(t *testing.T) {
	c, p := newStreamPipeClient(t)

	// The context a session is opened with bounds connecting only.
	openCtx, openCancel := context.WithCancel(context.Background())
	s, err := Open(openCtx, c, TopicDMTyping("c"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	openCancel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go io.WriteString(p.writer(0), streamTypingLine)
	var got []StreamEvent
	var last error
	for ev, err := range s.Events(ctx) {
		if err != nil {
			last = err
			break
		}
		got = append(got, ev)
		// Nothing more is coming: cancel once the next read is blocked.
		time.AfterFunc(50*time.Millisecond, cancel)
	}
	if len(got) != 1 || got[0].Payload.DMTyping == nil || !errors.Is(last, context.Canceled) {
		t.Fatalf("events = %+v, last = %v", got, last)
	}
	// The body is closed: the server side cannot write any more.
	if _, err = io.WriteString(p.writer(0), streamTypingLine); err == nil {
		t.Fatal("the response body was left open after ctx was cancelled")
	}
}

func TestStreamingClose(t *testing.T) {
	c, p := newStreamPipeClient(t)
	ctx := context.Background()
	s, err := Open(ctx, c, TopicDMTyping("c"))
	if err != nil {
		t.Fatal(err)
	}

	type result struct {
		events []StreamEvent
		err    error
	}
	done := make(chan result, 1)
	go func() {
		events, err := collectStream(ctx, s)
		done <- result{events, err}
	}()
	if _, err = io.WriteString(p.writer(0), streamTypingLine); err != nil {
		t.Fatal(err)
	}
	s.Close()
	select {
	case r := <-done:
		if r.err != nil || len(r.events) != 1 {
			t.Fatalf("Close must end the loop quietly: %+v %v", r.events, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Events still blocked after Close")
	}
	if _, err = io.WriteString(p.writer(0), streamTypingLine); err == nil {
		t.Fatal("the response body was left open after Close")
	}
	if len(p.writers) != 1 {
		t.Fatalf("reconnected after Close: %d connections", len(p.writers))
	}
}

func TestStreamingBreakKeepsConnection(t *testing.T) {
	c, p := newStreamPipeClient(t)
	ctx := context.Background()
	s, err := Open(ctx, c, TopicDMTyping("c"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	go func() {
		io.WriteString(p.writer(0), streamTypingLine)
		io.WriteString(p.writer(0), strings.Replace(streamTypingLine, `"user_id":"1"`, `"user_id":"2"`, 1))
	}()
	var users []string
	for range 2 {
		for ev, err := range s.Events(ctx) {
			if err != nil {
				t.Fatal(err)
			}
			users = append(users, ev.Payload.DMTyping.UserID)
			break
		}
	}
	if strings.Join(users, ",") != "1,2" || len(p.writers) != 1 {
		t.Fatalf("users = %v over %d connections", users, len(p.writers))
	}
}

func TestStreamingUpdateSubscriptions(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("live_pipeline/events", streamConfigLine+"\n")
	fx.On("live_pipeline/update_subscriptions", `{"subscriptions":{"errors":[{"topic":"/dm_update/9-42"}]}}`)

	s, err := Open(ctx, c, "/tweet_engagement/1", "/tweet_engagement/2")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := s.UpdateSubscriptions(ctx, []string{"/tweet_engagement/3", "/tweet_engagement/2"}, []string{"/tweet_engagement/1"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Subscriptions == nil || len(p.Subscriptions.Errors) != 1 {
		t.Errorf("payload = %+v", p)
	}
	if got := strings.Join(s.Topics(), " "); got != "/tweet_engagement/2 /tweet_engagement/3" {
		t.Errorf("topics = %q", got)
	}
	call := fx.Last("live_pipeline/update_subscriptions")
	if call.Method != "POST" || call.URL != "https://api.x.com/1.1/live_pipeline/update_subscriptions" {
		t.Errorf("call = %s %s", call.Method, call.URL)
	}
	if call.Header.Get("LivePipeline-Session") != "s1" || call.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		t.Errorf("headers = %v", call.Header)
	}
	if call.Body != "sub_topics=%2Ftweet_engagement%2F3%2C%2Ftweet_engagement%2F2&unsub_topics=%2Ftweet_engagement%2F1" {
		t.Errorf("body = %s", call.Body)
	}

	if _, err = s.UpdateSubscriptions(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	if body := fx.Last("live_pipeline/update_subscriptions").Body; body != "sub_topics=&unsub_topics=" {
		t.Errorf("empty update body = %s", body)
	}
}

func TestStreamDoerLiftsTimeout(t *testing.T) {
	c, err := twitg0.New()
	if err != nil {
		t.Fatal(err)
	}
	base, ok := core.From(c).Transport().(*http.Client)
	if !ok || base.Timeout == 0 {
		t.Skip("the default client no longer has an overall timeout")
	}
	stream, ok := core.From(c).StreamDoer().(*http.Client)
	if !ok || stream.Timeout != 0 {
		t.Fatalf("the stream would be cut after %v", stream.Timeout)
	}
	if stream.Transport != base.Transport || stream.CheckRedirect == nil || base.Timeout == 0 {
		t.Error("the stream client must share the transport and leave the default client alone")
	}

	c2, fx := fakex.NewClient(t)
	if core.From(c2).StreamDoer() != twitg0.Doer(fx) {
		t.Error("a custom Doer must be used as is")
	}
}

// streamRewrite sends the stream request to a local server over a real
// net/http transport, and everything else to a fakeX.
type streamRewrite struct {
	fx   *fakex.X
	host string
}

func (r *streamRewrite) Do(req *http.Request) (*http.Response, error) {
	if !strings.Contains(req.URL.Path, "live_pipeline/events") {
		return r.fx.Do(req)
	}
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host, req.Host = "http", r.host, ""
	return http.DefaultClient.Do(req)
}

// A read blocked in the real transport has to return when the session lets
// go of the connection, and the server has to see the connection go.
func TestStreamingRealTransport(t *testing.T) {
	gone := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, streamConfigLine+"\r\n"+streamTypingLine)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		gone <- struct{}{}
	}))
	defer srv.Close()
	c, err := twitg0.New(twitg0.WithHTTPClient(&streamRewrite{fx: fakex.New(t), host: srv.Listener.Addr().String()}))
	if err != nil {
		t.Fatal(err)
	}
	wait := func(what string) {
		t.Helper()
		select {
		case <-gone:
		case <-time.After(5 * time.Second):
			t.Fatalf("the server still holds the connection after %s", what)
		}
	}

	openCtx, openCancel := context.WithTimeout(context.Background(), 5*time.Second)
	s, err := Open(openCtx, c, TopicDMTyping("c"))
	openCancel()
	if err != nil {
		t.Fatal(err)
	}
	s.AutoReconnect = false

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	events, err := collectStream(ctx, s)
	if len(events) != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("events = %+v, err = %v", events, err)
	}
	wait("ctx was cancelled")

	// Events connects again; Close from another goroutine ends it quietly.
	time.AfterFunc(50*time.Millisecond, func() { s.Close() })
	events, err = collectStream(context.Background(), s)
	if err != nil || len(events) != 2 || events[0].Payload.Config == nil {
		t.Fatalf("events = %+v, err = %v", events, err)
	}
	wait("Close")
}
