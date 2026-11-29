// Package login drives X's onboarding login flow: user identifier,
// password, the email or SMS code (LoginAcid) and TOTP two-factor
// challenges, with the JavaScript instrumentation step solved in a
// sandboxed JS engine.
//
// X no longer serves this flow to plain HTTP clients: it answers code 366,
// "flow name LoginFlow is currently not accessible", and its replacement
// needs a token produced by obfuscated in-page JavaScript. Login therefore
// ends in twitg0.ErrLoginRetired today; it is kept, complete, for the day
// the flow comes back or for deployments where it still answers. Log in
// with cookies instead (twitg0.Client.SetCookies / LoadCookies).
//
// The package lives apart from the client because the JavaScript engine is
// a dependency nothing else needs.
package login
