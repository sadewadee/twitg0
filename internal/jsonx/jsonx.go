package jsonx

import (
	"encoding/json"
	"sort"
	"strconv"
	"time"
)

// X's payloads are deep, irregular and change shape without notice, so the
// client walks them as generic JSON instead of binding structs. Numbers are
// decoded as json.Number so 64-bit ids survive. Decode (order.go)
// also remembers the order of each object's keys for FindAll.

// Dig walks nested maps (string keys) and slices (int keys). It returns nil
// as soon as a step is missing or of the wrong type.
func Dig(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			v = m[k]
		case int:
			s, ok := v.([]any)
			if !ok {
				return nil
			}
			if k < 0 {
				k += len(s)
			}
			if k < 0 || k >= len(s) {
				return nil
			}
			v = s[k]
		default:
			return nil
		}
	}
	return v
}

func Map(v any, path ...any) map[string]any {
	m, _ := Dig(v, path...).(map[string]any)
	return m
}

func Slice(v any, path ...any) []any {
	s, _ := Dig(v, path...).([]any)
	return s
}

// Str returns the string at path. Numbers are rendered, so an id that
// arrives as a JSON number still reads as its decimal string.
func Str(v any, path ...any) string {
	switch x := Dig(v, path...).(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	}
	return ""
}

// Int returns the integer at path; numeric strings are accepted because
// X sends counts both ways.
func Int(v any, path ...any) int64 {
	n, _ := LookupInt(v, path...)
	return n
}

func LookupInt(v any, path ...any) (int64, bool) {
	switch x := Dig(v, path...).(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n, true
		}
		if f, err := x.Float64(); err == nil {
			return int64(f), true
		}
	case float64:
		return int64(x), true
	case int:
		return int64(x), true
	case int64:
		return x, true
	case string:
		if n, err := strconv.ParseInt(x, 10, 64); err == nil {
			return n, true
		}
	}
	return 0, false
}

func Bool(v any, path ...any) bool {
	b, _ := Dig(v, path...).(bool)
	return b
}

func Has(v any, path ...any) bool { return Dig(v, path...) != nil }

func Strs(v any, path ...any) []string {
	s := Slice(v, path...)
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s))
	for i := range s {
		out = append(out, Str(s, i))
	}
	return out
}

// FirstNonEmpty is Python's `a or b` for strings.
func FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// FindAll collects every value stored under key anywhere in v, depth first
// in document order. With one set it stops at the first match. Document
// order holds for trees built by Decode; maps built in code are walked
// in sorted key order.
func FindAll(v any, key string, one bool) []any {
	var out []any
	var rec func(any) bool
	rec = func(v any) bool {
		switch x := v.(type) {
		case map[string]any:
			if val, ok := x[key]; ok {
				out = append(out, val)
				if one {
					return true
				}
			}
			for _, k := range OrderedKeys(x) {
				if rec(x[k]) {
					return true
				}
			}
		case []any:
			for _, e := range x {
				if rec(e) {
					return true
				}
			}
		}
		return false
	}
	rec(v)
	return out
}

// FindFirst returns the first value stored under key anywhere in v, or nil.
func FindFirst(v any, key string) any {
	if r := FindAll(v, key, true); len(r) > 0 {
		return r[0]
	}
	return nil
}

func FindFirstSlice(v any, key string) []any {
	s, _ := FindFirst(v, key).([]any)
	return s
}

func FindFirstMap(v any, key string) map[string]any {
	m, _ := FindFirst(v, key).(map[string]any)
	return m
}

// LastCursor is the cursor carried by the last timeline entry, or "".
func LastCursor(entries []any) string {
	if len(entries) == 0 {
		return ""
	}
	content := Map(entries, -1, "content")
	if v := Str(content, "value"); v != "" {
		return v
	}
	return Str(content, "itemContent", "value")
}

// CursorAt is the cursor of the entry at index (negative counts from the
// end), or "" when it is not there.
func CursorAt(entries []any, index int) string {
	return Str(entries, index, "content", "value")
}

// FatalErrors returns the errors that actually sank a GraphQL response.
// X answers with data and errors together when one nested field failed; only
// errors that left nothing usable (no data, or no `required` key anywhere in
// it) count. Pick a `required` key only the successful shape has.
func FatalErrors(resp any, required string) []any {
	m, ok := resp.(map[string]any)
	if !ok {
		return nil
	}
	errs := Slice(m, "errors")
	if len(errs) == 0 {
		return nil
	}
	out := make([]any, len(errs))
	for i, e := range errs {
		if em, ok := e.(map[string]any); ok {
			out[i] = em
		} else {
			out[i] = map[string]any{"message": Str(errs, i)}
		}
	}
	data := m["data"]
	if IsEmpty(data) {
		return out
	}
	if required != "" && len(FindAll(data, required, true)) == 0 {
		return out
	}
	return nil
}

func IsEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case map[string]any:
		return len(x) == 0
	case []any:
		return len(x) == 0
	case string:
		return x == ""
	case bool:
		return !x
	}
	return false
}

// Limited splits a page at count: the head to return now and the tail to
// keep for Next.
func Limited[T any](items []T, count int) (head, tail []T) {
	if count <= 0 || len(items) <= count {
		return items, nil
	}
	return items[:count], items[count:]
}

// FindEntryByType returns the first element whose "type" equals typ, e.g.
// the TimelineAddEntries instruction of a timeline.
func FindEntryByType(entries []any, typ string) map[string]any {
	for i := range entries {
		if Str(entries, i, "type") == typ {
			return Map(entries, i)
		}
	}
	return nil
}

// SortedKeys returns the keys of m in sorted order.
func SortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// twitterTime is the layout of v1.1-style timestamps, e.g.
// "Wed Oct 10 20:19:24 +0000 2018".
const twitterTime = "Mon Jan 02 15:04:05 -0700 2006"

// ParseTime parses a v1.1-style timestamp; the zero time on failure.
func ParseTime(s string) time.Time {
	t, _ := time.Parse(twitterTime, s)
	return t
}
