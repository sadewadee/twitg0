package uimetrics

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dop251/goja"
)

// wrap puts a function body into the shape X serves: an IIFE whose first
// line holds the whole function.
func wrap(body string) string {
	return "(function () {\n    function abCde() {" + body + "};\n" +
		"    var q=document.getElementsByName('ui_metrics');\n})();"
}

// The expected values in testdata were produced by twifork's own
// solve_ui_metrics (Js2Py) on the same inputs.

func TestSolveXShapedScript(t *testing.T) {
	script, err := os.ReadFile("testdata/ui_metrics.js")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Solve(context.Background(), string(script))
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"rf": {"00b9ae5a9b2f1f4b4c3d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3": -13, ` +
		`"a0b9ae5a9b2f1f4b4c3d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3": 57, ` +
		`"b0b9ae5a9b2f1f4b4c3d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3": 66, ` +
		`"c0b9ae5a9b2f1f4b4c3d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3": 12.625}, "s": "q0Z-_xOAAAAZq_8SzW"}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestSolveMatchesPython(t *testing.T) {
	raw, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name string
		Body string
		Out  *string // nil: the Python original raises
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 20 {
		t.Fatalf("only %d golden cases", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			got, err := Solve(context.Background(), wrap(tc.Body))
			if tc.Out == nil {
				if err == nil {
					t.Fatalf("want an error, got %s", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != *tc.Out {
				t.Errorf("got  %s\nwant %s", got, *tc.Out)
			}
		})
	}
}

func TestSolveNoFunction(t *testing.T) {
	for _, in := range []string{"", "<html>redirect</html>", "function f(a) {return 1}"} {
		if _, err := Solve(context.Background(), in); !errors.Is(err, ErrNoFunction) {
			t.Errorf("%q: want ErrNoFunction, got %v", in, err)
		}
	}
	// Like the original, a function split over several lines is not found
	// whole, and what is found does not parse.
	if _, err := Solve(context.Background(), "function abCde() {\nreturn 1;\n}"); err == nil {
		t.Error("want an error for a multi-line function")
	}
}

func TestSolveScriptErrors(t *testing.T) {
	_, err := Solve(context.Background(), wrap("throw new Error('boom');"))
	var ex *goja.Exception
	if !errors.As(err, &ex) || !strings.Contains(err.Error(), "boom") {
		t.Errorf("want the script's exception, got %v", err)
	}
	// Only `document` exists; there is no window, navigator, ...
	if _, err := Solve(context.Background(), wrap("return window.innerWidth;")); err == nil {
		t.Error("want a ReferenceError")
	}
	// The script can catch what the fake DOM throws.
	got, err := Solve(context.Background(), wrap("var a=document.createElement('div');a.remove();try{a.remove();}catch(e){return 'caught';}return 'no';"))
	if err != nil || got != "caught" {
		t.Errorf("got %q, %v", got, err)
	}
}

// Js2Py answers false for == between two references to the same element
// (the reason twifork rewrites the one comparison X's script makes); goja
// answers true like a browser. This pins the difference down.
func TestSolveObjectEquality(t *testing.T) {
	got, err := Solve(context.Background(), wrap("var a=document.createElement('div');var b=document.createElement('div');b.appendChild(a);return {'eq':a.parentNode==b,'other':a==b};"))
	if err != nil || got != `{"eq": True, "other": False}` {
		t.Errorf("got %s, %v", got, err)
	}
}

func TestSolveInterrupt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Solve(ctx, wrap("for(;;){}"))
	var interrupted *goja.InterruptedError
	if !errors.As(err, &interrupted) {
		t.Fatalf("want an interrupt, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("interrupt took %v", time.Since(start))
	}
}

func TestReprNumber(t *testing.T) {
	for in, want := range map[float64]string{
		0: "0", 3: "3", -72: "-72", 2.5: "2.5", 1e21: "1000000000000000000000",
		0.0001: "0.0001", 0.00001: "1e-05", -1.5e-7: "-1.5e-07", 123456.789: "123456.789",
	} {
		if got := reprNumber(in); got != want {
			t.Errorf("reprNumber(%v) = %s, want %s", in, got, want)
		}
	}
}
