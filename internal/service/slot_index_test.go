package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSlotIndexNameIsNonSecret(t *testing.T) {
	s := fixture(t)
	key := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if err := s.updateSlotIndexName("acc1", key, "示例账号"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(s.P.Manager, "slot_account_names.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got slotIndexFile
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Slots["acc1"].AccountRef != key[:16] {
		t.Fatalf("unexpected ref: %#v", got)
	}
}
