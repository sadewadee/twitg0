// Package transaction generates the x-client-transaction-id header x.com
// requires on its internal API.
//
// The id is derived from a per-session key embedded in the home page and an
// animation frame picked by indices that live in the web app's signer chunk.
// X rotates that bundle every few days and ties the key to the session that
// fetched it, so callers must Reset after swapping cookies.
package transaction

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

var (
	// ErrHandshake means the handshake could not be completed.
	ErrHandshake = errors.New("x-client-transaction-id handshake failed")
	// ErrInvalidSession means x.com served the logged-out page: the cookies
	// are missing, expired or rejected. It wraps ErrHandshake.
	ErrInvalidSession = fmt.Errorf("invalid session: %w", ErrHandshake)
	// ErrAccountLocked means x.com redirected to /account/access.
	ErrAccountLocked = errors.New("account locked or suspended")
)

const (
	domain           = "x.com"
	keyword          = "obfiowerehiring"
	additionalRandom = 3
	totalTime        = 4096
	epochOffset      = 1682924400
	headerName       = "x-client-transaction-id"
)

var (
	onDemandFileRe   = regexp.MustCompile(`,(\d+):["']ondemand\.s["']`)
	indicesRe        = regexp.MustCompile(`\[(\d+)\],\s*16`)
	xWebEntryRe      = regexp.MustCompile(`entryHref\s*=\s*["'](https://abs\.twimg\.com/[^"']+\.js)["']`)
	xWebEntryFallRe  = regexp.MustCompile(`https://abs\.twimg\.com/[^"'\s]*/entry-client-[\w-]+\.js`)
	xWebStaticImport = regexp.MustCompile(`(?:from|import)\s*["'](\.{1,2}/[\w./-]+\.js)["']`)
	xWebSignerImport = regexp.MustCompile("import\\([`\"'](\\.{1,2}/[\\w./-]+\\.js)[`\"']\\)\\.then\\(\\(?\\w+\\)?=>\\w+\\.default\\(\\)")
	frameIDRe        = regexp.MustCompile(`^loading-x-anim-\d+$`)
	migrationRe      = regexp.MustCompile(`(http(?:s)?://(?:www\.)?(twitter|x){1}\.com(/x)?/migrate([/?])?tok=[a-zA-Z0-9%\-_]+)+`)
	nonDigitRe       = regexp.MustCompile(`[^\d]+`)
	dotDashRe        = regexp.MustCompile(`[.-]`)
)

// Response is the minimal view of an HTTP response the handshake needs.
type Response struct {
	StatusCode int
	Body       []byte
}

// Fetcher performs a request on behalf of the handshake. It must send the
// client's cookies, so the page comes back logged in.
type Fetcher interface {
	Fetch(ctx context.Context, method, rawURL string, header http.Header, form url.Values, followRedirects bool) (*Response, error)
}

// entry script URL -> indices. The entry URL changes with every build, so
// this never goes stale, and it spares ~3 MB of chunk downloads per Reset.
var xWebCache sync.Map

type indices struct {
	row   int
	bytes []int
}

// ClientTransaction holds the handshake state. It is safe for concurrent use.
type ClientTransaction struct {
	// LoggedOut accepts the logged-out app as a key source. Only the guest
	// client wants that: for a logged-in client it means the cookies were
	// rejected, which must stay ErrInvalidSession.
	LoggedOut bool

	mu       sync.Mutex
	inited   bool
	keyBytes []byte
	animKey  string
}

// New returns an uninitialised ClientTransaction.
func New(loggedOut bool) *ClientTransaction {
	return &ClientTransaction{LoggedOut: loggedOut}
}

// Reset forgets the handshake so the next request performs it again.
func (ct *ClientTransaction) Reset() {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	ct.inited = false
	ct.keyBytes = nil
	ct.animKey = ""
}

// Inited reports whether a full handshake has completed.
func (ct *ClientTransaction) Inited() bool {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	return ct.inited
}

