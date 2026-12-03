// Batch 31 cross-end consistency: the three ends cocos / laybox / miniprogram
// share src/{contract,core,service} and same-named tests that must be byte-for-byte identical — the ends are isomorphic copies,
// so any drift is a bug (batch 30 already hand-fixed one round: a sed missed syncing laybox/miniprogram).
// From batch 41 ui/diagnostics are aligned across the three ends, with the directories and same-named tests folded into the shared check;
// the platform binding surface (src/platform/**) and end-specific tests (laya/wechat) do not participate.
package tsync

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const repoRoot = "../.."

var ends = []string{"cocos", "laybox", "miniprogram"}

var sharedDirs = []string{"src/contract", "src/core", "src/service", "src/ui", "src/diagnostics"}

func listFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(repoRoot, dir))
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	out := map[string][]byte{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(repoRoot, dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s/%s: %v", dir, e.Name(), err)
		}
		out[e.Name()] = data
	}
	return out
}

func TestSharedDirsParity(t *testing.T) {
	var problems []string
	for _, d := range sharedDirs {
		perEnd := map[string]map[string][]byte{}
		for _, e := range ends {
			perEnd[e] = listFiles(t, filepath.Join("sdks", e, d))
		}
		// File sets must match: a file in a shared directory must exist on all three ends.
		for _, e := range ends {
			for name := range perEnd[e] {
				for _, o := range ends {
					if o == e {
						continue
					}
					if _, ok := perEnd[o][name]; !ok {
						problems = append(problems, fmt.Sprintf("%s/%s: 仅存在于 %s(缺于 %s)", d, name, e, o))
					}
				}
			}
		}
		// Content must be byte-for-byte identical.
		for name := range perEnd[ends[0]] {
			for _, o := range ends[1:] {
				if !bytes.Equal(perEnd[ends[0]][name], perEnd[o][name]) {
					problems = append(problems, fmt.Sprintf("%s/%s: %s 与 %s 内容不一致", d, name, ends[0], o))
				}
			}
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		t.Fatalf("三端共享面漂移(%d 处):\n%s", len(problems), strings.Join(problems, "\n"))
	}
}

// perEndTests holds platform-specific tests: lifecycle signals differ per end (mini-game wx.onShow
// vs mini-program wx.onAppShow; laya/wechat each own theirs), excluded from the same-name check.
// ui/diagnostics used to be cocos-only (batches 17/20); after batch 41 aligned the three ends they joined the shared check.
var perEndTests = map[string]bool{
	"laya.test.ts":   true,
	"wechat.test.ts": true,
}

func TestSharedTestsParity(t *testing.T) {
	// Same-named tests appearing on >=2 ends must be byte-for-byte identical; end-specific tests do not participate.
	perEnd := map[string]map[string][]byte{}
	for _, e := range ends {
		perEnd[e] = listFiles(t, filepath.Join("sdks", e, "tests"))
	}
	seen := map[string][]string{}
	for _, e := range ends {
		for name := range perEnd[e] {
			if perEndTests[name] {
				continue
			}
			seen[name] = append(seen[name], e)
		}
	}
	var problems []string
	for name, holders := range seen {
		if len(holders) < 2 {
			continue
		}
		for _, o := range holders[1:] {
			if !bytes.Equal(perEnd[holders[0]][name], perEnd[o][name]) {
				problems = append(problems, fmt.Sprintf("tests/%s: %s 与 %s 内容不一致", name, holders[0], o))
			}
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		t.Fatalf("同名 tests 漂移(%d 处):\n%s", len(problems), strings.Join(problems, "\n"))
	}
}
