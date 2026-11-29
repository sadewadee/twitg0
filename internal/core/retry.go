package core

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"
)

// Retry says how API calls are repeated when they fail for a reason that
// may pass. The zero value never repeats a call.
type Retry struct {
	// Attempts is how many times a failed call may be repeated.
	Attempts int
	// Backoff is the wait before the first repeat of a server error or a
	// dropped connection; it doubles for each further repeat, with jitter,
	// up to maxBackoff.
	Backoff time.Duration
	// MaxRateLimitWait is the longest a call waits for X's rate-limit window
	// to reset before repeating a 429. With 0 a 429 is returned at once as
	// ErrTooManyRequests.
	MaxRateLimitWait time.Duration
}

// DefaultRetry repeats a read that hit a server error or a dropped
// connection twice, and does not wait out rate limits.
var DefaultRetry = Retry{Attempts: 2, Backoff: time.Second}

const maxBackoff = 30 * time.Second

// codeBadGuestToken is X's answer to an expired guest token.
const codeBadGuestToken = 239

// codeAccountLocked is X's answer for a locked account.
const codeAccountLocked = 326

// WithRetry sets how failed calls are repeated; see Retry.
func WithRetry(r Retry) Option {
	return func(s *Session) error {
		if r.Attempts < 0 || r.Backoff < 0 || r.MaxRateLimitWait < 0 {
			return errors.New("twitg0: Retry fields must not be negative")
		}
		s.retry = r
		return nil
	}
}

// WithDelay waits a random time between min and max before every API call,
// to keep an account's pace human. max below min is taken as min.
func WithDelay(lo, hi time.Duration) Option {
	return func(s *Session) error {
		if lo < 0 || hi < 0 {
			return errors.New("twitg0: delays must not be negative")
		}
		s.delayMin, s.delayMax = lo, max(lo, hi)
		return nil
	}
}

// Request sends an API call - see request for what one attempt does - and
// repeats it under the session's Retry policy:
//
//   - a 429 is repeated after X's rate-limit window resets, when that is
//     within MaxRateLimitWait (X did not process the call, so any method);
//   - a 5xx, a 408 or a dropped connection is repeated with backoff, for GET
//     only: a write may have gone through, and repeating it could post twice;
//   - an expired guest token is renewed once and the call repeated.
func (s *Session) Request(ctx context.Context, method, rawURL string, o *Call) (any, *Response, error) {
	if o == nil {
		o = &Call{}
	}
	reactivated, unlocked := false, false
	for attempt := 0; ; attempt++ {
		if err := s.pace(ctx); err != nil {
			return nil, nil, err
		}
		backup := s.Cookies()
		data, resp, err := s.request(ctx, method, rawURL, o)
		if err == nil || ctx.Err() != nil {
			return data, resp, err
		}
		var apiErr *APIError
		isAPI := errors.As(err, &apiErr)

		if isAPI && apiErr.Code == codeAccountLocked && !unlocked && !o.NoUnlock && s.unlocker() != nil {
			// A captcha solver is set: unlock the account, put the cookies
			// back as they were before the call, and make it again with a
			// fresh transaction id.
			unlocked = true
			if uerr := s.Unlock(ctx); uerr != nil {
				return data, resp, uerr
			}
			s.RestoreCookies(backup)
			attempt--
			continue
		}
		if s.guest && !reactivated && isAPI && apiErr.Code == codeBadGuestToken {
			reactivated = true
			if s.Activate(ctx) == nil {
				attempt-- // a renewal is not a retry
				continue
			}
			return data, resp, err
		}
		if attempt >= s.retry.Attempts {
			return data, resp, err
		}
		wait, ok := s.retryWait(method, err, apiErr, isAPI, attempt)
		if !ok {
			return data, resp, err
		}
		if serr := s.sleep(ctx, wait); serr != nil {
			return data, resp, err
		}
	}
}

// retryWait decides whether a failed attempt is repeated, and after how
// long.
func (s *Session) retryWait(method string, err error, apiErr *APIError, isAPI bool, attempt int) (time.Duration, bool) {
	switch {
	case isAPI && apiErr.Kind == ErrTooManyRequests:
		if s.retry.MaxRateLimitWait <= 0 {
			return 0, false
		}
		reset := apiErr.RateLimitReset()
		if reset == 0 {
			return 0, false
		}
		wait := time.Until(time.Unix(reset, 0)) + time.Second
		if wait > s.retry.MaxRateLimitWait {
			return 0, false
		}
		return max(wait, 0), true
	case method != "GET":
		return 0, false
	case isAPI && (apiErr.Kind == ErrServer || apiErr.Kind == ErrRequestTimeout):
	case !isAPI && !errors.Is(err, ErrClientTransaction):
		// The request never got an answer: a reset or refused connection.
	default:
		return 0, false
	}
	d := s.retry.Backoff << attempt
	if d <= 0 || d > maxBackoff {
		d = min(maxBackoff, max(d, 0))
	}
	// ±25% jitter so many clients do not retry in step.
	if d > 0 {
		d += time.Duration(rand.Int64N(int64(d)/2+1)) - d/4
	}
	return d, true
}

// pace waits the configured random delay before a call.
func (s *Session) pace(ctx context.Context) error {
	if s.delayMax <= 0 {
		return nil
	}
	d := s.delayMin
	if s.delayMax > s.delayMin {
		d += time.Duration(rand.Int64N(int64(s.delayMax - s.delayMin)))
	}
	return s.sleep(ctx, d)
}

// sleep waits d or until ctx ends.
func (s *Session) sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