// apiOnlyHeaders never travel with a page fetch: with the bearer attached
// x.com answers 401 with an empty body instead of the app shell.
var apiOnlyHeaders = map[string]bool{
	"authorization":           true,
	"content-type":            true,
	"x-csrf-token":            true,
	"x-guest-token":           true,
	"x-act-as-user-id":        true,
	"x-client-transaction-id": true,
}

// PageHeaders returns a copy of h fit for fetching an HTML page.
func PageHeaders(h http.Header) http.Header {
	out := http.Header{}
	for k, v := range h {
		lk := strings.ToLower(k)
		if apiOnlyHeaders[lk] || strings.HasPrefix(lk, "x-twitter-") {
			continue
		}
		out[k] = append([]string(nil), v...)
	}
	return out
}

// Init performs the handshake unless it already completed. Concurrent
// callers share a single handshake.
func (ct *ClientTransaction) Init(ctx context.Context, f Fetcher, header http.Header) error {
	header = PageHeaders(header)
	ct.mu.Lock()
	defer ct.mu.Unlock()
	// Holding the lock across the network round trips serialises concurrent
	// handshakes (N requests -> one home page fetch) and makes Reset wait, so
	// keys from a previous session can never be published after it.
	if !ct.inited {
		page, err := FetchHomePage(ctx, f, header)
		if err != nil {
			return err
		}
		if err := checkHomePageStatus(page.resp); err != nil {
			return err
		}
		idx, err := ct.getIndices(ctx, f, header, page)
		if err != nil {
			return err
		}
		key, err := getKey(page.doc)
		if err != nil {
			return err
		}
		keyBytes, err := base64.StdEncoding.DecodeString(key)
		if err != nil {
			return fmt.Errorf("%w: undecodable site verification key: %v", ErrHandshake, err)
		}
		animKey, err := animationKey(keyBytes, page.doc, idx)
		if err != nil {
			return err
		}
		ct.keyBytes = keyBytes
		ct.animKey = animKey
		ct.inited = true
	}
	return nil
}

// Generate returns a transaction id for method and URL path.
func (ct *ClientTransaction) Generate(method, path string) (string, error) {
	ct.mu.Lock()
	keyBytes, animKey, ok := ct.keyBytes, ct.animKey, ct.inited
	ct.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("%w: handshake has not completed", ErrHandshake)
	}
	now := int64(math.Floor((float64(time.Now().UnixMilli()) - epochOffset*1000) / 1000))
	return generate(method, path, keyBytes, animKey, now, byte(rand.IntN(256))), nil
}

func generate(method, path string, keyBytes []byte, animKey string, now int64, random byte) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s!%s!%d%s%s", method, path, now, keyword, animKey)))
	arr := make([]byte, 0, len(keyBytes)+4+16+1)
	arr = append(arr, keyBytes...)
	for i := 0; i < 4; i++ {
		arr = append(arr, byte(now>>(i*8)))
	}
	arr = append(arr, sum[:16]...)
	arr = append(arr, additionalRandom)
	out := make([]byte, 0, len(arr)+1)
	out = append(out, random)
	for _, b := range arr {
		out = append(out, b^random)
	}
	return strings.TrimRight(base64.StdEncoding.EncodeToString(out), "=")
}

type homePage struct {
	resp *Response
	doc  *html.Node
	raw  string
}

