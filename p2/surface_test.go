package p2

import (
	"os"
	"sort"
	"strings"
	"testing"
)

// TestWASI020Surface prevents hand-maintained registration drift. The golden
// file is generated from WebAssembly/wasi tag v0.2.0, commit
// 70214b878af4ce45889b4ad9d26a7ac98db8931b, by cmd/wit-surface.
// The Preview 2 command world gained exit-with-code in 0.2.12.
func TestWASI020Surface(t *testing.T) {
	data, err := os.ReadFile("testdata/wasi-0.2.0.surface")
	if err != nil {
		t.Fatal(err)
	}
	want := append(strings.Fields(string(data)), "wasi:cli/exit@0.2.12#exit-with-code")
	var got []string
	record := func(iface, name string) { got = append(got, iface+"#"+name) }
	surfaceRecorder.Store(&record)
	defer surfaceRecorder.Store(nil)
	// Registration is deferred until the factory builds one instance bundle.
	instanceOptions(Config{}, false)
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("WASI 0.2 surface mismatch\ngot:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
