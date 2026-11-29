// Package twitg0 is an X (Twitter) client that talks to the same internal
// API the web app uses - no API key required.
//
// This package holds the Client: authentication, transport and the error
// and pagination types every call shares. The calls themselves live in one
// package per area - tweets, users, timelines, search, dm, lists and so on -
// and take the Client as their second argument:
//
//	client, _ := twitg0.New()
//	client.SetCookies(map[string]string{"auth_token": "...", "ct0": "..."})
//	page, err := search.Tweets(ctx, client, "golang", search.Latest, 20, "")
//
// Authenticate with cookies exported from a browser session; X has retired
// the password login flow for plain HTTP clients. NewGuest returns a client
// that needs no account and can read public profiles and tweets.
package twitg0
