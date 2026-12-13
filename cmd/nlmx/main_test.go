package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func accountSetOf(accounts []string) map[string]bool {
	set := make(map[string]bool, len(accounts))
	for _, a := range accounts {
		set[a] = true
	}
	return set
}

func TestLoadAccounts(t *testing.T) {
	tests := []struct {
		name string
		data string
		want []string
	}{
		{
			name: "preferred first then sorted remainder",
			data: `{"zeta":{"nlm":"z"},"ano":{"nlm":"ano"},"iida":{"nlm":"iida"},"saitama":{"nlm":"saitama"},"blank":{"nlm":""},"missing":{}}`,
			want: []string{"iida", "ano", "saitama", "zeta"},
		},
		{
			name: "no preferred names",
			data: `{"beta":{"nlm":"b"},"alpha":{"nlm":"a"}}`,
			want: []string{"alpha", "beta"},
		},
		{
			name: "non-string nlm is skipped",
			data: `{"iida":{"nlm":"iida"},"bad":{"nlm":7}}`,
			want: []string{"iida"},
		},
		{name: "invalid json", data: `{`, want: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "accounts.json")
			writeFile(t, path, tc.data, 0600)
			if got := loadAccounts(path); !slices.Equal(got, tc.want) {
				t.Fatalf("loadAccounts() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadAccountsMissingFile(t *testing.T) {
	if got := loadAccounts(filepath.Join(t.TempDir(), "missing.json")); got != nil {
		t.Fatalf("loadAccounts() = %v, want nil", got)
	}
}

func TestDefaultAccount(t *testing.T) {
	tests := []struct {
		name     string
		accounts []string
		want     string
	}{
		{name: "saitama wins", accounts: []string{"iida", "ano", "saitama"}, want: "saitama"},
		{name: "first when absent", accounts: []string{"ano", "iida"}, want: "ano"},
		{name: "empty", accounts: nil, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := defaultAccount(tc.accounts); got != tc.want {
				t.Fatalf("defaultAccount() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestKeyFor(t *testing.T) {
	tests := []struct {
		name string
		cwd  string
		args []string
		want string
	}{
		{name: "two args", cwd: "/repo", args: []string{"chat", "list"}, want: "d3400554b1107972"},
		{name: "spaces in arg", cwd: "/home/u", args: []string{"generate-chat", "hello world"}, want: "30f697dc0902e054"},
		{name: "no args", cwd: "/", args: nil, want: "fcbe5033ba9aba46"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := keyFor(tc.cwd, tc.args); got != tc.want {
				t.Fatalf("keyFor() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClassify(t *testing.T) {
	tests := []struct {
		name   string
		rc     int
		output string
		want   string
	}{
		{name: "auth code", rc: 3, output: "anything", want: "auth"},
		{name: "quota code", rc: 5, output: "", want: "quota"},
		{name: "transient codes", rc: 6, output: "", want: "transient"},
		{name: "busy code", rc: 7, output: "", want: "transient"},
		{name: "usage error never rotates", rc: 2, output: "flag quota: login required", want: ""},
		{name: "unauthorized", rc: 1, output: "UNAUTHORIZED", want: "auth"},
		{name: "sign-in", rc: 1, output: "Please Sign-In again", want: "auth"},
		{name: "login required", rc: 1, output: "LOGIN REQUIRED", want: "auth"},
		{name: "expired", rc: 1, output: "session expired", want: "auth"},
		{name: "quota", rc: 1, output: "Quota exceeded", want: "quota"},
		{name: "rate limit", rc: 1, output: "rate-limited", want: "quota"},
		{name: "http 429", rc: 1, output: "HTTP 429", want: "quota"},
		{name: "resource exhausted", rc: 1, output: "resource_exhausted", want: "quota"},
		{name: "limit exceeded", rc: 1, output: "limit exceeded", want: "quota"},
		{name: "batchexecute 400", rc: 1, output: "batchexecute error: request failed: 400 Bad Request", want: "auth"},
		{name: "unclassified", rc: 1, output: "boom", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classify(tc.rc, tc.output); got != tc.want {
				t.Fatalf("classify(%d, %q) = %q, want %q", tc.rc, tc.output, got, tc.want)
			}
		})
	}
}

func TestChildArgs(t *testing.T) {
	conversation := "01234567-89ab-cdef-0123-456789abcdef"
	tests := []struct {
		name  string
		args  []string
		fresh bool
		want  []string
	}{
		{name: "inject web", args: []string{"generate-chat", "hello"}, want: []string{"generate-chat", "hello", "--web"}},
		{name: "existing web", args: []string{"generate-chat", "--web", "hello"}, want: []string{"generate-chat", "--web", "hello"}},
		{name: "existing web value", args: []string{"generate-chat", "--web=false"}, want: []string{"generate-chat", "--web=false"}},
		{name: "other command", args: []string{"chat", "list"}, want: []string{"chat", "list"}},
		{name: "no args", args: nil, want: []string{}},
		{name: "reuse keeps conversation operand", args: []string{"chat", "nb", conversation, "why"}, want: []string{"chat", "nb", conversation, "why"}},
		{name: "fresh drops conversation operand", args: []string{"chat", "nb", conversation, "why"}, fresh: true, want: []string{"chat", "nb", "why"}},
		{name: "fresh keeps prompt operand", args: []string{"chat", "nb", "why"}, fresh: true, want: []string{"chat", "nb", "why"}},
		{name: "fresh leaves other commands alone", args: []string{"generate-chat", "nb", "why"}, fresh: true, want: []string{"generate-chat", "nb", "why", "--web"}},
		{name: "research defaults to fast", args: []string{"research", "nb", "q"}, want: []string{"research", "nb", "q", "--mode=fast"}},
		{name: "research keeps explicit deep", args: []string{"research", "--mode", "deep", "nb", "q"}, want: []string{"research", "--mode", "deep", "nb", "q"}},
		{name: "research keeps explicit fast", args: []string{"research", "--mode=fast", "nb", "q"}, want: []string{"research", "--mode=fast", "nb", "q"}},
		{name: "chat is not research", args: []string{"chat", "nb", "research"}, want: []string{"chat", "nb", "research"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := childArgs(tc.args, tc.fresh); !slices.Equal(got, tc.want) {
				t.Fatalf("childArgs(%v, %v) = %v, want %v", tc.args, tc.fresh, got, tc.want)
			}
		})
	}
}

func TestNewMode(t *testing.T) {
	tests := []struct {
		name  string
		argv0 string
		args  []string
		want  bool
		rest  []string
	}{
		{name: "plain nlmx", argv0: "nlmx", args: []string{"chat", "nb"}, want: false, rest: []string{"chat", "nb"}},
		{name: "nnlmx command", argv0: "/usr/local/bin/nnlmx", args: []string{"chat", "nb"}, want: true, rest: []string{"chat", "nb"}},
		{name: "explicit flag", argv0: "nlmx", args: []string{"--new", "chat", "nb"}, want: true, rest: []string{"chat", "nb"}},
		{name: "flag without command", argv0: "nlmx", args: []string{"--new"}, want: true, rest: []string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fresh, rest := newMode(tc.argv0, tc.args)
			if fresh != tc.want || !slices.Equal(rest, tc.rest) {
				t.Fatalf("newMode(%q, %v) = %v, %v", tc.argv0, tc.args, fresh, rest)
			}
		})
	}
}

func testState(usage map[string]int, affinity map[string]string, rotation int) state {
	st := state{Affinity: map[string]string{}, Usage: map[string]int{}, Rotation: rotation}
	for k, v := range usage {
		st.Usage[k] = v
	}
	for k, v := range affinity {
		st.Affinity[k] = v
	}
	return st
}

func TestChoose(t *testing.T) {
	accounts := []string{"iida", "ano", "saitama"}
	set := accountSetOf(accounts)
	const cwd, root = "/work", "/repo"
	args := []string{"chat", "list"}
	key := keyFor(cwd, args)

	tests := []struct {
		name         string
		st           state
		repos        map[string]string
		def          string
		preferred    string
		want         choice
		wantRotation int
		wantAffinity string
		wantRepo     string
	}{
		{
			name:         "affinity wins",
			st:           testState(nil, map[string]string{key: "ano"}, 0),
			repos:        map[string]string{root: "iida"},
			def:          "saitama",
			want:         choice{Account: "ano", Source: "affinity", Key: key},
			wantRotation: 0,
			wantAffinity: "ano",
			wantRepo:     "iida",
		},
		{
			name:         "invalid affinity falls through to repo",
			st:           testState(nil, map[string]string{key: "ghost"}, 0),
			repos:        map[string]string{root: "iida"},
			def:          "saitama",
			want:         choice{Account: "iida", Source: "repo", Key: key},
			wantRotation: 0,
			wantAffinity: "iida",
			wantRepo:     "iida",
		},
		{
			name:         "repo mapping",
			st:           testState(nil, nil, 0),
			repos:        map[string]string{root: "iida"},
			def:          "saitama",
			want:         choice{Account: "iida", Source: "repo", Key: key},
			wantRotation: 0,
			wantAffinity: "iida",
			wantRepo:     "iida",
		},
		{
			name:         "default when usage is close",
			st:           testState(map[string]int{"iida": 0, "ano": 0, "saitama": 1}, nil, 0),
			repos:        map[string]string{},
			def:          "saitama",
			want:         choice{Account: "saitama", Source: "default", Key: key},
			wantRotation: 1,
			wantAffinity: "saitama",
			wantRepo:     "saitama",
		},
		{
			name:         "preferred override",
			st:           testState(nil, nil, 0),
			repos:        map[string]string{},
			def:          "saitama",
			preferred:    "ano",
			want:         choice{Account: "ano", Source: "default", Key: key},
			wantRotation: 1,
			wantAffinity: "ano",
			wantRepo:     "ano",
		},
		{
			name:         "least used when default is overused",
			st:           testState(map[string]int{"iida": 0, "ano": 0, "saitama": 3}, nil, 0),
			repos:        map[string]string{},
			def:          "saitama",
			want:         choice{Account: "iida", Source: "default", Key: key},
			wantRotation: 1,
			wantAffinity: "iida",
			wantRepo:     "iida",
		},
		{
			name:         "rotation breaks usage tie",
			st:           testState(map[string]int{"iida": 0, "ano": 0, "saitama": 3}, nil, 1),
			repos:        map[string]string{},
			def:          "saitama",
			want:         choice{Account: "ano", Source: "default", Key: key},
			wantRotation: 2,
			wantAffinity: "ano",
			wantRepo:     "ano",
		},
		{
			name:         "invalid default falls back to first account",
			st:           testState(nil, nil, 0),
			repos:        map[string]string{},
			def:          "",
			want:         choice{Account: "iida", Source: "default", Key: key},
			wantRotation: 1,
			wantAffinity: "iida",
			wantRepo:     "iida",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := tc.st
			cfg := repoConfig{Default: tc.def, Repos: tc.repos, Extra: map[string]json.RawMessage{}}
			got := choose(&st, cwd, args, &cfg, root, accounts, set, tc.preferred)
			if got != tc.want {
				t.Fatalf("choose() = %+v, want %+v", got, tc.want)
			}
			if st.Rotation != tc.wantRotation {
				t.Errorf("rotation = %d, want %d", st.Rotation, tc.wantRotation)
			}
			if st.Affinity[key] != tc.wantAffinity {
				t.Errorf("affinity[key] = %q, want %q", st.Affinity[key], tc.wantAffinity)
			}
			if cfg.Repos[root] != tc.wantRepo {
				t.Errorf("repos[root] = %q, want %q", cfg.Repos[root], tc.wantRepo)
			}
		})
	}
}

func TestReadLegacyState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "affinity.json")
	writeFile(t, path, `{"affinity":{"k":"ano"},"usage":{"ano":2},"rotation":1,"extra":true}`, 0600)
	st := readLegacyState(path, []string{"iida", "ano"})
	if st.Affinity["k"] != "ano" || st.Usage["ano"] != 2 || st.Rotation != 1 {
		t.Fatalf("readLegacyState() = %+v", st)
	}
	if st.Usage["iida"] != 0 {
		t.Fatalf("missing account usage = %d, want 0", st.Usage["iida"])
	}
	writeFile(t, path, `{broken`, 0600)
	if got := readLegacyState(path, []string{"iida"}); len(got.Affinity) != 0 || len(got.Usage) == 0 || got.Rotation != 0 {
		t.Fatalf("invalid state = %+v", got)
	}
}

func TestStoreRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("NLMX_DB", "")
	p := pathsFor(home)
	s, _, _, err := openState(p, []string{"iida", "ano", "saitama"}, true)
	if err != nil {
		t.Fatal(err)
	}
	st := testState(map[string]int{"iida": 1}, map[string]string{"k": "ano"}, 2)
	cfg := repoConfig{
		Default: "iida",
		Repos:   map[string]string{"/repo": "ano"},
		Extra:   map[string]json.RawMessage{"custom": json.RawMessage(`{"x":1}`)},
	}
	if err := s.save(st, cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("db mode = %o, want 600", info.Mode().Perm())
	}

	s, got, gotCfg, err := openState(p, []string{"iida", "ano", "saitama"}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got.Usage["iida"] != 1 || got.Usage["ano"] != 0 || got.Rotation != 2 {
		t.Fatalf("state = %+v", got)
	}
	if got.Affinity["k"] != "ano" {
		t.Fatalf("affinity = %v", got.Affinity)
	}
	if gotCfg.Default != "iida" || gotCfg.Repos["/repo"] != "ano" {
		t.Fatalf("repo config = %+v", gotCfg)
	}
	var custom map[string]int
	if err := json.Unmarshal(gotCfg.Extra["custom"], &custom); err != nil || custom["x"] != 1 {
		t.Fatalf("unknown key lost: %s (%v)", gotCfg.Extra["custom"], err)
	}
}

// setupHarness creates an isolated HOME with a gx registry, named identities,
// and a fake child binary selected through NLM_BIN. PATH only contains the
// fake binary directory, so neither git nor a real refresh helper is found.
func setupHarness(t *testing.T, childScript string) (home, childLog string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(home)
	binDir := filepath.Join(home, "bin")
	writeFile(t, filepath.Join(binDir, "fake-nlm"), childScript, 0700)
	childLog = filepath.Join(home, "child.log")
	t.Setenv("NLM_BIN", filepath.Join(binDir, "fake-nlm"))
	t.Setenv("NLMX_TEST_OUT", childLog)
	t.Setenv("PATH", binDir)
	t.Setenv("NLMX_PREFERRED", "")
	t.Setenv("NLMX_DB", "")
	t.Setenv("GX", "")
	for _, env := range []string{"NLM_AUTH_TOKEN", "NLM_COOKIES", "NLM_AUTHUSER"} {
		t.Setenv(env, "")
	}
	writeFile(t, filepath.Join(home, ".config", "gx", "accounts.json"),
		`{"iida":{"nlm":"iida"},"ano":{"nlm":"ano"},"saitama":{"nlm":"saitama"}}`, 0600)
	writeFile(t, filepath.Join(home, ".nlm", "identities", "saitama.env"),
		`NLM_AUTH_TOKEN="tok-saitama"`+"\n"+`NLM_COOKIES="cookie-saitama"`+"\n"+`NLM_AUTHUSER="4"`+"\n", 0600)
	writeFile(t, filepath.Join(home, ".nlm", "identities", "iida.env"),
		`NLM_AUTH_TOKEN="tok-iida"`+"\n"+`NLM_COOKIES="cookie-iida"`+"\n"+`NLM_AUTHUSER="0"`+"\n", 0600)
	writeFile(t, filepath.Join(home, ".nlm", "identities", "ano.env"),
		`NLM_AUTH_TOKEN="tok-ano"`+"\n"+`NLM_COOKIES="cookie-ano"`+"\n"+`NLM_AUTHUSER="2"`+"\n", 0600)
	return home, childLog
}

func childLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func readStore(t *testing.T, home string) (state, repoConfig) {
	t.Helper()
	p := pathsFor(home)
	s, st, cfg, err := openState(p, []string{"iida", "ano", "saitama"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if s != nil {
		defer s.Close()
	}
	return st, cfg
}

func readState(t *testing.T, home string) state {
	t.Helper()
	st, _ := readStore(t, home)
	return st
}

func readRepoConfig(t *testing.T, home string) repoConfig {
	t.Helper()
	_, cfg := readStore(t, home)
	return cfg
}

func memoText(t *testing.T, home string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(home, ".nlm", "logs", "*.md"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no memo log: %v", err)
	}
	return readFile(t, files[0])
}

const recordChild = `#!/bin/sh
printf '%s|%s|%s|%s\n' "$NLM_AUTHUSER" "$NLM_AUTH_TOKEN" "$NLM_COOKIES" "$*" >> "$NLMX_TEST_OUT"
echo fake-output
exit 0
`

func TestIntegrationSuccessUpdatesStateAndEnv(t *testing.T) {
	home, childLog := setupHarness(t, recordChild)
	args := []string{"chat", "list"}
	if rc := run(args); rc != 0 {
		t.Fatalf("run() = %d, want 0", rc)
	}
	lines := childLines(t, childLog)
	if !slices.Equal(lines, []string{"4|tok-saitama|cookie-saitama|chat list"}) {
		t.Fatalf("child invocations = %v", lines)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	st := readState(t, home)
	key := keyFor(cwd, args)
	if st.Usage["saitama"] != 1 || st.Affinity[key] != "saitama" || st.Rotation != 1 {
		t.Fatalf("state = %+v (key %q)", st, key)
	}
	if cfg := readRepoConfig(t, home); cfg.Repos[cwd] != "saitama" {
		t.Fatalf("repo config = %+v", cfg)
	}
	memo := memoText(t, home)
	for _, want := range []string{"account=saitama", "source=default", "mode=reuse", "argc=2", "attempts=[saitama:rc=0:-]", "result=ok"} {
		if !strings.Contains(memo, want) {
			t.Errorf("memo missing %q: %s", want, memo)
		}
	}
	if !strings.Contains(memo, time.Now().Format("2006-01-02")) {
		t.Errorf("memo date missing: %s", memo)
	}
}

const failoverChild = `#!/bin/sh
printf '%s|%s|%s|%s\n' "$NLM_AUTHUSER" "$NLM_AUTH_TOKEN" "$NLM_COOKIES" "$*" >> "$NLMX_TEST_OUT"
if [ "$NLM_AUTHUSER" = "4" ]; then
  echo "session expired" >&2
  exit 3
fi
exit 0
`

func TestIntegrationFailoverOnAuthFailure(t *testing.T) {
	home, childLog := setupHarness(t, failoverChild)
	refreshMarker := filepath.Join(home, "refreshed")
	writeFile(t, filepath.Join(home, ".local", "bin", "nlmx-auth-refresh"),
		"#!/bin/sh\n: > \""+refreshMarker+"\"\n", 0700)
	t.Setenv("NLMX_TEST_REFRESH", refreshMarker)

	args := []string{"chat", "list"}
	if rc := run(args); rc != 0 {
		t.Fatalf("run() = %d, want 0", rc)
	}
	lines := childLines(t, childLog)
	want := []string{"4|tok-saitama|cookie-saitama|chat list", "0|tok-iida|cookie-iida|chat list"}
	if !slices.Equal(lines, want) {
		t.Fatalf("child invocations = %v, want %v", lines, want)
	}
	cwd, _ := os.Getwd()
	st := readState(t, home)
	key := keyFor(cwd, args)
	if st.Usage["iida"] != 1 || st.Usage["saitama"] != 0 || st.Affinity[key] != "iida" || st.Rotation != 1 {
		t.Fatalf("state = %+v (key %q)", st, key)
	}
	if cfg := readRepoConfig(t, home); cfg.Repos[cwd] != "saitama" {
		t.Fatalf("repo mapping = %v, want saitama", cfg.Repos[cwd])
	}
	memo := memoText(t, home)
	if !strings.Contains(memo, "attempts=[saitama:rc=3:auth,iida:rc=0:-]") || !strings.Contains(memo, "result=ok") {
		t.Fatalf("memo = %s", memo)
	}
	if _, err := os.Stat(refreshMarker); !os.IsNotExist(err) {
		t.Fatalf("refresh helper ran on partial failure: %v", err)
	}
}

const refreshChild = `#!/bin/sh
printf '%s\n' "$NLM_AUTHUSER" >> "$NLMX_TEST_OUT"
if [ -f "$NLMX_TEST_REFRESH" ]; then
  exit 0
fi
exit 3
`

func TestIntegrationRefreshAfterAllAuthFailures(t *testing.T) {
	home, childLog := setupHarness(t, refreshChild)
	refreshMarker := filepath.Join(home, "refreshed")
	writeFile(t, filepath.Join(home, ".local", "bin", "nlmx-auth-refresh"),
		"#!/bin/sh\n: > \""+refreshMarker+"\"\n", 0700)
	t.Setenv("NLMX_TEST_REFRESH", refreshMarker)

	if rc := run([]string{"chat", "list"}); rc != 0 {
		t.Fatalf("run() = %d, want 0", rc)
	}
	lines := childLines(t, childLog)
	want := []string{"4", "0", "2", "4"}
	if !slices.Equal(lines, want) {
		t.Fatalf("child invocations = %v, want %v", lines, want)
	}
	if _, err := os.Stat(refreshMarker); err != nil {
		t.Fatalf("refresh helper did not run: %v", err)
	}
	memo := memoText(t, home)
	if !strings.Contains(memo, "refresh=ok") || !strings.Contains(memo, "result=ok") {
		t.Fatalf("memo = %s", memo)
	}
	if strings.Count(memo, "saitama:rc=3:auth") == 0 || !strings.Contains(memo, "saitama:rc=0:-") {
		t.Fatalf("memo lacks retry attempt: %s", memo)
	}
}

func TestIntegrationAccountShowIsReadOnly(t *testing.T) {
	home, _ := setupHarness(t, recordChild)
	writeFile(t, filepath.Join(home, ".config", "gx", "repo-accounts.json"),
		`{"default":"iida","repos":{},"extra":1}`, 0600)
	if rc := run([]string{"account", "show"}); rc != 0 {
		t.Fatalf("account show = %d, want 0", rc)
	}
	cfg := readFile(t, filepath.Join(home, ".config", "gx", "repo-accounts.json"))
	if cfg != `{"default":"iida","repos":{},"extra":1}` {
		t.Fatalf("legacy config rewritten: %s", cfg)
	}
	if _, err := os.Stat(pathsFor(home).DB); !os.IsNotExist(err) {
		t.Fatalf("database created by read-only command: %v", err)
	}
	if got := readRepoConfig(t, home); got.Default != "iida" {
		t.Fatalf("legacy default not honoured: %+v", got)
	}
}

func TestIntegrationGenerateChatInjectsWeb(t *testing.T) {
	_, childLog := setupHarness(t, recordChild)
	if rc := run([]string{"generate-chat", "topic"}); rc != 0 {
		t.Fatalf("run() = %d, want 0", rc)
	}
	lines := childLines(t, childLog)
	if len(lines) != 1 || !strings.HasSuffix(lines[0], "generate-chat topic --web") {
		t.Fatalf("child invocations = %v", lines)
	}
}

func TestIntegrationLog(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	logDir := filepath.Join(home, ".nlm", "logs")
	writeFile(t, filepath.Join(logDir, "2026-01-01.md"), "- first\nnot a memo\n- second\n", 0600)
	writeFile(t, filepath.Join(logDir, "2026-01-02.md"), "- third\n", 0600)
	if rc := run([]string{"log", "2"}); rc != 0 {
		t.Fatalf("log = %d, want 0", rc)
	}
	if rc := run([]string{"log", "bad"}); rc != 2 {
		t.Fatalf("log bad = %d, want 2", rc)
	}
}

func TestChildBinarySelection(t *testing.T) {
	t.Setenv("NLM_BIN", "/custom/nlm")
	if got := childBinary(); got != "/custom/nlm" {
		t.Fatalf("childBinary() = %q", got)
	}
	t.Setenv("NLM_BIN", "")
	t.Setenv("PATH", t.TempDir())
	if got := childBinary(); got != "nlm" {
		t.Fatalf("childBinary() = %q, want nlm", got)
	}
}

func TestPreferredOverride(t *testing.T) {
	set := accountSetOf([]string{"iida", "ano"})
	t.Setenv("NLMX_PREFERRED", "ano")
	if got := preferredOverride(set); got != "ano" {
		t.Fatalf("preferredOverride() = %q", got)
	}
	t.Setenv("NLMX_PREFERRED", "ghost")
	if got := preferredOverride(set); got != "" {
		t.Fatalf("invalid preferred = %q, want empty", got)
	}
}

func ExamplekeyFor() {
	fmt.Println(keyFor("/repo", []string{"chat", "list"}))
	// Output: d3400554b1107972
}

const rc2Child = `#!/bin/sh
printf '%s\n' "$*" >> "$NLMX_TEST_OUT"
echo "usage: quota login required" >&2
exit 2
`

func TestIntegrationUsageErrorNeverFailsOver(t *testing.T) {
	home, childLog := setupHarness(t, rc2Child)
	if rc := run([]string{"chat", "list"}); rc != 2 {
		t.Fatalf("run() = %d, want 2", rc)
	}
	if lines := childLines(t, childLog); len(lines) != 1 {
		t.Fatalf("child invocations = %v, want one", lines)
	}
	memo := memoText(t, home)
	if !strings.Contains(memo, "attempts=[saitama:rc=2:-]") || !strings.Contains(memo, "result=fail") {
		t.Fatalf("memo = %s", memo)
	}
	if _, err := os.Stat(pathsFor(home).DB); err != nil {
		t.Fatalf("state not saved: %v", err)
	}
}

const recordGX = `#!/bin/sh
printf '%s\n' "$*" >> "$NLMX_TEST_OUT"
exit 0
`

func TestIntegrationListAndLogin(t *testing.T) {
	home, log := setupHarness(t, recordChild)
	gx := filepath.Join(home, "bin", "fake-gx")
	writeFile(t, gx, recordGX, 0700)
	t.Setenv("GX", gx)
	if rc := run(nil); rc != 0 {
		t.Fatalf("list = %d, want 0", rc)
	}
	if rc := run([]string{"login"}); rc != 0 {
		t.Fatalf("login = %d, want 0", rc)
	}
	want := []string{"list", "nlm login iida", "nlm login ano", "nlm login saitama"}
	if got := childLines(t, log); !slices.Equal(got, want) {
		t.Fatalf("gx invocations = %v, want %v", got, want)
	}
	memo := memoText(t, home)
	if !strings.Contains(memo, "source=list mode=reuse argc=0") || !strings.Contains(memo, "source=auth mode=reuse argc=1") {
		t.Fatalf("memo = %s", memo)
	}
	if _, err := os.Stat(pathsFor(home).DB); !os.IsNotExist(err) {
		t.Fatalf("state created by list/login: %v", err)
	}
}

func TestIntegrationAccountMutations(t *testing.T) {
	home, _ := setupHarness(t, recordChild)
	cfgPath := filepath.Join(home, ".config", "gx", "repo-accounts.json")
	writeFile(t, cfgPath, `{"default":"saitama","repos":{},"extra":true}`, 0600)
	cwd, _ := os.Getwd()
	if rc := run([]string{"account", "set", "iida"}); rc != 0 {
		t.Fatalf("set = %d, want 0", rc)
	}
	cfg := readRepoConfig(t, home)
	if cfg.Repos[cwd] != "iida" {
		t.Fatalf("set mapping = %v", cfg.Repos[cwd])
	}
	if rc := run([]string{"account", "default", "ano"}); rc != 0 {
		t.Fatalf("default = %d, want 0", rc)
	}
	cfg = readRepoConfig(t, home)
	if cfg.Default != "ano" {
		t.Fatalf("default = %v", cfg.Default)
	}
	if rc := run([]string{"account", "reset"}); rc != 0 {
		t.Fatalf("reset = %d, want 0", rc)
	}
	cfg = readRepoConfig(t, home)
	if _, ok := cfg.Repos[cwd]; ok {
		t.Fatalf("reset left mapping: %v", cfg.Repos)
	}
	if _, ok := cfg.Extra["extra"]; !ok {
		t.Fatalf("unknown legacy key not migrated: %v", cfg.Extra)
	}
	if rc := run([]string{"account", "set", "nope"}); rc != 2 {
		t.Fatalf("invalid set = %d, want 2", rc)
	}
	if rc := run([]string{"account", "bogus"}); rc != 2 {
		t.Fatalf("unknown action = %d, want 2", rc)
	}
	if got := readFile(t, cfgPath); !strings.Contains(got, `"extra":true`) {
		t.Fatalf("legacy config rewritten: %s", got)
	}
}

func TestIntegrationMissingCredentialsFailOver(t *testing.T) {
	home, childLog := setupHarness(t, recordChild)
	if err := os.Remove(filepath.Join(home, ".nlm", "identities", "saitama.env")); err != nil {
		t.Fatal(err)
	}
	if rc := run([]string{"chat", "list"}); rc != 0 {
		t.Fatalf("run() = %d, want 0", rc)
	}
	want := []string{"0|tok-iida|cookie-iida|chat list"}
	if got := childLines(t, childLog); !slices.Equal(got, want) {
		t.Fatalf("child invocations = %v, want %v", got, want)
	}
	memo := memoText(t, home)
	if !strings.Contains(memo, "attempts=[saitama:rc=3:auth,iida:rc=0:-]") {
		t.Fatalf("memo = %s", memo)
	}
}

func TestIntegrationMigratesLegacyJSONOnce(t *testing.T) {
	home, _ := setupHarness(t, recordChild)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(home, ".nlm", "affinity.json")
	repoPath := filepath.Join(home, ".config", "gx", "repo-accounts.json")
	writeFile(t, statePath, `{"affinity":{"legacykey000000":"ano"},"usage":{"ano":4},"rotation":2}`, 0600)
	writeFile(t, repoPath, `{"default":"iida","repos":{"`+cwd+`":"ano"},"custom":{"x":1}}`, 0600)
	beforeState, beforeRepo := readFile(t, statePath), readFile(t, repoPath)

	if rc := run([]string{"chat", "list"}); rc != 0 {
		t.Fatalf("run() = %d, want 0", rc)
	}
	st, cfg := readStore(t, home)
	if st.Affinity["legacykey000000"] != "ano" {
		t.Fatalf("legacy affinity not imported: %v", st.Affinity)
	}
	if st.Usage["ano"] != 5 {
		t.Fatalf("imported usage not updated: %v", st.Usage)
	}
	if st.Rotation != 2 {
		t.Fatalf("rotation = %d, want imported 2", st.Rotation)
	}
	if cfg.Default != "iida" || cfg.Repos[cwd] != "ano" {
		t.Fatalf("imported repo config = %+v", cfg)
	}
	if _, ok := cfg.Extra["custom"]; !ok {
		t.Fatalf("unknown legacy key not imported: %v", cfg.Extra)
	}
	if got := readFile(t, statePath); got != beforeState {
		t.Fatalf("legacy state rewritten: %s", got)
	}
	if got := readFile(t, repoPath); got != beforeRepo {
		t.Fatalf("legacy repo config rewritten: %s", got)
	}

	// After the import the database is authoritative: later JSON edits are
	// ignored, so a half-migrated machine cannot flip accounts back.
	writeFile(t, statePath, `{"affinity":{"legacykey000000":"iida"},"usage":{"iida":9},"rotation":0}`, 0600)
	if rc := run([]string{"chat", "list"}); rc != 0 {
		t.Fatalf("second run() = %d, want 0", rc)
	}
	st, _ = readStore(t, home)
	if st.Affinity["legacykey000000"] != "ano" || st.Usage["ano"] != 6 {
		t.Fatalf("database did not stay authoritative: %+v", st)
	}
}

const modeChild = `#!/bin/sh
printf '%s|%s\n' "$NLMX_MODE" "$*" >> "$NLMX_TEST_OUT"
exit 0
`

func TestIntegrationNewModeDropsSavedConversation(t *testing.T) {
	home, childLog := setupHarness(t, modeChild)
	conversation := "01234567-89ab-cdef-0123-456789abcdef"
	if rc := runMode([]string{"chat", "nb", conversation, "why"}, true); rc != 0 {
		t.Fatalf("runMode() = %d, want 0", rc)
	}
	want := []string{"new|chat nb why"}
	if got := childLines(t, childLog); !slices.Equal(got, want) {
		t.Fatalf("child invocations = %v, want %v", got, want)
	}
	if memo := memoText(t, home); !strings.Contains(memo, "mode=new") {
		t.Fatalf("memo missing new mode: %s", memo)
	}
}

func TestIntegrationReuseModeKeepsSavedConversation(t *testing.T) {
	home, childLog := setupHarness(t, modeChild)
	conversation := "01234567-89ab-cdef-0123-456789abcdef"
	if rc := runMode([]string{"chat", "nb", conversation, "why"}, false); rc != 0 {
		t.Fatalf("runMode() = %d, want 0", rc)
	}
	want := []string{"reuse|chat nb " + conversation + " why"}
	if got := childLines(t, childLog); !slices.Equal(got, want) {
		t.Fatalf("child invocations = %v, want %v", got, want)
	}
	if memo := memoText(t, home); !strings.Contains(memo, "mode=reuse") {
		t.Fatalf("memo missing reuse mode: %s", memo)
	}
}

func TestIntegrationDBCommand(t *testing.T) {
	home, _ := setupHarness(t, recordChild)
	p := pathsFor(home)
	if rc := run([]string{"db", "path"}); rc != 0 {
		t.Fatalf("db path = %d, want 0", rc)
	}
	if _, err := os.Stat(p.DB); !os.IsNotExist(err) {
		t.Fatalf("db path created the database: %v", err)
	}
	if rc := run([]string{"db", "check"}); rc != 0 {
		t.Fatalf("db check = %d, want 0", rc)
	}
	if _, err := os.Stat(p.DB); err != nil {
		t.Fatalf("db check did not create a readable database: %v", err)
	}
	if rc := run([]string{"db", "bogus"}); rc != 2 {
		t.Fatalf("db bogus = %d, want 2", rc)
	}
}

func TestUsageTextMode(t *testing.T) {
	reuse, fresh := usageText(false), usageText(true)
	if !strings.Contains(reuse, "mode: reuse") || !strings.Contains(fresh, "mode: new") {
		t.Fatalf("usageText modes = %q / %q", reuse, fresh)
	}
	for _, want := range []string{"nnlmx", "nlmx db", "nlmx account", "NLMX_DB"} {
		if !strings.Contains(reuse, want) {
			t.Fatalf("usageText missing %q:\n%s", want, reuse)
		}
	}
}

func TestIntegrationHelpDoesNotTouchState(t *testing.T) {
	home, childLog := setupHarness(t, recordChild)
	for _, args := range [][]string{{"help"}, {"--help"}, {"-h"}} {
		if rc := run(args); rc != 0 {
			t.Fatalf("run(%v) = %d, want 0", args, rc)
		}
	}
	if _, err := os.Stat(pathsFor(home).DB); !os.IsNotExist(err) {
		t.Fatalf("help created the database: %v", err)
	}
	if _, err := os.Stat(childLog); !os.IsNotExist(err) {
		t.Fatalf("help ran the child binary: %v", err)
	}
}
