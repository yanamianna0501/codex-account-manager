package service

import (
	"strings"
	"testing"
)

func TestCleanMeta(t *testing.T) {
	item, err := cleanMeta([]string{" one ", "two", "one"}, "a\r\nb")
	if err != nil || len(item.Tags) != 2 || item.Tags[0] != "one" || item.Note != "a\nb" {
		t.Fatalf("unexpected metadata: %#v %v", item, err)
	}
	if _, err := cleanMeta([]string{strings.Repeat("x", 33)}, ""); err == nil {
		t.Fatal("accepted an oversized tag")
	}
	if _, err := cleanMeta(nil, "a\rb"); err == nil {
		t.Fatal("accepted a carriage return")
	}
}
