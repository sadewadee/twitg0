package twitg0_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/tweets"
)

func TestErrorCodesNarrowTheKind(t *testing.T) {
	c, fx := fakex.NewClient(t, twitg0.WithRetry(twitg0.Retry{}))
	ctx := context.Background()

	for _, tc := range []struct {
		name   string
		status int
		code   int
		want   []error // every one must match
		not    []error // none may match
	}{
		{"automated", 403, 226, []error{twitg0.ErrAutomated, twitg0.ErrForbidden}, nil},
		{"protected", 403, 179, []error{twitg0.ErrProtected, twitg0.ErrForbidden}, nil},
		{"reply restricted", 403, 433, []error{twitg0.ErrReplyRestricted, twitg0.ErrForbidden}, nil},
		{"daily limit", 403, 185, []error{twitg0.ErrForbidden}, []error{twitg0.ErrActionLimit}}, // 403 is not a 429
		{"daily limit as 429", 429, 185, []error{twitg0.ErrActionLimit, twitg0.ErrTooManyRequests}, nil},
		{"rate limit", 429, 88, []error{twitg0.ErrTooManyRequests}, []error{twitg0.ErrActionLimit}},
		// A code never takes away the status's kind: 144 under a 404 stays
		// ErrNotFound rather than becoming ErrTweetUnavailable.
		{"no such tweet", 404, 144, []error{twitg0.ErrNotFound}, []error{twitg0.ErrTweetUnavailable}},
		{"unknown code", 403, 999, []error{twitg0.ErrForbidden}, []error{twitg0.ErrAutomated}},
	} {
		fx.OnStatus("POST https://x.com/i/api/graphql/", tc.status, `{"errors":[{"code":`+strconv.Itoa(tc.code)+`,"message":"m"}]}`)
		fx.On("user_state.json", `{"userState":"normal"}`)
		err := tweets.Favorite(ctx, c, "5")
		for _, w := range tc.want {
			if !errors.Is(err, w) {
				t.Errorf("%s: %v does not match %v", tc.name, err, w)
			}
		}
		for _, n := range tc.not {
			if errors.Is(err, n) {
				t.Errorf("%s: %v must not match %v", tc.name, err, n)
			}
		}
	}

}

func TestErrorHelpers(t *testing.T) {
	for _, tc := range []struct {
		err               error
		throttled, broken bool
	}{
		{twitg0.ErrTooManyRequests, true, false},
		{twitg0.ErrActionLimit, true, false},
		{twitg0.ErrAutomated, true, false},
		{twitg0.ErrUnauthorized, false, true},
		{twitg0.ErrInvalidSession, false, true},
		{twitg0.ErrAccountLocked, false, true},
		{twitg0.ErrAccountSuspended, false, true},
		{twitg0.ErrNotFound, false, false},
		{twitg0.ErrProtected, false, false},
		{nil, false, false},
	} {
		wrapped := error(nil)
		if tc.err != nil {
			wrapped = &twitg0.APIError{Kind: tc.err}
		}
		if got := twitg0.IsThrottled(wrapped); got != tc.throttled {
			t.Errorf("IsThrottled(%v) = %v", tc.err, got)
		}
		if got := twitg0.IsSessionProblem(wrapped); got != tc.broken {
			t.Errorf("IsSessionProblem(%v) = %v", tc.err, got)
		}
	}
}
