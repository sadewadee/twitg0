package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/users"
)

// stringList is a flag that can be given several times.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

var accountName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// accountsDir is where `twitg0 account` keeps sessions: $TWITG0_HOME, or
// twitg0 under the user's config directory, then accounts/.
func accountsDir() (string, error) {
	home := os.Getenv("TWITG0_HOME")
	if home == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("no config directory for accounts (set TWITG0_HOME): %w", err)
		}
		home = filepath.Join(dir, "twitg0")
	}
	return filepath.Join(home, "accounts"), nil
}

func accountPath(name string) (string, error) {
	if !accountName.MatchString(name) {
		return "", fmt.Errorf("account name %q: use letters, digits, '.', '_' and '-'", name)
	}
	dir, err := accountsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".json"), nil
}

// loaded is a client and, when it came from a session file, where to save
// it back: X refreshes cookies as it goes.
type loaded struct {
	name     string
	client   *twitg0.Client
	savePath string
}

// loadClients builds the clients the global flags ask for: a --session
// file, one or more --account names, a --cookies export, or a guest.
func loadClients(ctx context.Context, g globals, extra []twitg0.Option) ([]loaded, error) {
	opts, err := options(g, g.chrome)
	if err != nil {
		return nil, err
	}
	opts = append(opts, extra...)
	fromFile := func(name, path string, isAccount bool) (loaded, error) {
		c, err := twitg0.LoadSession(path, opts...)
		if errors.Is(err, os.ErrNotExist) && isAccount {
			err = fmt.Errorf("no account %q (add it with: twitg0 account add %s cookies.json)", name, name)
		}
		if err != nil {
			return loaded{}, err
		}
		l := loaded{name: name, client: c}
		if name != "cookies" {
			l.savePath = path // a session or account file; a cookie export stays as it is
		}
		return l, nil
	}
	switch {
	case g.session != "":
		l, err := fromFile("session", g.session, false)
		return []loaded{l}, err
	case len(g.accounts) > 0:
		var out []loaded
		for _, name := range g.accounts {
			path, err := accountPath(name)
			if err != nil {
				return nil, err
			}
			l, err := fromFile(name, path, true)
			if err != nil {
				return nil, err
			}
			out = append(out, l)
		}
		return out, nil
	case g.cookies != "":
		l, err := fromFile("cookies", g.cookies, false)
		return []loaded{l}, err
	}
	c, err := twitg0.NewGuest(opts...)
	if err != nil {
		return nil, err
	}
	if err := c.Activate(ctx); err != nil {
		return nil, fmt.Errorf("guest activation: %w", err)
	}
	return []loaded{{name: "guest", client: c}}, nil
}

// saveAll writes refreshed sessions back; a failure is reported, not fatal.
func saveAll(ls []loaded, errOut io.Writer) {
	for _, l := range ls {
		if l.savePath == "" {
			continue
		}
		if err := l.client.SaveSession(l.savePath); err != nil {
			fmt.Fprintf(errOut, "twitg0: saving %s: %v\n", l.name, err)
		}
	}
}

const accountUsage = `usage:
  twitg0 [flags] account add <name> <cookies.json>   import a cookie export as a named account
  twitg0 account list                                  list saved accounts
  twitg0 account remove <name>                         delete a saved account

Saved accounts are used with --account <name>; serve takes several.
They live in $TWITG0_HOME/accounts (default: twitg0/accounts under the
user config directory), readable by the owner only.
`

func cmdAccount(ctx context.Context, g globals, args []string, out, errOut io.Writer, extra []twitg0.Option) error {
	if len(args) == 0 {
		fmt.Fprint(errOut, accountUsage)
		return errUsage
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("account add", flag.ContinueOnError)
		fs.SetOutput(errOut)
		noCheck := fs.Bool("no-check", false, "save without asking X whether the cookies work")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 2 {
			fmt.Fprint(errOut, accountUsage)
			return errUsage
		}
		name, src := fs.Arg(0), fs.Arg(1)
		path, err := accountPath(name)
		if err != nil {
			return err
		}
		opts, err := options(g, g.chrome)
		if err != nil {
			return err
		}
		c, err := twitg0.LoadSession(src, append(opts, extra...)...)
		if err != nil {
			return err
		}
		if !*noCheck {
			me, err := users.Me(ctx, c)
			if err != nil {
				return fmt.Errorf("the cookies do not work (%w); export them again, or pass -no-check", err)
			}
			fmt.Fprintf(out, "account %s is @%s\n", name, me.ScreenName)
		}
		if err := c.SaveSession(path); err != nil {
			return err
		}
		fmt.Fprintf(out, "saved %s\n", path)
		return nil
	case "list":
		dir, err := accountsDir()
		if err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) || (err == nil && len(entries) == 0) {
			fmt.Fprintln(out, "no saved accounts (add one with: twitg0 account add <name> cookies.json)")
			return nil
		}
		if err != nil {
			return err
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tUSER ID\tSAVED")
		for _, e := range entries {
			name, ok := strings.CutSuffix(e.Name(), ".json")
			if !ok || e.IsDir() {
				continue
			}
			id, saved := "?", "?"
			if st, err := readState(filepath.Join(dir, e.Name())); err == nil && st.UserID != "" {
				id = st.UserID
			}
			if info, err := e.Info(); err == nil {
				saved = info.ModTime().Format(time.DateTime)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\n", name, id, saved)
		}
		return tw.Flush()
	case "remove":
		if len(args) != 2 {
			fmt.Fprint(errOut, accountUsage)
			return errUsage
		}
		path, err := accountPath(args[1])
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("no account %q", args[1])
			}
			return err
		}
		fmt.Fprintf(out, "removed %s\n", args[1])
		return nil
	}
	fmt.Fprint(errOut, accountUsage)
	return errUsage
}

func readState(path string) (twitg0.SessionState, error) {
	c, err := twitg0.LoadSession(path, twitg0.WithHTTPClient(noNetwork{}))
	if err != nil {
		return twitg0.SessionState{}, err
	}
	return c.SessionState(), nil
}

// noNetwork is a transport for clients that only read a file.
type noNetwork struct{}

func (noNetwork) Do(*http.Request) (*http.Response, error) {
	return nil, errors.New("twitg0: no network here")
}
