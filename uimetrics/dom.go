package uimetrics

import (
	"errors"

	"github.com/dop251/goja"
)

// dom is the fake document the ui_metrics script runs against: just enough
// of the DOM for the script to build, link and remove a few elements. It
// mirrors twifork's MockDocument / MockElement, quirks included, because
// the script's result depends on what these calls answer:
//
//   - elements live in one flat list in creation order; `children` filters
//     that list by parentNode, so it is ordered by creation, not by append;
//   - removing an element drops it from the list but leaves its parentNode
//     (and its children's) untouched;
//   - appendChild, removeChild, remove and setAttribute return undefined,
//     and a fresh element's parentNode is undefined, not null.
type dom struct {
	vm *goja.Runtime
	// elements holds every element created and not yet removed.
	elements []*goja.Object
}

// newDocument returns the `document` global. Like the original it starts
// out holding a single <body> element.
func newDocument(vm *goja.Runtime) *goja.Object {
	d := &dom{vm: vm}
	doc := vm.NewObject()
	d.method(doc, "createElement", func(call goja.FunctionCall) goja.Value {
		return d.createElement(call.Argument(0))
	})
	d.method(doc, "getElementsByTagName", func(call goja.FunctionCall) goja.Value {
		tag := call.Argument(0)
		return d.list(func(e *goja.Object) bool { return e.Get("tagName").StrictEquals(tag) })
	})
	d.createElement(vm.ToValue("body"))
	return doc
}

func (d *dom) createElement(tag goja.Value) *goja.Object {
	el := d.vm.NewObject()
	// Plain data properties: the script may read and overwrite them, and
	// set any other property it likes (innerText, id, ...).
	_ = el.Set("tagName", tag)
	_ = el.Set("parentNode", goja.Undefined())

	d.method(el, "appendChild", func(call goja.FunctionCall) goja.Value {
		_ = d.element(call.Argument(0)).Set("parentNode", el)
		return goja.Undefined()
	})
	d.method(el, "remove", func(goja.FunctionCall) goja.Value {
		d.remove(el)
		return goja.Undefined()
	})
	d.method(el, "removeChild", func(call goja.FunctionCall) goja.Value {
		d.remove(d.element(call.Argument(0)))
		return goja.Undefined()
	})
	d.method(el, "setAttribute", func(goja.FunctionCall) goja.Value {
		return goja.Undefined()
	})

	isChild := func(e *goja.Object) bool { return e.Get("parentNode").SameAs(el) }
	d.getter(el, "children", func() goja.Value { return d.list(isChild) })
	d.getter(el, "lastElementChild", func() goja.Value {
		for i := len(d.elements) - 1; i >= 0; i-- {
			if isChild(d.elements[i]) {
				return d.elements[i]
			}
		}
		return goja.Undefined()
	})

	d.elements = append(d.elements, el)
	return el
}

// remove drops el from the document. Removing an element that is not in it
// throws, as it does in the original (list.remove on a missing item).
func (d *dom) remove(el *goja.Object) {
	for i, e := range d.elements {
		if e == el {
			d.elements = append(d.elements[:i], d.elements[i+1:]...)
			return
		}
	}
	panic(d.vm.NewGoError(errors.New("remove: the element is not in the document")))
}

// list returns the elements keep accepts as a new JavaScript array: a
// snapshot, not a live collection.
func (d *dom) list(keep func(*goja.Object) bool) goja.Value {
	var out []any
	for _, e := range d.elements {
		if keep(e) {
			out = append(out, e)
		}
	}
	return d.vm.NewArray(out...)
}

// element asserts that a script-supplied argument is an object.
func (d *dom) element(v goja.Value) *goja.Object {
	o, ok := v.(*goja.Object)
	if !ok {
		panic(d.vm.NewTypeError("argument is not an element"))
	}
	return o
}

// method and getter define non-enumerable members, so that an element that
// ends up inside the script's result shows its data only.
func (d *dom) method(o *goja.Object, name string, fn func(goja.FunctionCall) goja.Value) {
	_ = o.DefineDataProperty(name, d.vm.ToValue(fn), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
}

func (d *dom) getter(o *goja.Object, name string, get func() goja.Value) {
	fn := d.vm.ToValue(func(goja.FunctionCall) goja.Value { return get() })
	_ = o.DefineAccessorProperty(name, fn, nil, goja.FLAG_FALSE, goja.FLAG_FALSE)
}
