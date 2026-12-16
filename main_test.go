package main

import (
	"bytes"
	"io/fs"
	"os"
	"testing"
)

func TestEmbeddedFrontend(t *testing.T) {
	err := fs.WalkDir(static, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		embedded, e := static.ReadFile(path)
		if e != nil {
			return e
		}
		source, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		if !bytes.Equal(embedded, source) {
			t.Errorf("embedded resource mismatch %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
