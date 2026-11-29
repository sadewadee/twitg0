// Package uimetrics evaluates the ui_metrics script X serves at
// /i/js_inst?c_name=ui_metrics. X expects its result back during login and
// while unlocking an account.
//
// The script is obfuscated JavaScript that pokes at the DOM, so this package
// links a JavaScript engine (goja). It is separate from twitg0 for that
// reason: only programs that log in or unlock pay for it.
//
//	client, _ := twitg0.New(twitg0.WithUIMetrics(uimetrics.Solve))
package uimetrics

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/dop251/goja"
)

// ErrNoFunction is returned when the input does not contain the function
// the ui_metrics script is built around - most often because X answered
// with something other than the script.
var ErrNoFunction = errors.New("uimetrics: no function pattern found in ui_metrics input")

var (
	// The script is `(function () { function NAME() {...}; ... })();` with
	// the whole inner function on one line; only that function is run.
	functionRe = regexp.MustCompile(`function [a-zA-Z]+\(\) (\{.+\})`)
	// twifork rewrites this one comparison to === because Js2Py compares
	// wrapped host objects wrongly under ==. goja does not need it, but the
	// script evaluated here should be the script twifork evaluates.
	equalRe = regexp.MustCompile(`(![a-zA-Z]{5}\|\|[a-zA-Z]{5})==([a-zA-Z]{5})`)
)

// solveTimeout bounds a script that never returns; the real one finishes in
// milliseconds.
const solveTimeout = 30 * time.Second

// maxDepth bounds the result walk so a self-referencing object cannot
// recurse forever.
const maxDepth = 64

// Solve runs the ui_metrics script against a minimal fake DOM and returns
// the value X expects in the `ui_metrics` form field / the
// js_instrumentation response. Cancelling ctx interrupts the script.
//
// The result is formatted the way twifork formats it (Python's repr of the
// returned object with double quotes: keys sorted, ", " and ": "
// separators), not as compact JSON.
func Solve(ctx context.Context, script string) (string, error) {
	m := functionRe.FindStringSubmatch(script)
	if m == nil {
		return "", ErrNoFunction
	}
	body := equalRe.ReplaceAllString(m[1], "${1}===${2}")

	vm := goja.New()
	if err := vm.Set("document", newDocument(vm)); err != nil {
		return "", fmt.Errorf("uimetrics: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, solveTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { vm.Interrupt(ctx.Err()) })
	defer stop()

	if _, err := vm.RunString("function main()" + body); err != nil {
		return "", fmt.Errorf("uimetrics: %w", err)
	}
	main, ok := goja.AssertFunction(vm.Get("main"))
	if !ok {
		return "", ErrNoFunction
	}
	result, err := main(goja.Undefined())
	if err != nil {
		return "", fmt.Errorf("uimetrics: %w", err)
	}

	var out string
	// Reading properties can run script code again (getters), hence Try.
	if ex := vm.Try(func() { out, err = format(result) }); ex != nil {
		return "", fmt.Errorf("uimetrics: %w", ex)
	}
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(out, "'", `"`), nil
}

// format renders v like Python's str() of the value Js2Py hands back: a
// bare string stays as it is, everything else is its repr.
func format(v goja.Value) (string, error) {
	if _, isObject := v.(*goja.Object); !isObject {
		if s, ok := v.Export().(string); ok {
			return s, nil
		}
	}
	var b strings.Builder
	if err := writeRepr(&b, v, 0); err != nil {
		return "", err
	}
	return b.String(), nil
}

func writeRepr(b *strings.Builder, v goja.Value, depth int) error {
	if depth > maxDepth {
		return errors.New("uimetrics: result is nested too deeply")
	}
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		b.WriteString("None")
		return nil
	}
	if o, ok := v.(*goja.Object); ok {
		return writeObject(b, o, depth)
	}
	switch x := v.Export().(type) {
	case bool:
		if x {
			b.WriteString("True")
		} else {
			b.WriteString("False")
		}
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case float64:
		b.WriteString(reprNumber(x))
	case string:
		writeString(b, x)
	default:
		writeString(b, v.String())
	}
	return nil
}

func writeObject(b *strings.Builder, o *goja.Object, depth int) error {
	switch o.ClassName() {
	case "Function":
		writeString(b, o.String())
		return nil
	case "Array":
		b.WriteByte('[')
		n := int(o.Get("length").ToInteger())
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteString(", ")
			}
			if err := writeRepr(b, o.Get(strconv.Itoa(i)), depth+1); err != nil {
				return err
			}
		}
		b.WriteByte(']')
		return nil
	}
	// Js2Py converts an object to a dict with its keys sorted, whatever
	// order the script created them in.
	keys := o.Keys()
	sort.Strings(keys)
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		writeString(b, k)
		b.WriteString(": ")
		if err := writeRepr(b, o.Get(k), depth+1); err != nil {
			return err
		}
	}
	b.WriteByte('}')
	return nil
}

// reprNumber is Python's repr of a JavaScript number as Js2Py converts it:
// integral values of any size become ints, the rest floats.
func reprNumber(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	case f == math.Trunc(f):
		i, _ := big.NewFloat(f).Int(nil)
		return i.String()
	}
	// Non-integral from here on, so always below 2^53: Python switches to
	// exponent notation only for small magnitudes.
	if math.Abs(f) < 1e-4 {
		return strconv.FormatFloat(f, 'e', -1, 64)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// writeString is Python's repr of a str.
func writeString(b *strings.Builder, s string) {
	quote := '\''
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		quote = '"'
	}
	b.WriteRune(quote)
	for _, r := range s {
		switch {
		case r == quote || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f || (r > 0x7f && !unicode.IsPrint(r)):
			switch {
			case r <= 0xff:
				fmt.Fprintf(b, `\x%02x`, r)
			case r <= 0xffff:
				fmt.Fprintf(b, `\u%04x`, r)
			default:
				fmt.Fprintf(b, `\U%08x`, r)
			}
		default:
			b.WriteRune(r)
		}
	}
	b.WriteRune(quote)
}