// FetchHomePage fetches x.com, following the twitter.com -> x.com migration
// hop, and returns the parsed page.
func FetchHomePage(ctx context.Context, f Fetcher, header http.Header) (*homePage, error) {
	header = PageHeaders(header)
	resp, err := f.Fetch(ctx, http.MethodGet, "https://"+domain, header, nil, true)
	if err != nil {
		return nil, err
	}
	doc, err := html.Parse(bytes.NewReader(resp.Body))
	if err != nil {
		return nil, fmt.Errorf("%w: parse home page: %v", ErrHandshake, err)
	}
	var migration string
	if meta := findFirst(doc, func(n *html.Node) bool {
		return n.Data == "meta" && attr(n, "http-equiv") == "refresh"
	}); meta != nil {
		migration = migrationRe.FindString(renderNode(meta))
	}
	if migration == "" {
		migration = migrationRe.FindString(string(resp.Body))
	}
	if migration != "" {
		if resp, err = f.Fetch(ctx, http.MethodGet, migration, header, nil, false); err != nil {
			return nil, err
		}
		if doc, err = html.Parse(bytes.NewReader(resp.Body)); err != nil {
			return nil, fmt.Errorf("%w: parse migration page: %v", ErrHandshake, err)
		}
	}
	form := findFirst(doc, func(n *html.Node) bool {
		return n.Data == "form" && (attr(n, "name") == "f" || attr(n, "action") == "https://x.com/x/migrate")
	})
	if form != nil {
		action := attr(form, "action")
		if action == "" {
			action = "https://x.com/x/migrate"
		}
		method := strings.ToUpper(attr(form, "method"))
		if method == "" {
			method = http.MethodPost
		}
		data := url.Values{}
		walk(form, func(n *html.Node) {
			if n.Type == html.ElementNode && n.Data == "input" {
				data.Set(attr(n, "name"), attr(n, "value"))
			}
		})
		if resp, err = f.Fetch(ctx, method, action+"/?mx=2", header, data, false); err != nil {
			return nil, err
		}
		if doc, err = html.Parse(bytes.NewReader(resp.Body)); err != nil {
			return nil, fmt.Errorf("%w: parse migrated page: %v", ErrHandshake, err)
		}
	}
	return &homePage{resp: resp, doc: doc, raw: string(resp.Body)}, nil
}

// checkHomePageStatus rejects a refused fetch (error status, near-empty
// body) so it is not misreported as expired cookies.
func checkHomePageStatus(r *Response) error {
	if r.StatusCode < 400 || len(r.Body) >= 1024 || bytes.Contains(r.Body, []byte("/account/access")) {
		return nil
	}
	return fmt.Errorf("%w: x.com refused the home page fetch (HTTP %d, %d bytes); "+
		"this is not the logged-out page expired cookies get - check the proxy / network path",
		ErrHandshake, r.StatusCode, len(r.Body))
}

func (ct *ClientTransaction) getIndices(ctx context.Context, f Fetcher, header http.Header, page *homePage) (indices, error) {
	raw := page.raw
	m := onDemandFileRe.FindStringSubmatch(raw)
	if m == nil {
		entry := findXWebEntry(raw)
		if entry != "" && (ct.LoggedOut || !strings.Contains(entry, "entry-client-logged-out-")) {
			return getXWebIndices(ctx, f, header, entry)
		}
		if ct.LoggedOut {
			return indices{}, fmt.Errorf("%w: x.com served neither the webpack app nor a recognisable x-web entry script (page layout changed)", ErrHandshake)
		}
		if !strings.Contains(raw, "ondemand.s") {
			if strings.Contains(raw, "/account/access") {
				return indices{}, fmt.Errorf("%w: x.com redirected to /account/access; open https://%s/account/access in a browser to see whether it is locked or suspended", ErrAccountLocked, domain)
			}
			return indices{}, fmt.Errorf("%w: x.com returned the logged-out page shell (%d bytes) - the cookies are most likely missing, expired or rejected; refresh them", ErrInvalidSession, len(raw))
		}
		return indices{}, fmt.Errorf("%w: couldn't locate the ondemand.s chunk id (webpack chunk map layout changed)", ErrHandshake)
	}
	hashRe := regexp.MustCompile(`,` + m[1] + `:"([0-9a-f]+)"`)
	h := hashRe.FindStringSubmatch(raw)
	if h == nil {
		return indices{}, fmt.Errorf("%w: couldn't find the ondemand.s hash for chunk id %s", ErrHandshake, m[1])
	}
	u := "https://abs.twimg.com/responsive-web/client-web/ondemand.s." + h[1] + "a.js"
	resp, err := f.Fetch(ctx, http.MethodGet, u, header, nil, false)
	if err != nil {
		return indices{}, err
	}
	found := indicesOf(string(resp.Body))
	if len(found) < 2 {
		return indices{}, fmt.Errorf("%w: couldn't get KEY_BYTE indices", ErrHandshake)
	}
	return indices{found[0], found[1:]}, nil
}

