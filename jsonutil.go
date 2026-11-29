package twitg0

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// X's payloads are deep, irregular and change shape without notice, so the
// client walks them as generic JSON instead of binding structs. Numbers are
// decoded as json.Number so 64-bit ids survive.

func decodeJSON(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// dig walks nested maps (string keys) and slices (int keys). It returns nil
// as soon as a step is missing or of the wrong type.
func dig(v any, path ...any) any {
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

func getMap(v any, path ...any) map[string]any {
	m, _ := dig(v, path...).(map[string]any)
	return m
}

func getSlice(v any, path ...any) []any {
	s, _ := dig(v, path...).([]any)
	return s
}

// getStr returns the string at path. Numbers are rendered, so an id that
// arrives as a JSON number still reads as its decimal string.
func getStr(v any, path ...any) string {
	switch x := dig(v, path...).(type) {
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

// getInt returns the integer at path; numeric strings are accepted because
// X sends counts both ways.
func getInt(v any, path ...any) int64 {
	n, _ := lookupInt(v, path...)
	return n
}

func lookupInt(v any, path ...any) (int64, bool) {
	switch x := dig(v, path...).(type) {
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

func getBool(v any, path ...any) bool {
	b, _ := dig(v, path...).(bool)
	return b
}

func has(v any, path ...any) bool { return dig(v, path...) != nil }

func getStrSlice(v any, path ...any) []string {
	s := getSlice(v, path...)
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s))
	for i := range s {
		out = append(out, getStr(s, i))
	}
	return out
}

// firstNonEmpty is Python's `a or b` for strings.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// findAll collects every value stored under key anywhere in v, depth first
// in document order. With one set it stops at the first match.
//
// Go maps do not preserve JSON key order, so "first" among sibling keys is
// not the document's first. Callers only rely on it where the key is unique
// along the path, which is how the Python original was used too.
func findAll(v any, key string, one bool) []any {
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
			for _, k := range sortedKeys(x) {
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

// findFirst returns the first value stored under key anywhere in v, or nil.
func findFirst(v any, key string) any {
	if r := findAll(v, key, true); len(r) > 0 {
		return r[0]
	}
	return nil
}

func findFirstSlice(v any, key string) []any {
	s, _ := findFirst(v, key).([]any)
	return s
}

func findFirstMap(v any, key string) map[string]any {
	m, _ := findFirst(v, key).(map[string]any)
	return m
}

// lastCursor is the cursor carried by the last timeline entry, or "".
func lastCursor(entries []any) string {
	if len(entries) == 0 {
		return ""
	}
	content := getMap(entries, -1, "content")
	if v := getStr(content, "value"); v != "" {
		return v
	}
	return getStr(content, "itemContent", "value")
}

// cursorAt is the cursor of the entry at index (negative counts from the
// end), or "" when it is not there.
func cursorAt(entries []any, index int) string {
	return getStr(entries, index, "content", "value")
}

// fatalErrors returns the errors that actually sank a GraphQL response.
// X answers with data and errors together when one nested field failed; only
// errors that left nothing usable (no data, or no `required` key anywhere in
// it) count. Pick a `required` key only the successful shape has.
func fatalErrors(resp any, required string) []any {
	m, ok := resp.(map[string]any)
	if !ok {
		return nil
	}
	errs := getSlice(m, "errors")
	if len(errs) == 0 {
		return nil
	}
	out := make([]any, len(errs))
	for i, e := range errs {
		if em, ok := e.(map[string]any); ok {
			out[i] = em
		} else {
			out[i] = map[string]any{"message": getStr(errs, i)}
		}
	}
	data := m["data"]
	if isEmpty(data) {
		return out
	}
	if required != "" && len(findAll(data, required, true)) == 0 {
		return out
	}
	return nil
}

func isEmpty(v any) bool {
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

// limited splits a page at count: the head to return now and the tail to
// keep for Next.
func limited[T any](items []T, count int) (head, tail []T) {
	if count <= 0 || len(items) <= count {
		return items, nil
	}
	return items[:count], items[count:]
}

// findEntryByType returns the first element whose "type" equals typ, e.g.
// the TimelineAddEntries instruction of a timeline.
func findEntryByType(entries []any, typ string) map[string]any {
	for i := range entries {
		if getStr(entries, i, "type") == typ {
			return getMap(entries, i)
		}
	}
	return nil
}

// countOr applies a page-size default: Go has no default arguments, so a
// count <= 0 means "what twifork would send".
func countOr(count, def int) int {
	if count <= 0 {
		return def
	}
	return count
}
