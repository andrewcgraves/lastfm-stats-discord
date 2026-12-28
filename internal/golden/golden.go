// Package golden compares output that people see with files in testdata, so a
// change to it shows up as a diff in the pull request.
package golden

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// Assert compares v, as indented JSON, with testdata/name. With -update it
// writes the file instead.
func Assert(t *testing.T, name string, v any) {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (create it with `make golden`)", err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Errorf("%s is out of date. If the change is intended, run `make golden` and review the diff.\ngot:\n%s\nwant:\n%s", path, buf.Bytes(), want)
	}
}
