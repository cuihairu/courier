package telleralt

import (
	"strings"
	"testing"
	"time"
)

func TestNewUUIDv7(t *testing.T) {
	now := time.Now()
	seen := make(map[string]bool)
	for i := 0; i < 1000; i++ {
		id, err := newUUIDv7(now)
		if err != nil {
			t.Fatalf("uuid: %v", err)
		}
		if len(id) != 36 || strings.Count(id, "-") != 4 {
			t.Fatalf("uuid 形状非法: %q", id)
		}
		if seen[id] {
			t.Fatalf("uuid 重复: %q", id)
		}
		seen[id] = true
	}
	// version and variant bits
	id, err := newUUIDv7(now)
	if err != nil {
		t.Fatalf("uuid: %v", err)
	}
	if id[14] != '7' {
		t.Fatalf("version nibble = %q, 期望 7", id[14])
	}
	if id[19] != '8' && id[19] != '9' && id[19] != 'a' && id[19] != 'b' {
		t.Fatalf("variant nibble = %q, 期望 8/9/a/b", id[19])
	}
	// time-ordered (the millisecond prefix advances with time)
	later, err := newUUIDv7(now.Add(2 * time.Millisecond))
	if err != nil {
		t.Fatalf("uuid: %v", err)
	}
	if later <= id {
		t.Fatalf("uuidv7 应时间有序: %q !> %q", later, id)
	}
}