func findXWebEntry(raw string) string {
	if m := xWebEntryRe.FindStringSubmatch(raw); m != nil {
		return m[1]
	}
	return xWebEntryFallRe.FindString(raw)
}

func indicesOf(text string) []int {
	var out []int
	for _, m := range indicesRe.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.Atoi(m[1])
		out = append(out, n)
	}
	return out
}

// getXWebIndices follows entry script -> chunk that sets the
// x-client-transaction-id header -> the signer it lazy-loads.
func getXWebIndices(ctx context.Context, f Fetcher, header http.Header, entryURL string) (indices, error) {
	if v, ok := xWebCache.Load(entryURL); ok {
		return v.(indices), nil
	}
	get := func(u string) (string, error) {
		r, err := f.Fetch(ctx, http.MethodGet, u, header, nil, false)
		if err != nil {
			return "", err
		}
		return string(r.Body), nil
	}
	entry, err := get(entryURL)
	if err != nil {
		return indices{}, err
	}
	base, _ := url.Parse(entryURL)
	chunks := []string{entryURL}
	seen := map[string]bool{}
	for _, m := range xWebStaticImport.FindAllStringSubmatch(entry, -1) {
		if seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		ref, _ := url.Parse(m[1])
		chunks = append(chunks, base.ResolveReference(ref).String())
	}
	for _, chunkURL := range chunks {
		text := entry
		if chunkURL != entryURL {
			if text, err = get(chunkURL); err != nil {
				return indices{}, err
			}
		}
		if !strings.Contains(text, headerName) {
			continue
		}
		chunkBase, _ := url.Parse(chunkURL)
		for _, m := range xWebSignerImport.FindAllStringSubmatch(text, -1) {
			ref, _ := url.Parse(m[1])
			signer, err := get(chunkBase.ResolveReference(ref).String())
			if err != nil {
				return indices{}, err
			}
			if found := indicesOf(signer); len(found) >= 2 {
				idx := indices{found[0], found[1:]}
				xWebCache.Store(entryURL, idx)
				return idx, nil
			}
		}
	}
	return indices{}, fmt.Errorf("%w: couldn't find the signer behind %s (x-web app layout changed)", ErrHandshake, entryURL)
}

func getKey(doc *html.Node) (string, error) {
	n := findFirst(doc, func(n *html.Node) bool { return attr(n, "name") == "twitter-site-verification" })
	if n == nil {
		return "", fmt.Errorf("%w: the twitter-site-verification meta tag is missing - x.com did not serve a logged-in page; refresh the cookies", ErrInvalidSession)
	}
	return attr(n, "content"), nil
}

func animationKey(keyBytes []byte, doc *html.Node, idx indices) (string, error) {
	if idx.row >= len(keyBytes) {
		return "", fmt.Errorf("%w: row index %d out of range", ErrHandshake, idx.row)
	}
	rowIndex := int(keyBytes[idx.row] % 16)
	frameTime := 1
	for _, i := range idx.bytes {
		if i >= len(keyBytes) {
			return "", fmt.Errorf("%w: key byte index %d out of range", ErrHandshake, i)
		}
		frameTime *= int(keyBytes[i] % 16)
	}
	frameTime = int(math.Floor(float64(frameTime)/10+0.5)) * 10

	arr, err := frames2D(keyBytes, doc)
	if err != nil {
		return "", err
	}
	if rowIndex >= len(arr) {
		return "", fmt.Errorf("%w: animation row %d out of range", ErrHandshake, rowIndex)
	}
	return animate(arr[rowIndex], float64(frameTime)/totalTime)
}

