// Command twitg0 reads X (Twitter) from the command line: profiles,
// tweets, a user's timeline, search and Spaces (looking them up, and
// hosting one from an Ogg/Opus file). Without --cookies it runs as a
// guest, which X allows for public profiles and tweets; search needs the
// cookies of a logged-in browser session.
//
//	twitg0 user golang
//	twitg0 tweet https://x.com/jack/status/20
//	twitg0 timeline -n 5 golang
//	twitg0 --cookies cookies.json search -n 10 golang
//	twitg0 check
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/impersonate"
	"github.com/sadewadee/twitg0/search"
	"github.com/sadewadee/twitg0/timelines"
	"github.com/sadewadee/twitg0/tweets"
	"github.com/sadewadee/twitg0/users"
)

// version is set at release time with -ldflags "-X main.version=v1.2.3".
var version = ""

// errUsage marks a mistake on the command line; main exits 2 for it.
var errUsage = errors.New("usage")

const usage = `twitg0 reads X (Twitter) from the command line.

Usage:
  twitg0 [flags] user <screen_name>        show a profile
  twitg0 [flags] tweet <id or url>         show a tweet
  twitg0 [flags] timeline [-n N] <screen_name>
                                           a user's latest tweets
  twitg0 [flags] search [-n N] [-top] [-users] <query>
                                           search tweets or users (needs a logged-in session)
  twitg0 [flags] space get|search|stream|host|end ...
                                           X Spaces; run "twitg0 space" for details
  twitg0 [flags] check                     test which transport x.com lets through
  twitg0 [flags] serve [-addr A] [-token T]
                                           REST API with OpenAPI docs at /docs
  twitg0 [flags] account add|list|remove   manage saved accounts (--account NAME)
  twitg0 version

Flags:
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "twitg0:", err)
		os.Exit(1)
	}
}

type globals struct {
	cookies  string
	session  string
	accounts stringList
	proxy    string
	chrome   bool
	json     bool
	timeout  time.Duration

	retries       int
	rateLimitWait time.Duration
	delay         string
}

// run is main without the process: extra options are appended to the
// client's, which lets tests plug in a fake transport.
func run(ctx context.Context, args []string, out, errOut io.Writer, extra ...twitg0.Option) error {
	var g globals
	fs := flag.NewFlagSet("twitg0", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&g.cookies, "cookies", "", "cookie export of a logged-in session (JSON); guest mode without it")
	fs.StringVar(&g.session, "session", "", "session file (see account add); refreshed cookies are saved back to it")
	fs.Var(&g.accounts, "account", "saved account to use (see account add); serve takes several")
	fs.StringVar(&g.proxy, "proxy", "", "proxy URL, e.g. socks5://127.0.0.1:1080")
	fs.BoolVar(&g.chrome, "chrome", false, "send Chrome's TLS and HTTP/2 fingerprint (helps against Cloudflare 403s)")
	fs.BoolVar(&g.json, "json", false, "print the raw JSON X sent instead of a summary")
	fs.DurationVar(&g.timeout, "timeout", time.Minute, "give up after this long (per request with serve)")
	fs.IntVar(&g.retries, "retries", twitg0.DefaultRetry.Attempts, "repeat a read that hit a server error or a dropped connection this many times")
	fs.DurationVar(&g.rateLimitWait, "rate-limit-wait", 0, "wait up to this long for a rate limit to reset instead of failing")
	fs.StringVar(&g.delay, "delay", "", "random pause before every call, e.g. 1s-3s or 2s")
	fs.Usage = func() {
		fmt.Fprint(errOut, usage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return errUsage
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return errUsage
	}
	sources := 0
	for _, set := range []bool{g.cookies != "", g.session != "", len(g.accounts) > 0} {
		if set {
			sources++
		}
	}
	if sources > 1 {
		fmt.Fprintln(errOut, "twitg0: use one of --cookies, --session and --account")
		return errUsage
	}
	cmd, rest := fs.Arg(0), fs.Args()[1:]
	if len(g.accounts) > 1 && cmd != "serve" {
		fmt.Fprintln(errOut, "twitg0: several --account work only with serve")
		return errUsage
	}
	if cmd == "serve" {
		return runServe(ctx, g, rest, errOut, extra)
	}
	if cmd == "space" {
		return runSpace(ctx, g, rest, out, errOut, extra)
	}
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()

	switch cmd {
	case "version":
		fmt.Fprintln(out, "twitg0", currentVersion())
		return nil
	case "check":
		return check(ctx, out, g, extra)
	case "account":
		return cmdAccount(ctx, g, rest, out, errOut, extra)
	case "user", "tweet", "timeline", "search":
	default:
		fmt.Fprintf(errOut, "twitg0: unknown command %q\n\n", cmd)
		fs.Usage()
		return errUsage
	}

	// Check the whole command line before anything goes out.
	sub, err := parseSub(cmd, rest, errOut)
	if err != nil {
		return err
	}
	ls, err := loadClients(ctx, g, extra)
	if err != nil {
		return err
	}
	defer saveAll(ls, errOut)
	c := ls[0].client
	switch cmd {
	case "user":
		return cmdUser(ctx, c, sub, out, g)
	case "tweet":
		return cmdTweet(ctx, c, sub, out, g)
	case "timeline":
		return cmdTimeline(ctx, c, sub, out, g)
	default:
		return cmdSearch(ctx, c, sub, out, g)
	}
}

// subArgs is a parsed subcommand: its flags and the words after them.
type subArgs struct {
	args   []string
	n      int
	top    bool
	people bool
}

func parseSub(cmd string, in []string, errOut io.Writer) (subArgs, error) {
	var a subArgs
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(errOut)
	synopsis := map[string]string{
		"user":     "<screen_name>",
		"tweet":    "<id or url>",
		"timeline": "[-n N] <screen_name>",
		"search":   "[-n N] [-top] [-users] <query>",
	}[cmd]
	switch cmd {
	case "timeline":
		fs.IntVar(&a.n, "n", 20, "number of tweets")
	case "search":
		fs.IntVar(&a.n, "n", 20, "number of results")
		fs.BoolVar(&a.top, "top", false, "top tweets instead of the latest")
		fs.BoolVar(&a.people, "users", false, "search accounts instead of tweets")
	}
	fs.Usage = func() {
		fmt.Fprintf(errOut, "usage: twitg0 %s %s\n", cmd, synopsis)
		fs.PrintDefaults()
	}
	if err := fs.Parse(in); err != nil {
		return a, errUsage
	}
	if fs.NArg() == 0 || (a.n <= 0 && (cmd == "timeline" || cmd == "search")) {
		fs.Usage()
		return a, errUsage
	}
	a.args = fs.Args()
	return a, nil
}

// runServe starts the REST bridge; it runs until ctx ends (Ctrl-C).
func runServe(ctx context.Context, g globals, args []string, errOut io.Writer, extra []twitg0.Option) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(errOut)
	addr := fs.String("addr", "127.0.0.1:8080", "listen address; the default only accepts this machine")
	token := fs.String("token", os.Getenv("TWITG0_TOKEN"), "require \"Authorization: Bearer <token>\" on /v1 (default $TWITG0_TOKEN)")
	fs.Usage = func() {
		fmt.Fprintln(errOut, "usage: twitg0 [flags] serve [-addr A] [-token T]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		if err == nil {
			fs.Usage()
		}
		return errUsage
	}
	actx, cancel := context.WithTimeout(ctx, g.timeout)
	ls, err := loadClients(actx, g, extra)
	cancel()
	if err != nil {
		return err
	}
	defer saveAll(ls, errOut)
	pool := twitg0.NewPool()
	for _, l := range ls {
		pool.Add(l.name, l.client)
	}
	return serve(ctx, pool, *addr, *token, g.timeout, errOut)
}

func currentVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version // set by go install module@version
	}
	return "(devel)"
}

func options(g globals, chrome bool) ([]twitg0.Option, error) {
	opts := []twitg0.Option{twitg0.WithRetry(twitg0.Retry{
		Attempts: g.retries, Backoff: twitg0.DefaultRetry.Backoff, MaxRateLimitWait: g.rateLimitWait,
	})}
	if g.delay != "" {
		lo, hi, err := parseDelay(g.delay)
		if err != nil {
			return nil, err
		}
		opts = append(opts, twitg0.WithDelay(lo, hi))
	}
	transport, err := transportOptions(g, chrome)
	return append(opts, transport...), err
}

// parseDelay reads "2s" or "1s-3s".
func parseDelay(v string) (time.Duration, time.Duration, error) {
	a, b, isRange := strings.Cut(v, "-")
	lo, err := time.ParseDuration(strings.TrimSpace(a))
	if err != nil {
		return 0, 0, fmt.Errorf("--delay %q: %w", v, err)
	}
	hi := lo
	if isRange {
		if hi, err = time.ParseDuration(strings.TrimSpace(b)); err != nil {
			return 0, 0, fmt.Errorf("--delay %q: %w", v, err)
		}
	}
	if lo < 0 || hi < lo {
		return 0, 0, fmt.Errorf("--delay %q: want MIN-MAX with 0 <= MIN <= MAX", v)
	}
	return lo, hi, nil
}

func transportOptions(g globals, chrome bool) ([]twitg0.Option, error) {
	switch {
	case chrome:
		var iopts []impersonate.Option
		if g.proxy != "" {
			iopts = append(iopts, impersonate.WithProxy(g.proxy))
		}
		doer, err := impersonate.Chrome(iopts...)
		if err != nil {
			return nil, err
		}
		return []twitg0.Option{twitg0.WithHTTPClient(doer)}, nil
	case g.proxy != "":
		return []twitg0.Option{twitg0.WithProxy(g.proxy)}, nil
	}
	return nil, nil
}

func cmdUser(ctx context.Context, c *twitg0.Client, a subArgs, out io.Writer, g globals) error {
	u, err := users.GetByScreenName(ctx, c, strings.TrimPrefix(a.args[0], "@"))
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(out, u.Raw)
	}
	printUser(out, u)
	return nil
}

func cmdTweet(ctx context.Context, c *twitg0.Client, a subArgs, out io.Writer, g globals) error {
	ref := a.args[0]
	var t *tweets.Tweet
	var err error
	if strings.Contains(ref, "/status/") {
		t, err = tweets.GetByURL(ctx, c, ref)
	} else {
		t, err = tweets.GetByID(ctx, c, ref, "")
	}
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(out, t.Raw)
	}
	printTweet(out, t)
	return nil
}

func cmdTimeline(ctx context.Context, c *twitg0.Client, a subArgs, out io.Writer, g globals) error {
	n := a.n
	u, err := users.GetByScreenName(ctx, c, strings.TrimPrefix(a.args[0], "@"))
	if err != nil {
		return err
	}
	page, err := timelines.GetUserTweets(ctx, c, u.ID, timelines.TweetTypeTweets, n, "")
	if err != nil {
		return err
	}
	return printTweets(ctx, out, page, n, g)
}

func cmdSearch(ctx context.Context, c *twitg0.Client, a subArgs, out io.Writer, g globals) error {
	n, top, people := a.n, a.top, a.people
	if c.IsGuest() {
		return errors.New("search needs a logged-in session: pass --account, --session or --cookies")
	}
	query := strings.Join(a.args, " ")
	if people {
		page, err := search.Users(ctx, c, query, n, "")
		if err != nil {
			return err
		}
		var raw []any
		i := 0
		for u, err := range page.All(ctx) {
			if err != nil {
				return err
			}
			if i == n {
				break
			}
			if g.json {
				raw = append(raw, u.Raw)
			} else {
				printUser(out, u)
				fmt.Fprintln(out)
			}
			i++
		}
		if g.json {
			return printJSON(out, raw)
		}
		return nil
	}
	product := search.Latest
	if top {
		product = search.Top
	}
	page, err := search.Tweets(ctx, c, query, product, n, "")
	if err != nil {
		return err
	}
	return printTweets(ctx, out, page, n, g)
}

// printTweets prints up to n tweets, following pages as needed.
func printTweets(ctx context.Context, out io.Writer, page *twitg0.Result[*tweets.Tweet], n int, g globals) error {
	var raw []any
	i := 0
	for t, err := range page.All(ctx) {
		if err != nil {
			return err
		}
		if i == n {
			break
		}
		if g.json {
			raw = append(raw, t.Raw)
		} else {
			printTweet(out, t)
			fmt.Fprintln(out)
		}
		i++
	}
	if g.json {
		if raw == nil {
			raw = []any{}
		}
		return printJSON(out, raw)
	}
	if i == 0 {
		fmt.Fprintln(out, "no tweets")
	}
	return nil
}

func printUser(out io.Writer, u *users.User) {
	fmt.Fprintf(out, "@%s (%s)  id %s\n", u.ScreenName, u.Name, u.ID)
	joined := ""
	if t := u.CreatedAtTime(); !t.IsZero() {
		joined = "joined " + t.Format("2006-01-02") + "  "
	}
	fmt.Fprintf(out, "  %sfollowers %d  following %d  tweets %d\n", joined, u.FollowersCount, u.FollowingCount, u.StatusesCount)
	if u.Description != "" {
		fmt.Fprintln(out, "  "+strings.ReplaceAll(u.Description, "\n", "\n  "))
	}
}

func printTweet(out io.Writer, t *tweets.Tweet) {
	if rt := t.RetweetedTweet; rt != nil {
		if t.User != nil {
			fmt.Fprintf(out, "@%s retweeted\n", t.User.ScreenName)
		}
		t = rt
	}
	when := t.CreatedAt
	if ts := t.CreatedAtTime(); !ts.IsZero() {
		when = ts.UTC().Format("2006-01-02 15:04 UTC")
	}
	author := "?"
	if t.User != nil {
		author = t.User.ScreenName
	}
	fmt.Fprintf(out, "@%s  %s  %s\n", author, when, t.URL())
	fmt.Fprintln(out, t.FullText)
	views := ""
	if t.ViewCount != nil {
		views = fmt.Sprintf("  views %d", *t.ViewCount)
	}
	fmt.Fprintf(out, "  replies %d  retweets %d  likes %d%s\n", t.ReplyCount, t.RetweetCount, t.FavoriteCount, views)
}

func printJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// check runs the same guest calls through Go's own transport and through
// a Chrome-like one, and reports which X lets through.
func check(ctx context.Context, out io.Writer, g globals, extra []twitg0.Option) error {
	for _, chrome := range []bool{false, true} {
		name := "go default"
		if chrome {
			name = "chrome"
		}
		opts, err := options(g, chrome)
		if err != nil {
			return err
		}
		opts = append(opts, extra...)
		fmt.Fprintln(out, name)
		c, err := twitg0.NewGuest(opts...)
		if err != nil {
			return err
		}
		report(out, "activate guest token", c.Activate(ctx))
		u, err := users.GetByScreenName(ctx, c, "golang")
		report(out, "UserByScreenName", err)
		if u != nil {
			_, err = users.GetByID(ctx, c, u.ID)
			report(out, "UserByRestId", err)
			_, err = timelines.GetUserTweets(ctx, c, u.ID, timelines.TweetTypeTweets, 5, "")
			report(out, "UserTweets", err)
		}
		_, err = tweets.GetByID(ctx, c, "20", "")
		report(out, "TweetResultByRestId", err)
	}
	return nil
}

func report(out io.Writer, what string, err error) {
	switch {
	case err == nil:
		fmt.Fprintf(out, "  %-22s ok\n", what)
	case errors.Is(err, twitg0.ErrForbidden):
		fmt.Fprintf(out, "  %-22s 403 (blocked)\n", what)
	default:
		fmt.Fprintf(out, "  %-22s %.70v\n", what, err)
	}
}
