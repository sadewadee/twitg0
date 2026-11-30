package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/spaces"
	"github.com/sadewadee/twitg0/spaces/voice"
)

const spaceUsage = `usage:
  twitg0 space get <id or url>             a Space: title, state, host, listeners
  twitg0 space search [-n N] [-upcoming | -top] <query>
                                           live (or upcoming / top) Spaces
  twitg0 space stream <id or url>          the HLS URL, for ffplay / ffmpeg
  twitg0 space host -audio FILE.ogg [-title T] [-end-after D] [-controls C] [-interface NAME]
                                           host a Space and play an Ogg/Opus file into it;
                                           it ends with the file, -end-after or Ctrl-C
  twitg0 space host -schedule TIME [-title T] [-controls C]
                                           schedule a Space for later
  twitg0 space end <id or url>             end a Space this account hosts

Audio is Ogg/Opus at 48 kHz; convert anything else with
  ffmpeg -i input.mp3 -c:a libopus -b:a 64k -ar 48000 -ac 2 -frame_duration 20 out.ogg
`

// spaceArgs is a parsed `space` command line.
type spaceArgs struct {
	sub      string
	ref      string // id or URL
	query    string
	n        int
	filter   spaces.SpaceSearchFilter
	title    string
	audio    string
	endAfter time.Duration
	schedule time.Time
	controls spaces.SpaceConversationControls
	iface    string
}

var spaceControls = map[string]spaces.SpaceConversationControls{
	"everyone": spaces.SpaceSpeakersEveryone,
	"followed": spaces.SpaceSpeakersFollowed,
	"approval": spaces.SpaceSpeakersByApproval,
}