func frames2D(keyBytes []byte, doc *html.Node) ([][]int, error) {
	var frames []*html.Node
	walk(doc, func(n *html.Node) {
		if n.Type == html.ElementNode && frameIDRe.MatchString(attr(n, "id")) {
			frames = append(frames, n)
		}
	})
	if len(frames) == 0 || len(keyBytes) < 6 {
		return nil, fmt.Errorf("%w: loading animation frames not found in the page", ErrHandshake)
	}
	frame := frames[int(keyBytes[5]%4)%len(frames)]
	g := elementChildren(frame)
	if len(g) == 0 {
		return nil, fmt.Errorf("%w: animation frame has no children", ErrHandshake)
	}
	paths := elementChildren(g[0])
	if len(paths) < 2 {
		return nil, fmt.Errorf("%w: animation frame has no path", ErrHandshake)
	}
	d := attr(paths[1], "d")
	if len(d) < 9 {
		return nil, fmt.Errorf("%w: animation path too short", ErrHandshake)
	}
	var out [][]int
	for _, item := range strings.Split(d[9:], "C") {
		var row []int
		for _, s := range strings.Fields(nonDigitRe.ReplaceAllString(item, " ")) {
			n, _ := strconv.Atoi(s)
			row = append(row, n)
		}
		out = append(out, row)
	}
	return out, nil
}

func solve(value, min, max float64, rounding bool) float64 {
	r := value*(max-min)/255 + min
	if rounding {
		return math.Floor(r)
	}
	return round2(r)
}

func animate(frames []int, targetTime float64) (string, error) {
	if len(frames) < 11 {
		return "", fmt.Errorf("%w: animation row has %d values, want 11", ErrHandshake, len(frames))
	}
	fromColor := []float64{float64(frames[0]), float64(frames[1]), float64(frames[2]), 1}
	toColor := []float64{float64(frames[3]), float64(frames[4]), float64(frames[5]), 1}
	toRotation := []float64{solve(float64(frames[6]), 60, 360, true)}
	var curves cubic
	for i, v := range frames[7:] {
		curves = append(curves, solve(float64(v), isOdd(i), 1, false))
	}
	val := curves.value(targetTime)
	color := interpolate(fromColor, toColor, val)
	for i, c := range color {
		color[i] = math.Max(0, math.Min(255, c))
	}
	rotation := interpolate([]float64{0}, toRotation, val)
	matrix := rotationMatrix(rotation[0])

	var parts []string
	for _, c := range color[:3] {
		parts = append(parts, strconv.FormatInt(int64(math.RoundToEven(c)), 16))
	}
	for _, v := range matrix {
		r := round2(v)
		if r < 0 {
			r = -r
		}
		hx := floatToHex(r)
		switch {
		case strings.HasPrefix(hx, "."):
			parts = append(parts, strings.ToLower("0"+hx))
		case hx != "":
			parts = append(parts, hx)
		default:
			parts = append(parts, "0")
		}
	}
	parts = append(parts, "0", "0")
	return dotDashRe.ReplaceAllString(strings.Join(parts, ""), ""), nil
}

// --- tiny HTML helpers ---

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func walk(n *html.Node, fn func(*html.Node)) {
	fn(n)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, fn)
	}
}

func findFirst(n *html.Node, pred func(*html.Node) bool) *html.Node {
	if n.Type == html.ElementNode && pred(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if r := findFirst(c, pred); r != nil {
			return r
		}
	}
	return nil
}

func elementChildren(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			out = append(out, c)
		}
	}
	return out
}

func renderNode(n *html.Node) string {
	var b bytes.Buffer
	_ = html.Render(&b, n)
	return b.String()
}
