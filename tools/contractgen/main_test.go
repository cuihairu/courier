package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// Test working directory = this package's directory (tools/contractgen); the
// repo root sits two levels up.
const repoRoot = "../.."

func readRepoFile(t *testing.T, rel string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("读 %s: %v", rel, err)
	}
	return raw
}

func loadErrorsFixture(t *testing.T) errorsFixture {
	t.Helper()
	var f errorsFixture
	raw := readRepoFile(t, "docs/contract/fixtures/errors.json")
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("解析 errors.json: %v", err)
	}
	return f
}

// TestErrorsMarkdownMatchesFixture frozen doc <-> fixture must not drift: the
// error-code table and the domain prefix registry align row by row (order,
// HTTP status, retryable).
func TestErrorsMarkdownMatchesFixture(t *testing.T) {
	// The fact source is the Chinese contract (after the i18n migration it lives
	// under docs/zh/contract/; the root paths are the English mirror).
	md := string(readRepoFile(t, "docs/zh/contract/errors.md"))
	f := loadErrorsFixture(t)

	rowRe := regexp.MustCompile(`(?m)^\| ([A-Z][A-Z0-9_]*) \| (\d{3}) \| (true|false) \|`)
	matches := rowRe.FindAllStringSubmatch(md, -1)
	if len(matches) != len(f.Codes) {
		t.Fatalf("errors.md 错误码表有 %d 行,fixture 有 %d 码", len(matches), len(f.Codes))
	}
	for i, m := range matches {
		want := f.Codes[i]
		if m[1] != want.Code || m[2] != itoa(want.HTTP) || m[3] != lower(want.Retryable) {
			t.Errorf("第 %d 行不一致:md=(%s,%s,%s) fixture=(%s,%d,%v)",
				i+1, m[1], m[2], m[3], want.Code, want.HTTP, want.Retryable)
		}
	}

	// Domain prefix registry: upper-case word sequences inside backticks.
	prefixRe := regexp.MustCompile("`([A-Z]+)`")
	var mdPrefixes []string
	for _, line := range regexp.MustCompile(`(?m)^.*$`).FindAllString(md, -1) {
		if !strings_contains(line, "`COMMON` /") {
			continue
		}
		for _, p := range prefixRe.FindAllStringSubmatch(line, -1) {
			mdPrefixes = append(mdPrefixes, p[1])
		}
	}
	if !reflect.DeepEqual(mdPrefixes, f.Prefixes) {
		t.Errorf("域前缀不一致:md=%v fixture=%v", mdPrefixes, f.Prefixes)
	}
}

