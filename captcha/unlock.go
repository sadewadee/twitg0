package captcha

import (
	"context"
	"net/url"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/core"
)

// Use makes solver c's captcha solver: Client.Unlock runs Unlock with it,
// and a call answered "account locked" unlocks the account and is made
// again. A nil solver removes it.
func Use(c *twitg0.Client, solver Solver) {
	s := core.From(c)
	if solver == nil {
		s.SetUnlocker(nil)
		return
	}
	s.SetUnlocker(func(ctx context.Context) error { return Unlock(ctx, c, solver) })
}

// Unlock unlocks c's account: it clears the page's preliminary steps,
// solves the captcha with solver (up to its MaxAttempts) and submits the
// answer. It succeeds when X sends the browser back home.
func Unlock(ctx context.Context, c *twitg0.Client, solver Solver) error {
	if solver == nil {
		return twitg0.ErrNoCaptchaSolver
	}
	s := core.From(c)

	_, page, err := GetUnlockHTML(ctx, c)
	if err != nil {
		return err
	}
	if page.DeleteButton {
		if _, page, err = ConfirmUnlock(ctx, c, page.AuthenticityToken, page.AssignmentToken, "", true); err != nil {
			return err
		}
	}
	if page.StartButton || page.FinishButton {
		if _, page, err = ConfirmUnlock(ctx, c, page.AuthenticityToken, page.AssignmentToken, "", true); err != nil {
			return err
		}
	}

	backup := s.Cookies()
	for attempt := 0; attempt < solver.MaxAttempts(); attempt++ {
		if page.AuthenticityToken == "" {
			if _, page, err = GetUnlockHTML(ctx, c); err != nil {
				return err
			}
		}
		result, err := solver.SolveFunCaptcha(ctx, page.Blob, s.Proxy(), s.UserAgent())
		if err != nil {
			return err
		}
		if result.ErrorID == 1 || result.Token == "" {
			// errorId 1 asks for another try; a failed task has no token.
			continue
		}

		s.RestoreCookies(backup)
		resp, next, err := ConfirmUnlock(ctx, c, page.AuthenticityToken, page.AssignmentToken, result.Token, false)
		if err != nil {
			return err
		}
		page = next
		if page.FinishButton {
			if resp, page, err = ConfirmUnlock(ctx, c, page.AuthenticityToken, page.AssignmentToken, "", true); err != nil {
				return err
			}
		}
		if resp != nil {
			if u, err := url.Parse(resp.Header.Get("Location")); err == nil && (u.Path == "/" || u.Path == "/home") {
				return nil
			}
		}
	}
	return &twitg0.APIError{Kind: twitg0.ErrTwitter, Message: "Could not unlock the account."}
}
