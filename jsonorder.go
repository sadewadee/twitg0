package twitg0

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"sort"
	"sync"
	"unsafe"
	"weak"
)

// Go maps forget the order of their keys, and findAll has to walk sibling
// keys in the order X sent them: "the first tweet_results" must mean the
// first one in the document, not whichever a hash or an alphabet puts first.
//
// The tree stays plain map[string]any (it is exposed as Raw on every model),
// so the order lives beside it: decodeJSON records the key order of every
// object with two or more keys in keyOrders, keyed by a weak pointer to the
// map. The entry never keeps the map alive, a cleanup drops it once the map
// is collected, and a new map that later lands at the same address gets a
// different weak pointer, so it can never inherit a stale order.

var keyOrders = struct {
	sync.Mutex
	m map[weak.Pointer[byte]][]string
}{m: map[weak.Pointer[byte]][]string{}}

// mapHandle is the weak identity of m: a map value is a pointer to its
// runtime header, which is the start of a heap allocation for any map that
// escapes - and every decoded map does, into an interface.
func mapHandle(m map[string]any) (weak.Pointer[byte], *byte) {
	p := *(**byte)(unsafe.Pointer(&m))
	return weak.Make(p), p
}

func rememberOrder(m map[string]any, keys []string) {
	w, p := mapHandle(m)
	keyOrders.Lock()
	keyOrders.m[w] = keys
	keyOrders.Unlock()
	runtime.AddCleanup(p, forgetOrder, w)
}

func forgetOrder(w weak.Pointer[byte]) {
	keyOrders.Lock()
	delete(keyOrders.m, w)
	keyOrders.Unlock()
}

// orderedKeys returns m's keys in document order when decodeJSON built m,
// sorted otherwise. Keys added after decoding come last, sorted.
func orderedKeys(m map[string]any) []string {
	if len(m) < 2 {
		return sortedKeys(m)
	}
	w, _ := mapHandle(m)
	keyOrders.Lock()
	order := keyOrders.m[w]
	keyOrders.Unlock()
	if order == nil {
		return sortedKeys(m)
	}
	out := make([]string, 0, len(m))
	seen := make(map[string]bool, len(order))
	for _, k := range order {
		if _, ok := m[k]; ok {
			out = append(out, k)
			seen[k] = true
		}
	}
	if len(out) < len(m) {
		var extra []string
		for k := range m {
			if !seen[k] {
				extra = append(extra, k)
			}
		}
		sort.Strings(extra)
		out = append(out, extra...)
	}
	return out
}

// decodeJSON decodes one JSON value into map[string]any / []any / string /
// json.Number / bool / nil - the same tree encoding/json builds with
// UseNumber - and records the key order of every object.
func decodeJSON(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	return decodeValue(dec)
}

var errUnexpectedDelim = errors.New("twitg0: malformed JSON")

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			return decodeObject(dec)
		case '[':
			return decodeArray(dec)
		}
		return nil, errUnexpectedDelim
	default:
		return t, nil // string, json.Number, bool or nil
	}
}

func decodeObject(dec *json.Decoder) (any, error) {
	m := map[string]any{}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, ok := tok.(string)
		if !ok {
			return nil, errUnexpectedDelim
		}
		v, err := decodeValue(dec)
		if err != nil {
			return nil, err
		}
		if _, dup := m[k]; !dup {
			keys = append(keys, k)
		}
		m[k] = v // a repeated key keeps its first position and last value, as encoding/json does
	}
	if err := closing(dec, '}'); err != nil {
		return nil, err
	}
	if len(keys) >= 2 {
		rememberOrder(m, keys)
	}
	return m, nil
}

func decodeArray(dec *json.Decoder) (any, error) {
	s := []any{}
	for dec.More() {
		v, err := decodeValue(dec)
		if err != nil {
			return nil, err
		}
		s = append(s, v)
	}
	if err := closing(dec, ']'); err != nil {
		return nil, err
	}
	return s, nil
}

func closing(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	if err != nil {
		return err
	}
	if tok != want {
		return errUnexpectedDelim
	}
	return nil
}