// parseSpace checks the whole `space` command line, the audio file
// included, before anything goes out.
func parseSpace(in []string, now time.Time, errOut io.Writer) (spaceArgs, error) {
	bad := func(format string, args ...any) (spaceArgs, error) {
		if format != "" {
			fmt.Fprintf(errOut, "twitg0 space: "+format+"\n\n", args...)
		}
		fmt.Fprint(errOut, spaceUsage)
		return spaceArgs{}, errUsage
	}
	if len(in) == 0 {
		return bad("")
	}
	a := spaceArgs{sub: in[0], n: 20, controls: spaces.SpaceSpeakersEveryone}
	fs := flag.NewFlagSet("space "+a.sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var upcoming, top bool
	var controls, schedule string
	switch a.sub {
	case "get", "stream", "end":
	case "search":
		fs.IntVar(&a.n, "n", 20, "")
		fs.BoolVar(&upcoming, "upcoming", false, "")
		fs.BoolVar(&top, "top", false, "")
	case "host":
		fs.StringVar(&a.title, "title", "", "")
		fs.StringVar(&a.audio, "audio", "", "")
		fs.DurationVar(&a.endAfter, "end-after", 0, "")
		fs.StringVar(&schedule, "schedule", "", "")
		fs.StringVar(&controls, "controls", "everyone", "")
		fs.StringVar(&a.iface, "interface", "", "")
	default:
		return bad("unknown subcommand %q", a.sub)
	}
	if err := fs.Parse(in[1:]); err != nil {
		return bad("%v", err)
	}
	words := fs.Args()
	switch a.sub {
	case "get", "stream", "end":
		if len(words) != 1 {
			return bad("%s takes one Space id or URL", a.sub)
		}
		a.ref = words[0]
	case "search":
		if len(words) == 0 || a.n <= 0 || (upcoming && top) {
			return bad("search takes a query, a positive -n, and at most one of -upcoming and -top")
		}
		a.query = strings.Join(words, " ")
		switch {
		case upcoming:
			a.filter = spaces.SpaceSearchUpcoming
		case top:
			a.filter = spaces.SpaceSearchTop
		default:
			a.filter = spaces.SpaceSearchLive
		}
	case "host":
		if len(words) != 0 {
			return bad("host takes flags only")
		}
		c, ok := spaceControls[controls]
		if !ok {
			return bad("-controls must be everyone, followed or approval")
		}
		a.controls = c
		if a.endAfter < 0 {
			return bad("-end-after must not be negative")
		}
		switch {
		case schedule != "" && a.audio != "":
			return bad("-schedule creates a Space for later; it takes no -audio")
		case schedule != "":
			t, err := parseWhen(schedule)
			if err != nil {
				return bad("-schedule: %v", err)
			}
			if !t.After(now) {
				return bad("-schedule must be in the future")
			}
			a.schedule = t
		case a.audio == "":
			return bad("host needs -audio FILE.ogg (or -schedule TIME)")
		default:
			if err := checkOggOpus(a.audio); err != nil {
				return bad("-audio %s: %v", a.audio, err)
			}
		}
		if a.title == "" {
			a.title = "Space"
		}
	}
	return a, nil
}

// parseWhen reads RFC 3339 or "2006-01-02 15:04" in local time.
func parseWhen(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
	if err != nil {
		return time.Time{}, errors.New(`want RFC 3339 (2025-01-02T15:04:05Z) or "2025-01-02 15:04"`)
	}
	return t, nil
}

// checkOggOpus reads the first audio packet of a file.
func checkOggOpus(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, err := range voice.ReadOggOpus(f) {
		return err
	}
	return errors.New("no audio in the file")
}

// spaceURL is the x.com address of a Space.
func spaceURL(id string) string { return "https://x.com/i/spaces/" + id }

// hostSpace is voice.Host; tests replace it, since it negotiates WebRTC.
var hostSpace = func(ctx context.Context, sp *spaces.Spaces, created *spaces.CreatedSpace, o voice.HostOptions) (interface{ Close(context.Context) error }, error) {
	return voice.Host(ctx, sp, created, o)
}

// runSpace runs a `space` subcommand. Its context has no overall timeout:
// hosting runs until the audio ends; every request is bounded by
// --timeout instead.
func runSpace(ctx context.Context, g globals, rest []string, out, errOut io.Writer, extra []twitg0.Option) error {
	a, err := parseSpace(rest, time.Now(), errOut)
	if err != nil {
		return err
	}
	ls, err := loadClients(ctx, g, extra)
	if err != nil {
		return err
	}
	defer saveAll(ls, errOut)
	c := ls[0].client
	sp := spaces.New(c)
	step, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()

	switch a.sub {
	case "get":
		space, err := getSpace(step, sp, a.ref)
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(out, space.Raw)
		}
		printSpace(out, space)
		return nil
	case "search":
		if c.IsGuest() {
			return errors.New("space search needs a logged-in session: pass --account, --session or --cookies")
		}
		found, err := sp.Search(step, a.query, &spaces.SearchOptions{Filter: a.filter})
		if err != nil {
			return err
		}
		if len(found) > a.n {
			found = found[:a.n]
		}
		if g.json {
			raw := []any{}
			for _, s := range found {
				raw = append(raw, s.Raw)
			}
			return printJSON(out, raw)
		}
		if len(found) == 0 {
			fmt.Fprintln(out, "no spaces")
		}
		for _, s := range found {
			printSpace(out, s)
			fmt.Fprintln(out)
		}
		return nil
	case "stream":
		space, err := getSpace(step, sp, a.ref)
		if err != nil {
			return err
		}
		u, err := sp.StreamURL(step, space)
		if err != nil {
			return err
		}
		if u == "" {
			return fmt.Errorf("space %s has no stream (state %s)", space.ID, space.State)
		}
		fmt.Fprintln(out, u)
		return nil
	case "end":
		if err := needsLogin(c, "space end"); err != nil {
			return err
		}
		if err := sp.EndSpace(step, a.ref); err != nil {
			return err
		}
		fmt.Fprintln(out, "ended")
		return nil
	default:
		if err := needsLogin(c, "space host"); err != nil {
			return err
		}
		return hostAudio(ctx, g, sp, a, out, errOut)
	}
}

func needsLogin(c *twitg0.Client, what string) error {
	if c.IsGuest() {
		return fmt.Errorf("%s needs a logged-in session: pass --account, --session or --cookies", what)
	}
	return nil
}

func getSpace(ctx context.Context, sp *spaces.Spaces, ref string) (*spaces.Space, error) {
	space, err := sp.GetSpace(ctx, ref)
	if err == nil && space.ID == "" {
		err = fmt.Errorf("%w: no such space: %s", twitg0.ErrNotFound, ref)
	}
	return space, err
}

