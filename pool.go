package twitg0

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrPoolExhausted: no account in a Pool could take the call - every one is
// paused or out of service. The error also wraps the last account's
// failure, so IsThrottled and IsSessionProblem still answer for it.
var ErrPoolExhausted = errors.New("twitg0: no account in the pool is available")

// DefaultCooldown is how long a Pool rests an account that X throttled
// without saying when the limit lifts.
const DefaultCooldown = 15 * time.Minute

// Pool spreads calls over several accounts. Do hands each call to the next
// account in turn; when X throttles one (IsThrottled) it rests until the
// limit lifts and the call moves on to the next, and an account whose
// session broke (IsSessionProblem) is taken out of service.
//
// Use a Pool for reads that any account can make. A write belongs to one
// account: make it with that account's Client, not through Do.
//
//	pool := twitg0.NewPool()
//	pool.Add("main", mainClient)
//	pool.Add("backup", backupClient)
//	err := pool.Do(ctx, func(c *twitg0.Client) error {
//	    page, err = search.Tweets(ctx, c, "golang", search.Latest, 20, "")
//	    return err
//	})
//
// A Pool is safe for concurrent use.
type Pool struct {
	// Cooldown is the rest after a throttle that carried no reset time;
	// DefaultCooldown when zero.
	Cooldown time.Duration

	mu       sync.Mutex
	accounts []*poolAccount
	next     int
	now      func() time.Time // for tests
}

type poolAccount struct {
	name        string
	client      *Client
	pausedUntil time.Time
	err         error // why the account was paused or taken out of service
	broken      bool
}

// PoolAccount describes one account of a Pool; see Pool.Accounts.
type PoolAccount struct {
	Name   string
	Client *Client
	// PausedUntil is when a throttled account comes back; zero when it is
	// available.
	PausedUntil time.Time
	// OutOfService is set once the account's session broke; it stays out
	// until Restore.
	OutOfService bool
	// Err is the failure that paused the account or took it out of service.
	Err error
}

// NewPool returns an empty Pool.
func NewPool() *Pool { return &Pool{now: time.Now} }

// Add puts an account in the pool under a name used in Accounts and errors.
func (p *Pool) Add(name string, c *Client) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.accounts = append(p.accounts, &poolAccount{name: name, client: c})
}

// Restore puts a paused or out-of-service account back in rotation, e.g.
// after its cookies were exported again.
func (p *Pool) Restore(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range p.accounts {
		if a.name == name {
			a.pausedUntil, a.broken, a.err = time.Time{}, false, nil
		}
	}
}

// Accounts reports every account and its state.
func (p *Pool) Accounts() []PoolAccount {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock()
	out := make([]PoolAccount, len(p.accounts))
	for i, a := range p.accounts {
		out[i] = PoolAccount{Name: a.name, Client: a.client, OutOfService: a.broken, Err: a.err}
		if a.pausedUntil.After(now) {
			out[i].PausedUntil = a.pausedUntil
		}
	}
	return out
}

// Do runs f with the next available account. When f fails because X
// throttled that account or its session broke, the account is set aside
// and f runs again with the next one; any other error is returned as is.
// When no account is left Do returns an error matching ErrPoolExhausted.
func (p *Pool) Do(ctx context.Context, f func(c *Client) error) error {
	var lastErr error
	tried := map[*poolAccount]bool{}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		a := p.pick(tried)
		if a == nil {
			if lastErr == nil {
				lastErr = p.unavailable()
			}
			return fmt.Errorf("%w: %w", ErrPoolExhausted, lastErr)
		}
		tried[a] = true
		err := f(a.client)
		switch {
		case err == nil:
			return nil
		case IsSessionProblem(err):
			p.setAside(a, err, true)
		case IsThrottled(err):
			p.setAside(a, err, false)
		default:
			return err
		}
		lastErr = fmt.Errorf("account %s: %w", a.name, err)
	}
}

// pick returns the next available account not tried yet, round robin.
func (p *Pool) pick(tried map[*poolAccount]bool) *poolAccount {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock()
	for i := range p.accounts {
		a := p.accounts[(p.next+i)%len(p.accounts)]
		if a.broken || tried[a] || a.pausedUntil.After(now) {
			continue
		}
		p.next = (p.next + i + 1) % len(p.accounts)
		return a
	}
	return nil
}

func (p *Pool) setAside(a *poolAccount, err error, broken bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a.err = err
	if broken {
		a.broken = true
		return
	}
	until := p.clock().Add(p.cooldown())
	var apiErr *APIError
	if errors.As(err, &apiErr) && !errors.Is(err, ErrActionLimit) && !errors.Is(err, ErrAutomated) {
		if reset := apiErr.RateLimitReset(); reset > 0 {
			until = time.Unix(reset, 0)
		}
	}
	a.pausedUntil = until
}

// unavailable explains an empty rotation when no call was even tried.
func (p *Pool) unavailable() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.accounts) == 0 {
		return errors.New("the pool has no accounts")
	}
	var soonest time.Time
	for _, a := range p.accounts {
		if !a.broken && (soonest.IsZero() || a.pausedUntil.Before(soonest)) {
			soonest = a.pausedUntil
		}
	}
	if soonest.IsZero() {
		return fmt.Errorf("every account is out of service: %w", ErrUnauthorized)
	}
	return fmt.Errorf("every account is resting; the first is back at %s: %w", soonest.Format(time.RFC3339), ErrTooManyRequests)
}

func (p *Pool) clock() time.Time {
	if p.now == nil {
		return time.Now()
	}
	return p.now()
}

func (p *Pool) cooldown() time.Duration {
	if p.Cooldown > 0 {
		return p.Cooldown
	}
	return DefaultCooldown
}
