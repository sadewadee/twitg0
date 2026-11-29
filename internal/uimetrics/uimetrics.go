// Package uimetrics solves the ui_metrics instrumentation script X serves
// to its login and account-unlock pages.
package uimetrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"github.com/dop251/goja"
	"github.com/sadewadee/twitg0/internal/core"
)

var (
	uiFunctionPattern = regexp.MustCompile(`function [a-zA-Z]+\(\) ({.+})`)
	uiEqualPattern    = regexp.MustCompile(`(![a-zA-Z]{5}\|\|[a-zA-Z]{5})==([a-zA-Z]{5})`)
)

// Timeout bounds the instrumentation script: it is X's code, run in a
// sandbox with no I/O, and must not spin forever.
var Timeout = 5 * time.Second

// Solve runs the body of the ui_metrics script X serves for the
// LoginJsInstrumentationSubtask and returns its result as JSON, the answer
// that subtask expects. The script only measures a document, so it runs
// against a minimal mock DOM with nothing reachable outside it.
func Solve(script string) (string, error) {
	m := uiFunctionPattern.FindStringSubmatch(script)
	if m == nil {
		return "", errors.New("uimetrics: no function found in the ui_metrics script")
	}
	// Kept from the reference, where the interpreter compared objects
	// loosely; strict equality is what the script means either way.
	body := uiEqualPattern.ReplaceAllString(m[1], "$1===$2")

	vm := goja.New()
	timer := time.AfterFunc(Timeout, func() { vm.Interrupt("ui_metrics script took too long") })
	defer timer.Stop()
	if err := vm.Set("document", newMockDocument(vm)); err != nil {
		return "", err
	}
	if _, err := vm.RunString("function main()" + body); err != nil {
		return "", fmt.Errorf("uimetrics: ui_metrics script: %w", err)
	}
	main, ok := goja.AssertFunction(vm.Get("main"))
	if !ok {
		return "", errors.New("uimetrics: ui_metrics script defines no main")
	}
	v, err := main(goja.Undefined())
	if err != nil {
		return "", fmt.Errorf("uimetrics: ui_metrics script: %w", err)
	}
	b, err := json.Marshal(v.Export())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// mockElement and mockDocument are the DOM the instrumentation script
// touches: creating, nesting, finding and removing elements.
type mockElement struct {
	TagName    string
	ParentNode *mockElement
	doc        *mockDocument
	attrs      map[string]string
}

type mockDocument struct {
	seq  []*mockElement
	vm   *goja.Runtime
	objs map[*mockElement]*goja.Object
}

func newMockDocument(vm *goja.Runtime) *goja.Object {
	d := &mockDocument{vm: vm, objs: map[*mockElement]*goja.Object{}}
	d.create("body")
	return d.object()
}

func (d *mockDocument) create(tag string) *mockElement {
	e := &mockElement{TagName: tag, doc: d, attrs: map[string]string{}}
	d.seq = append(d.seq, e)
	return e
}

func (d *mockDocument) filter(keep func(*mockElement) bool) []any {
	out := []any{}
	for _, e := range d.seq {
		if keep(e) {
			out = append(out, d.element(e))
		}
	}
	return out
}

func (d *mockDocument) object() *goja.Object {
	o := d.vm.NewObject()
	o.Set("createElement", func(tag string) *goja.Object { return d.element(d.create(tag)) })
	o.Set("getElementsByTagName", func(tag string) []any {
		return d.filter(func(e *mockElement) bool { return e.TagName == tag })
	})
	return o
}

// element wraps e as a JS object. The same element always maps to the same
// object, so the script's === comparisons see one identity.
func (d *mockDocument) element(e *mockElement) *goja.Object {
	if o, ok := d.objs[e]; ok {
		return o
	}
	o := d.vm.NewObject()
	d.objs[e] = o
	o.Set("__el", e)
	o.Set("tagName", e.TagName)
	unwrap := func(v goja.Value) *mockElement {
		if obj, ok := v.(*goja.Object); ok {
			if el, ok := obj.Get("__el").Export().(*mockElement); ok {
				return el
			}
		}
		return nil
	}
	o.Set("appendChild", func(child goja.Value) {
		if c := unwrap(child); c != nil {
			c.ParentNode = e
		}
	})
	o.Set("remove", func() { d.remove(e) })
	o.Set("removeChild", func(child goja.Value) {
		if c := unwrap(child); c != nil {
			d.remove(c)
		}
	})
	o.Set("setAttribute", func(name, value string) { e.attrs[name] = value })
	o.DefineAccessorProperty("children", d.vm.ToValue(func() []any {
		return d.filter(func(x *mockElement) bool { return x.ParentNode == e })
	}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
	o.DefineAccessorProperty("lastElementChild", d.vm.ToValue(func() goja.Value {
		kids := d.filter(func(x *mockElement) bool { return x.ParentNode == e })
		if len(kids) == 0 {
			return goja.Null()
		}
		return d.vm.ToValue(kids[len(kids)-1])
	}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
	o.DefineAccessorProperty("parentNode", d.vm.ToValue(func() goja.Value {
		if e.ParentNode == nil {
			return goja.Null()
		}
		return d.element(e.ParentNode)
	}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
	return o
}

func (d *mockDocument) remove(e *mockElement) {
	for i, x := range d.seq {
		if x == e {
			d.seq = append(d.seq[:i], d.seq[i+1:]...)
			return
		}
	}
}

// Fetch downloads the instrumentation script; the web client still loads
// it from twitter.com.
func Fetch(ctx context.Context, s *core.Session) (string, error) {
	resp, err := s.Send(ctx, http.MethodGet, "https://twitter.com/i/js_inst?c_name=ui_metrics", http.Header{}, nil, true)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", &core.APIError{Kind: core.StatusKind(resp.StatusCode), StatusCode: resp.StatusCode,
			Message: "ui_metrics script: " + core.Truncate(string(resp.Body), 200)}
	}
	return string(resp.Body), nil
}

// FetchAndSolve is Fetch then Solve.
func FetchAndSolve(ctx context.Context, s *core.Session) (string, error) {
	script, err := Fetch(ctx, s)
	if err != nil {
		return "", err
	}
	return Solve(script)
}