// TestErrorCodesWiredOrReserved closes the error-code wiring loop: every code in
// errors.json is either referenced in non-test gateway code (wired) or named in
// the "registered reserved codes" annotation of errors.md (explicitly reserved).
// The two sets must be equal -- adding a code and forgetting to wire it, or
// wiring one and forgetting to drop it from the annotation, fails here.
// Criterion note: only identifier references outside the aggregation-layer
// constant table (envelope.go) count, so the HTTP mapping in codeTable does not
// count as wiring; test code does not count either (assertions are not runtime
// behavior).
func TestErrorCodesWiredOrReserved(t *testing.T) {
	f := loadErrorsFixture(t)

	// wire code -> aggregation-layer constant name (Code<Name> = "WIRE").
	constRe := regexp.MustCompile(`(?m)^\s*(Code[A-Za-z0-9]+)\s*=\s*"([A-Z][A-Z0-9_]*)"`)
	constOf := map[string]string{}
	for _, m := range constRe.FindAllStringSubmatch(string(readRepoFile(t, "gateway/aggregation/envelope.go")), -1) {
		constOf[m[2]] = m[1]
	}

	// Set of constant identifiers that appear in non-test gateway code.
	identRe := regexp.MustCompile(`\bCode[A-Za-z0-9]+\b`)
	referenced := map[string]bool{}
	root := filepath.Join(repoRoot, "gateway")
	if err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if filepath.Base(path) == "envelope.go" {
			return nil // constant definitions and the HTTP mapping table itself are not references
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, id := range identRe.FindAllString(string(raw), -1) {
			referenced[id] = true
		}
		return nil
	}); err != nil {
		t.Fatalf("遍历 gateway: %v", err)
	}

	// Codes named in the "registered reserved codes" annotation of errors.md.
	reservedRe := regexp.MustCompile("`([A-Z][A-Z0-9_]*)`")
	reserved := map[string]bool{}
	for _, line := range strings.Split(string(readRepoFile(t, "docs/zh/contract/errors.md")), "\n") {
		if !strings.Contains(line, "注册保留码") {
			continue
		}
		for _, m := range reservedRe.FindAllStringSubmatch(line, -1) {
			reserved[m[1]] = true
		}
	}
	if len(reserved) == 0 {
		t.Fatal("errors.md 未找到「注册保留码」注记")
	}

	for _, c := range f.Codes {
		name, ok := constOf[c.Code]
		if !ok {
			t.Errorf("%s 在 errors.json 有,聚合层无对应常量", c.Code)
			continue
		}
		wired := referenced[name]
		switch {
		case wired && reserved[c.Code]:
			t.Errorf("%s 已接线,应从「注册保留码」注记里摘掉", c.Code)
		case !wired && !reserved[c.Code]:
			t.Errorf("%s 网关无引用且未在「注册保留码」注记里声明(悄悄保留 = 漂移)", c.Code)
		}
	}
}

// TestScopeAndDtoFixtures integrity checks.
func TestScopeAndDtoFixtures(t *testing.T) {
	var sf scopeFixture
	if err := json.Unmarshal(readRepoFile(t, "docs/contract/fixtures/scope.json"), &sf); err != nil {
		t.Fatalf("解析 scope.json: %v", err)
	}
	if sf.Headers["gameId"] == "" || sf.Headers["env"] == "" {
		t.Fatalf("scope.json headers 不完整: %+v", sf.Headers)
	}
	if len(sf.Envs) < 3 {
		t.Fatalf("scope.json envs 至少含 dev/staging/prod: %v", sf.Envs)
	}

	var df dtoFixture
	if err := json.Unmarshal(readRepoFile(t, "docs/contract/fixtures/dto.json"), &df); err != nil {
		t.Fatalf("解析 dto.json: %v", err)
	}
	for _, k := range []string{"data", "error", "traceId", "code", "message", "retryable", "items", "nextCursor"} {
		if df.Keys[k] == "" {
			t.Errorf("dto.json 缺 key %q", k)
		}
	}
}

// TestGeneratedGdNoSlashComments GDScript has no // comments -- Go/C style is a
// syntax error for the engine (SCRIPT ERROR: Unexpected "/" in class body), so
// generated line-leading comments must be #.
func TestGeneratedGdNoSlashComments(t *testing.T) {
	for rel, want := range generate(repoRoot) {
		if !strings.HasSuffix(rel, ".gd") {
			continue
		}
		for i, line := range strings.Split(string(want), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				t.Errorf("%s 第 %d 行是 // 注释(GDScript 不认,须 #): %s", rel, i+1, line)
			}
		}
	}
}

// TestGeneratedFilesInSync generated content must match the in-repo files byte
// for byte (run -write to regenerate after a fixture change).
func TestGeneratedFilesInSync(t *testing.T) {
	files := generate(repoRoot)
	if len(files) == 0 {
		t.Fatal("generate 未产出任何文件")
	}
	for rel, want := range files {
		have, err := os.ReadFile(filepath.Join(repoRoot, rel))
		if err != nil {
			t.Errorf("缺失 %s:%v(运行 go run ./tools/contractgen -write)", rel, err)
			continue
		}
		if string(have) != string(want) {
			t.Errorf("漂移 %s(与 fixture 不一致;运行 go run ./tools/contractgen -write)", rel)
		}
	}
}

