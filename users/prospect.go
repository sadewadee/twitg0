package users

import (
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/sadewadee/twitg0/internal/jsonx"
)

// Profile details read from a user for prospecting and filtering. They
// read the user's own payload only; nothing here makes a request.

// Website is the profile link as the address it points to: X stores the
// link as a t.co short URL (User.URL) and the real address in its URL
// entities. It is URL itself when no entity expands it, "" when there is
// no link.
func (u *User) Website() string {
	for _, e := range u.URLs {
		if x := jsonx.Str(e, "expanded_url"); x != "" {
			return x
		}
	}
	return u.URL
}

// ExpandedDescriptionURLs are the links in the bio, expanded from their
// t.co form.
func (u *User) ExpandedDescriptionURLs() []string {
	out := []string{}
	for _, e := range u.DescriptionURLs {
		if x := jsonx.FirstNonEmpty(jsonx.Str(e, "expanded_url"), jsonx.Str(e, "url")); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// Emails are the email addresses written in the bio; see ExtractEmails.
func (u *User) Emails() []string { return ExtractEmails(u.Description) }

// BusinessAccount is X's business_account object of the user (it holds
// affiliates_count), or nil: personal accounts carry an empty one.
func (u *User) BusinessAccount() map[string]any {
	if b := jsonx.Map(u.Raw, "business_account"); len(b) > 0 {
		return b
	}
	return nil
}

// ProfessionalType is "Business" or "Creator" for accounts with a
// professional profile, "" otherwise.
func (u *User) ProfessionalType() string {
	return jsonx.Str(u.Raw, "professional", "professional_type")
}

// IsBusiness reports whether the account is a business rather than a
// person: verified as a business (the gold check), owning a business
// account (organisations with affiliates), or set up as a business
// professional profile.
func (u *User) IsBusiness() bool {
	return u.VerifiedType == "Business" || u.BusinessAccount() != nil || u.ProfessionalType() == "Business"
}

// HasDefaultAvatar reports whether the account still shows X's default
// profile picture.
func (u *User) HasDefaultAvatar() bool {
	return u.DefaultProfileImage || strings.Contains(u.ProfileImageURL, "default_profile_images/")
}

// AccountAge is how long the account has existed at now; 0 when the
// creation date is unknown.
func (u *User) AccountAge(now time.Time) time.Duration {
	created := u.CreatedAtTime()
	if created.IsZero() || now.Before(created) {
		return 0
	}
	return now.Sub(created)
}

// FollowRatio is followers / following. An account that follows nobody
// has an infinite ratio when it has followers and 0 when it has none.
func (u *User) FollowRatio() float64 {
	if u.FollowingCount == 0 {
		if u.FollowersCount == 0 {
			return 0
		}
		return math.Inf(1)
	}
	return float64(u.FollowersCount) / float64(u.FollowingCount)
}

// The separators of an address: "@" or a bracketed "at", "." or a
// bracketed "dot" - [at], (at), {at}, <at>, with or without spaces.
const (
	atSep  = `(?:@|\s*[\[({<]\s*at\s*[\])}>]\s*)`
	dotSep = `(?:\.|\s*[\[({<]\s*dot\s*[\])}>]\s*)`
)

var emailRe = regexp.MustCompile(`(?i)([a-z0-9][a-z0-9._%+-]*)` + atSep + `([a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:` + dotSep + `[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*)` + dotSep + `([a-z]{2,24})`)

var (
	bracketAt  = regexp.MustCompile(`(?i)\s*[\[({<]\s*at\s*[\])}>]\s*`)
	bracketDot = regexp.MustCompile(`(?i)\s*[\[({<]\s*dot\s*[\])}>]\s*`)
)

// ExtractEmails finds the email addresses in text, written plainly
// (name@example.com) or obfuscated with bracketed separators
// (name [at] example [dot] com, name(at)example(dot)com). It is
// conservative: an @handle mention has no local part and never matches,
// and neither does a bare "at" or "dot" without brackets. Addresses come
// back lower-cased, without duplicates, in the order they appear.
func ExtractEmails(text string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, m := range emailRe.FindAllStringSubmatchIndex(text, -1) {
		start, end := m[0], m[1]
		// The match must stand alone: not glued to more of a word on
		// either side (x.com/@handle, a longer TLD, an address in a URL
		// path).
		if start > 0 {
			if r := rune(text[start-1]); isWordByte(r) || r == '/' || r == '@' {
				continue
			}
		}
		if end < len(text) {
			r := rune(text[end])
			// A sentence's full stop or a dash may follow; more of a
			// word may not.
			if r == '.' || r == '-' {
				if end+1 < len(text) && isAlnum(rune(text[end+1])) {
					continue
				}
			} else if isWordByte(r) || r == '@' {
				continue
			}
		}
		addr := bracketDot.ReplaceAllString(bracketAt.ReplaceAllString(text[start:end], "@"), ".")
		addr = strings.ToLower(addr)
		if !seen[addr] {
			seen[addr] = true
			out = append(out, addr)
		}
	}
	return out
}

func isAlnum(r rune) bool {
	return r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

func isWordByte(r rune) bool {
	return r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '+' || r == '%')
}

// Filter keeps the accounts that meet every condition set; the zero
// Filter keeps everything.
type Filter struct {
	// MinFollowers and MaxFollowers bound the follower count; 0 leaves a
	// bound unset.
	MinFollowers, MaxFollowers int
	// MinAccountAge drops accounts younger than this (and those whose age
	// is unknown).
	MinAccountAge time.Duration
	// MinFollowRatio drops accounts whose followers / following is lower;
	// follow-farm bots score low.
	MinFollowRatio float64
	// HasBio, HasWebsite and HasEmail require a non-empty description, a
	// profile link, and an email address in the bio.
	HasBio, HasWebsite, HasEmail bool
	// ExcludeDefaultAvatar drops accounts with the default profile picture.
	ExcludeDefaultAvatar bool
	// ExcludeAutomated drops accounts carrying X's "Automated" label.
	ExcludeAutomated bool
	// BusinessOnly keeps business accounts only; see User.IsBusiness.
	BusinessOnly bool
	// Now is the time account ages are measured at; nil means time.Now.
	Now func() time.Time
}

// IsZero reports whether the filter sets no condition.
func (f Filter) IsZero() bool {
	return f.MinFollowers == 0 && f.MaxFollowers == 0 && f.MinAccountAge == 0 && f.MinFollowRatio == 0 &&
		!f.HasBio && !f.HasWebsite && !f.HasEmail && !f.ExcludeDefaultAvatar && !f.ExcludeAutomated && !f.BusinessOnly
}

// Match reports whether u meets every condition of the filter. A nil user
// never matches a filter that sets a condition.
func (f Filter) Match(u *User) bool {
	if u == nil {
		return f.IsZero()
	}
	switch {
	case f.MinFollowers > 0 && u.FollowersCount < f.MinFollowers,
		f.MaxFollowers > 0 && u.FollowersCount > f.MaxFollowers,
		f.MinFollowRatio > 0 && u.FollowRatio() < f.MinFollowRatio,
		f.HasBio && strings.TrimSpace(u.Description) == "",
		f.HasWebsite && u.Website() == "",
		f.HasEmail && len(u.Emails()) == 0,
		f.ExcludeDefaultAvatar && u.HasDefaultAvatar(),
		f.ExcludeAutomated && u.IsAutomated,
		f.BusinessOnly && !u.IsBusiness():
		return false
	}
	if f.MinAccountAge > 0 {
		now := time.Now
		if f.Now != nil {
			now = f.Now
		}
		if u.AccountAge(now()) < f.MinAccountAge {
			return false
		}
	}
	return true
}