// hostAudio creates a Space and plays a file into it, or schedules one.
func hostAudio(ctx context.Context, g globals, sp *spaces.Spaces, a spaceArgs, out, errOut io.Writer) error {
	step, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	created, err := sp.CreateSpace(step, a.title, a.controls, &spaces.CreateSpaceOptions{ScheduledStart: a.schedule})
	if err != nil {
		return err
	}
	if !a.schedule.IsZero() {
		fmt.Fprintf(out, "scheduled for %s: %s\n", a.schedule.Local().Format("2006-01-02 15:04 MST"), spaceURL(created.BroadcastID))
		return nil
	}

	// From here on the Space exists: whatever happens, end it.
	end := func() error {
		endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), g.timeout)
		defer cancel()
		return sp.EndSpace(endCtx, created.BroadcastID)
	}

	f, err := os.Open(a.audio)
	if err != nil {
		return errors.Join(err, end())
	}
	defer f.Close()
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "twitg0")
	if err != nil {
		return errors.Join(err, end())
	}
	var se *webrtc.SettingEngine
	if a.iface != "" {
		se = voice.DefaultSettingEngine()
		se.SetInterfaceFilter(func(name string) bool { return name == a.iface })
	}
	sess, err := hostSpace(step, sp, created, voice.HostOptions{AudioTrack: track, SettingEngine: se})
	if err != nil {
		return errors.Join(err, end())
	}
	fmt.Fprintln(out, "live:", spaceURL(created.BroadcastID))

	play := ctx
	if a.endAfter > 0 {
		var stop context.CancelFunc
		play, stop = context.WithTimeout(ctx, a.endAfter)
		defer stop()
	}
	err = voice.PlayOgg(play, track, f)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		err = nil // Ctrl-C or -end-after: a normal way to stop
	}
	endErr := end()
	closeCtx, cancelClose := context.WithTimeout(context.WithoutCancel(ctx), g.timeout)
	defer cancelClose()
	sess.Close(closeCtx)
	if endErr == nil {
		fmt.Fprintln(out, "ended")
	} else {
		fmt.Fprintf(errOut, "twitg0: ending the Space failed: %v; end it with `twitg0 space end %s`\n", endErr, created.BroadcastID)
	}
	return errors.Join(err, endErr)
}

func printSpace(out io.Writer, s *spaces.Space) {
	fmt.Fprintf(out, "%s  [%s]  %s\n", s.Title, s.State, spaceURL(s.ID))
	var parts []string
	if s.HostUserID != "" {
		parts = append(parts, "host id "+s.HostUserID)
	}
	if n, ok := jsonx.LookupInt(s.Participants, "total"); ok {
		parts = append(parts, fmt.Sprintf("listeners %d", n))
	}
	if len(s.SpeakerIDs) > 0 {
		parts = append(parts, fmt.Sprintf("speakers %d", len(s.SpeakerIDs)))
	}
	for _, t := range []struct {
		label string
		ms    int64
	}{{"started", s.StartedAt}, {"scheduled", s.ScheduledStart}} {
		if t.ms > 0 {
			parts = append(parts, t.label+" "+time.UnixMilli(t.ms).UTC().Format("2006-01-02 15:04 UTC"))
		}
	}
	if len(parts) > 0 {
		fmt.Fprintln(out, "  "+strings.Join(parts, "  "))
	}
}

// spaceJSON is the REST shape of a Space; openapi.yaml describes it.
type spaceJSON struct {
	ID                   string         `json:"id"`
	URL                  string         `json:"url"`
	Title                string         `json:"title"`
	State                string         `json:"state"`
	HostUserID           string         `json:"host_user_id,omitempty"`
	SpeakerIDs           []string       `json:"speaker_ids"`
	ParticipantCount     *int64         `json:"participant_count,omitempty"`
	CreatedAt            *time.Time     `json:"created_at,omitempty"`
	StartedAt            *time.Time     `json:"started_at,omitempty"`
	ScheduledStart       *time.Time     `json:"scheduled_start,omitempty"`
	IsAvailableForReplay bool           `json:"is_available_for_replay"`
	Raw                  map[string]any `json:"raw,omitempty"`
}

func msTime(ms int64) *time.Time {
	if ms <= 0 {
		return nil
	}
	return timePtr(time.UnixMilli(ms))
}

func toSpace(s *spaces.Space, raw bool) *spaceJSON {
	out := &spaceJSON{
		ID: s.ID, URL: spaceURL(s.ID), Title: s.Title, State: string(s.State), HostUserID: s.HostUserID,
		SpeakerIDs: append([]string{}, s.SpeakerIDs...),
		CreatedAt:  msTime(s.CreatedAt), StartedAt: msTime(s.StartedAt), ScheduledStart: msTime(s.ScheduledStart),
		IsAvailableForReplay: s.IsAvailableForReplay,
	}
	if n, ok := jsonx.LookupInt(s.Participants, "total"); ok {
		out.ParticipantCount = &n
	}
	if raw {
		out.Raw = s.Raw
	}
	return out
}
