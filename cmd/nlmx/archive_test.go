package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestImportNlmFilesAndHTML(t *testing.T) {
	home := t.TempDir()
	nlmDir := filepath.Join(home, ".nlm")

	chat := func(updated string) string {
		return `{"notebook_id":"nb1","conversation_id":"conv1","status":"complete",
			"created_at":"2026-12-01T00:00:00Z","updated_at":"` + updated + `",
			"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi"}]}`
	}
	// The hash-suffixed copy is older: dedupe keeps the newer one.
	writeFile(t, filepath.Join(nlmDir, "chat-nb1-conv1-abc.json"), chat("2026-12-01T00:30:00Z"), 0600)
	writeFile(t, filepath.Join(nlmDir, "chat-nb1-conv1.json"), chat("2026-12-01T01:00:00Z"), 0600)
	writeFile(t, filepath.Join(nlmDir, "chat-broken.json"), "not json", 0600)
	writeFile(t, filepath.Join(nlmDir, "logs", "2026-12-01.md"),
		"- 2026-12-01T00:13:37+09:00 repo=dotfiles root=/tmp account=saitama source=repo argc=3 attempts=[saitama:rc=0:-] refresh=- result=ok\n"+
			"noise line\n"+
			"- 2026-12-01T00:14:00+09:00 repo=dotfiles root=/tmp account=iida source=affinity argc=1 attempts=[iida:rc=5:quota] refresh=- result=fail\n", 0600)

	p := pathsFor(home)
	s, _, _, err := openState(p, []string{"saitama"}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	st, err := importNlmFiles(s, nlmDir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Chats != 1 || st.Updated != 1 || st.Logs != 2 || st.Skipped == 0 {
		t.Fatalf("import stats = %+v", st)
	}
	var status, messages string
	if err := s.db.QueryRow(`SELECT status, messages FROM chat WHERE conversation_id = 'conv1'`).
		Scan(&status, &messages); err != nil {
		t.Fatal(err)
	}
	if status != "complete" || !strings.Contains(messages, "hello") {
		t.Fatalf("chat row = %q %q", status, messages)
	}

	// A second pass is idempotent.
	st, err = importNlmFiles(s, nlmDir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Files != 0 || st.Chats != 0 || st.Updated != 0 || st.Logs != 0 {
		t.Fatalf("second import stats = %+v", st)
	}

	out := filepath.Join(home, "view.html")
	if rc := cmdDBHTML(s, p, []string{"--out", out}); rc != 0 {
		t.Fatalf("cmdDBHTML = %d", rc)
	}
	page, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"conv1", "saitama", "<td>ok</td>", "hello", "hi"} {
		if !strings.Contains(string(page), want) {
			t.Fatalf("html missing %q", want)
		}
	}
}

func TestRecordRunLinksChatsToProject(t *testing.T) {
	home := t.TempDir()
	p := pathsFor(home)
	s, _, _, err := openState(p, []string{"saitama"}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	writeFile(t, filepath.Join(p.NlmDir, "chat-nb9-conv9.json"),
		`{"notebook_id":"nb9","conversation_id":"conv9","status":"complete",
		  "created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:10:00Z",
		  "messages":[{"role":"user","content":"hi"}]}`, 0600)

	started := time.Now()
	for range 2 {
		if err := recordRun(s, p, "/work/dotfiles", "/work/dotfiles", "saitama",
			"affinity", "reuse", []string{"chat", "nb9"}, started, true); err != nil {
			t.Fatal(err)
		}
	}

	var result string
	if err := s.db.QueryRow(`SELECT result FROM run WHERE repo = 'dotfiles'`).Scan(&result); err != nil {
		t.Fatal(err)
	}
	if result != "ok" {
		t.Fatalf("run result = %q", result)
	}
	var runs int
	if err := s.db.QueryRow(`SELECT runs FROM chat_project
		WHERE conversation_id = 'conv9' AND repo = 'dotfiles'`).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("chat_project runs = %d", runs)
	}

	out := filepath.Join(home, "view.html")
	if rc := cmdDBHTML(s, p, []string{"--out", out}); rc != 0 {
		t.Fatalf("cmdDBHTML = %d", rc)
	}
	page := readFile(t, out)
	for _, want := range []string{"dotfiles", "conv9", "dotfiles×2"} {
		if !strings.Contains(page, want) {
			t.Fatalf("html missing %q", want)
		}
	}
}