// TestGenerateDeterministic two generations must be byte-identical (guards
// against map iteration order leaking into the output).
func TestGenerateDeterministic(t *testing.T) {
	a := generate(repoRoot)
	b := generate(repoRoot)
	if len(a) != len(b) {
		t.Fatalf("生成文件数不稳定: %d vs %d", len(a), len(b))
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || string(va) != string(vb) {
			t.Errorf("生成不确定: %s", k)
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func strings_contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// TestCheckOrWriteRoundTrip exercises the full generate -> write to disk ->
// re-check chain: stage fixtures on a temporary root, generate with -write, then
// re-check and expect agreement (covers both the write and verify branches of
// checkOrWrite; the drift branch is asserted through the recording exit, see
// TestCheckOrWriteDriftFatal).
func TestCheckOrWriteRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	stageFixtures(t, tmp)
	checkOrWrite(tmp, true)  // generate to disk (write branch)
	checkOrWrite(tmp, false) // re-check agreement (verify branch)
}

// stageFixtures copies the in-repo contract fixtures into the destination root
// (precondition for driving the generation chain on a temporary root).
func stageFixtures(t *testing.T, root string) {
	t.Helper()
	for _, f := range []string{"errors.json", "scope.json", "dto.json"} {
		rel := filepath.Join("docs", "contract", "fixtures", f)
		dst := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, readRepoFile(t, rel), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestMainWriteMode covers main(): flag parsing + the write branch (fixtures
// staged on a temporary root, then -write).
// It does not run check mode on the repo root, to avoid turning in-repo drift
// into an os.Exit of the test process (drift is exposed by
// TestGeneratedFilesInSync instead).
func TestMainWriteMode(t *testing.T) {
	tmp := t.TempDir()
	stageFixtures(t, tmp)
	oldArgs := os.Args
	os.Args = []string{"contractgen", "-root", tmp, "-write"}
	defer func() { os.Args = oldArgs }()

	main() // entry chain: flag.Parse -> checkOrWrite(write)

	files := generate(tmp)
	if len(files) == 0 {
		t.Fatal("generate 未产出任何文件")
	}
	for rel := range files {
		if _, err := os.Stat(filepath.Join(tmp, rel)); err != nil {
			t.Errorf("-write 后缺 %s: %v", rel, err)
		}
	}
}

// captureIO swaps exit for a recording stub and stdout/stderr for in-memory
// pipes, runs action, then returns the recorded exit code and both streams
// (fatal does not really end the process; production exit = os.Exit keeps its
// behavior).
func captureIO(t *testing.T, action func()) (code int, stdout, stderr string) {
	t.Helper()
	oldExit, oldOut, oldErr := exit, os.Stdout, os.Stderr
	code = 0
	exit = func(c int) { code = c } // fatal returns after the tail call, no real exit
	or, ow, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	er, ew, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = ow, ew
	defer func() {
		os.Stdout, os.Stderr = oldOut, oldErr
		exit = oldExit
	}()

	action()
	ow.Close()
	ew.Close()
	o, err := io.ReadAll(or)
	if err != nil {
		t.Fatal(err)
	}
	e, err := io.ReadAll(er)
	if err != nil {
		t.Fatal(err)
	}
	return code, string(o), string(e)
}

// TestGenerateIncompleteFixtureFatal incomplete fixtures (version<1 / empty
// code table or prefixes / dto missing a key): fatal exit 1 with a message
// naming the missing item -- the enforced branch of the fixture contract.
func TestGenerateIncompleteFixtureFatal(t *testing.T) {
	t.Run("errors 不完整", func(t *testing.T) {
		tmp := t.TempDir()
		stageFixtures(t, tmp)
		bad := filepath.Join(tmp, "docs", "contract", "fixtures", "errors.json")
		if err := os.WriteFile(bad, []byte(`{"version":0,"prefixes":["COMMON"],"codes":[]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := captureIO(t, func() { generate(tmp) })
		if code != 1 {
			t.Errorf("不完整 errors fixture 应致命退出 1,实得 %d", code)
		}
		if !strings.Contains(stderr, "errors fixture 不完整") {
			t.Errorf("stderr 缺不完整信息: %q", stderr)
		}
	})
	t.Run("dto 缺 key", func(t *testing.T) {
		tmp := t.TempDir()
		stageFixtures(t, tmp)
		bad := filepath.Join(tmp, "docs", "contract", "fixtures", "dto.json")
		if err := os.WriteFile(bad, []byte(`{"version":1,"keys":{}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := captureIO(t, func() { generate(tmp) })
		if code != 1 {
			t.Errorf("缺 key dto fixture 应致命退出 1,实得 %d", code)
		}
		if !strings.Contains(stderr, `dto fixture 缺 key "data"`) {
			t.Errorf("stderr 缺缺 key 信息: %q", stderr)
		}
	})
}

// TestFatalExitsNonZero fatal: writes the message to stderr with the
// contractgen: prefix and exits with code 1.
func TestFatalExitsNonZero(t *testing.T) {
	code, _, stderr := captureIO(t, func() { fatal("测试触发的致命错误 %d", 42) })
	if code != 1 {
		t.Errorf("fatal 退出码应为 1,实得 %d", code)
	}
	if !strings.Contains(stderr, "contractgen: 测试触发的致命错误 42") {
		t.Errorf("stderr 缺致命信息: %q", stderr)
	}
}

// TestReadJSONFatalBranches missing fixture and corrupt JSON: each one a fatal
// exit with code 1 and a distinguishable message.
func TestReadJSONFatalBranches(t *testing.T) {
	var sink any
	t.Run("文件缺失", func(t *testing.T) {
		code, _, stderr := captureIO(t, func() {
			readJSON(filepath.Join(t.TempDir(), "无此.json"), &sink)
		})
		if code != 1 {
			t.Errorf("缺失 fixture 应致命退出 1,实得 %d", code)
		}
		if !strings.Contains(stderr, "读 fixture") {
			t.Errorf("stderr 缺读取错误信息: %q", stderr)
		}
	})
	t.Run("JSON 损坏", func(t *testing.T) {
		bad := filepath.Join(t.TempDir(), "坏.json")
		if err := os.WriteFile(bad, []byte("{坏"), 0o644); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := captureIO(t, func() { readJSON(bad, &sink) })
		if code != 1 {
			t.Errorf("损坏 JSON 应致命退出 1,实得 %d", code)
		}
		if !strings.Contains(stderr, "解析 "+bad) {
			t.Errorf("stderr 缺解析错误信息: %q", stderr)
		}
	})
}

// TestCamelName per-end enum member naming: each underscore-delimited segment
// gets a capitalized first letter and lower-case rest; empty segments (from
// leading/trailing/consecutive underscores) are skipped and never emit an empty
// segment; all-lower-case input is normalized the same way.
func TestCamelName(t *testing.T) {
	cases := []struct {
		wire, want string
	}{
		{"COMMON_INTERNAL", "CommonInternal"},
		{"ORDER_TIMEOUT", "OrderTimeout"},
		{"_LEADING", "Leading"},
		{"TRAILING_", "Trailing"},
		{"DOUBLE__UNDER", "DoubleUnder"},
		{"", ""},
		{"lower_case", "LowerCase"},
	}
	for _, c := range cases {
		if got := camelName(c.wire); got != c.want {
			t.Errorf("camelName(%q) = %q, want %q", c.wire, got, c.want)
		}
	}
}

// TestCheckOrWriteReadFatal read error (not a missing file): when the generated
// destination is occupied by a directory, ReadFile reports "is a directory",
// which is neither IsNotExist nor writable -- check mode fails with exit 1.
func TestCheckOrWriteReadFatal(t *testing.T) {
	tmp := t.TempDir()
	stageFixtures(t, tmp)
	checkOrWrite(tmp, true)

	files := generate(tmp)
	rel := ""
	for r := range files {
		rel = r
		break
	}
	if err := os.Remove(filepath.Join(tmp, rel)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, rel), 0o755); err != nil {
		t.Fatal(err)
	}

	code, _, stderr := captureIO(t, func() { checkOrWrite(tmp, false) })
	if code != 1 {
		t.Errorf("读错误应致命退出 1,实得 %d", code)
	}
	if !strings.Contains(stderr, "读 "+rel) {
		t.Errorf("stderr 缺读错误信息: %q", stderr)
	}
}

// TestCheckOrWriteUpdate in write mode, content drift means update: report each
// file with an "更新:" line, correct it on disk, then report "生成完成。" at the
// end; the on-disk content must match a fresh generation byte for byte.
func TestCheckOrWriteUpdate(t *testing.T) {
	tmp := t.TempDir()
	stageFixtures(t, tmp)
	checkOrWrite(tmp, true)

	files := generate(tmp)
	rel := ""
	for r := range files {
		rel = r
		break
	}
	path := filepath.Join(tmp, rel)
	if err := os.WriteFile(path, append([]byte("drift\n"), files[rel]...), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, _ := captureIO(t, func() { checkOrWrite(tmp, true) })
	if code != 0 {
		t.Errorf("写模式纠正漂移不应致命,实得退出码 %d", code)
	}
	if !strings.Contains(stdout, "更新: "+rel) {
		t.Errorf("stdout 缺更新行: %q", stdout)
	}
	if !strings.Contains(stdout, "生成完成。") {
		t.Errorf("stdout 缺完成行: %q", stdout)
	}
	have, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(have) != string(files[rel]) {
		t.Errorf("更新后 %s 与生成内容不一致", rel)
	}
}

// TestCheckOrWriteWriteFatal write error: when the generated file is read-only,
// -write cannot open a write handle; fatal exit 1 naming the file (file
// permissions do not block writes as root, so skip there).
func TestCheckOrWriteWriteFatal(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 不受文件权限约束,无法触发写错误")
	}
	tmp := t.TempDir()
	stageFixtures(t, tmp)
	checkOrWrite(tmp, true)

	files := generate(tmp)
	rel := ""
	for r := range files {
		rel = r
		break
	}
	path := filepath.Join(tmp, rel)
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o644) })

	code, _, stderr := captureIO(t, func() { checkOrWrite(tmp, true) })
	if code != 1 {
		t.Errorf("写错误应致命退出 1,实得 %d", code)
	}
	if !strings.Contains(stderr, "写 "+rel) {
		t.Errorf("stderr 缺写错误信息: %q", stderr)
	}
}

// TestCheckOrWriteDriftFatal a missing file and content drift: both branches
// hit in the same round, with the summary fatal message pointing back to -write
// (regenerate in check mode; stdout carries per-file missing/drift lines).
func TestCheckOrWriteDriftFatal(t *testing.T) {
	tmp := t.TempDir()
	stageFixtures(t, tmp)
	checkOrWrite(tmp, true) // write the generated files to disk

	files := generate(tmp)
	rels := make([]string, 0, 2)
	for rel := range files {
		rels = append(rels, rel)
		if len(rels) == 2 {
			break
		}
	}
	if err := os.Remove(filepath.Join(tmp, rels[0])); err != nil {
		t.Fatal(err)
	}
	corrupted := append([]byte("x"), files[rels[1]]...)
	if err := os.WriteFile(filepath.Join(tmp, rels[1]), corrupted, 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := captureIO(t, func() { checkOrWrite(tmp, false) })
	if code != 1 {
		t.Errorf("漂移应致命退出 1,实得 %d", code)
	}
	if !strings.Contains(stdout, "缺失: "+rels[0]) {
		t.Errorf("stdout 缺缺失行: %q", stdout)
	}
	if !strings.Contains(stdout, "漂移: "+rels[1]) {
		t.Errorf("stdout 缺漂移行: %q", stdout)
	}
	if !strings.Contains(stderr, "生成物与仓内文件不一致") {
		t.Errorf("stderr 缺汇总致命信息: %q", stderr)
	}
}
