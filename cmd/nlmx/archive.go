package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// importNlmFiles copies the pre-existing loose files under ~/.nlm into the
// state database: chat-*.json sessions and logs/*.md memo lines. The files are
// left in place (the nlm binary still writes them); importing is idempotent and
// keeps the newest copy of each conversation.

type localChat struct {
	NotebookID     string          `json:"notebook_id"`
	ConversationID string          `json:"conversation_id"`
	Status         string          `json:"status"`
	CreatedAt      string          `json:"created_at"`
	UpdatedAt      string          `json:"updated_at"`
	Messages       json.RawMessage `json:"messages"`
}

var logLinePattern = regexp.MustCompile(
	`^- (?P<ts>\S+) repo=(?P<repo>\S*) root=(?P<root>\S*) account=(?P<account>\S*) ` +
		`source=(?P<source>\S*) argc=(?P<argc>\d+) attempts=\[(?P<attempts>[^\]]*)\] ` +
		`refresh=(?P<refresh>\S*) result=(?P<result>\S+)$`)

type importStats struct {
	Files, Chats, Updated, Skipped, Logs int
}

func (st importStats) String() string {
	return fmt.Sprintf("files=%d chats=%d updated=%d skipped=%d logs=%d",
		st.Files, st.Chats, st.Updated, st.Skipped, st.Logs)
}

func cmdDBImport(s *store, nlmDir string) int {
	st, err := importNlmFiles(s, nlmDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nlmx: import: %v\n", err)
		return 1
	}
	fmt.Println(st.String())
	return 0
}

// importNlmFiles imports every chat-*.json and logs/*.md below nlmDir.
func importNlmFiles(s *store, nlmDir string) (importStats, error) {
	var st importStats
	err := filepath.WalkDir(nlmDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		name := entry.Name()
		switch {
		case strings.HasSuffix(name, ".partial.jsonl"):
			return nil
		case strings.HasPrefix(name, "chat-") && strings.HasSuffix(name, ".json"):
		case strings.HasSuffix(name, ".md") && filepath.Base(filepath.Dir(path)) == "logs":
		default:
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		if unchanged, err := s.importedFile(path, info.ModTime().UnixNano(), info.Size()); err != nil {
			return err
		} else if unchanged {
			return nil
		}
		st.Files++
		if strings.HasPrefix(name, "chat-") {
			err = importChatFile(s, path, &st)
		} else {
			err = importLogFile(s, path, &st)
		}
		if err != nil {
			return err
		}
		return s.markImported(path, info.ModTime().UnixNano(), info.Size())
	})
	return st, err
}

// importedFile reports whether the file was already imported at this
// modification time and size, which keeps repeated `db import` runs cheap.
func (s *store) importedFile(path string, mtime, size int64) (bool, error) {
	var haveMtime, haveSize int64
	err := s.db.QueryRow(`SELECT mtime, size FROM file WHERE path = ?`, path).Scan(&haveMtime, &haveSize)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return haveMtime == mtime && haveSize == size, nil
}

func (s *store) markImported(path string, mtime, size int64) error {
	_, err := s.db.Exec(`INSERT INTO file (path, mtime, size, imported_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET mtime = excluded.mtime, size = excluded.size,
			imported_at = excluded.imported_at`, path, mtime, size, time.Now().Unix())
	return err
}

func importChatFile(s *store, path string, st *importStats) error {
	data, err := os.ReadFile(path)
	if err != nil {
		st.Skipped++
		return nil
	}
	var chat localChat
	if err := json.Unmarshal(data, &chat); err != nil || chat.ConversationID == "" {
		st.Skipped++
		return nil
	}
	if len(chat.Messages) == 0 {
		chat.Messages = json.RawMessage("[]")
	}

	var existing string
	err = s.db.QueryRow(`SELECT updated_at FROM chat WHERE conversation_id = ?`,
		chat.ConversationID).Scan(&existing)
	switch {
	case err == nil:
		if existing >= chat.UpdatedAt {
			st.Skipped++
			return nil
		}
	case err != sql.ErrNoRows:
		return err
	}
	_, err = s.db.Exec(`INSERT INTO chat
		(conversation_id, notebook_id, status, created_at, updated_at, messages, source_path, bytes, imported_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(conversation_id) DO UPDATE SET
			notebook_id = excluded.notebook_id,
			status = excluded.status,
			created_at = excluded.created_at,
			updated_at = excluded.updated_at,
			messages = excluded.messages,
			source_path = excluded.source_path,
			bytes = excluded.bytes,
			imported_at = excluded.imported_at`,
		chat.ConversationID, chat.NotebookID, chat.Status, chat.CreatedAt, chat.UpdatedAt,
		string(chat.Messages), path, len(data), time.Now().Unix())
	if err != nil {
		return err
	}
	if existing == "" {
		st.Chats++
	} else {
		st.Updated++
	}
	return nil
}

func importLogFile(s *store, path string, st *importStats) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	day := strings.TrimSuffix(filepath.Base(path), ".md")
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		m := logLinePattern.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		argc, _ := strconv.Atoi(m[logLinePattern.SubexpIndex("argc")])
		res, err := s.db.Exec(`INSERT OR IGNORE INTO log
			(day, ts, repo, root, account, source, argc, attempts, refresh, result, line, imported_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			day, m[logLinePattern.SubexpIndex("ts")], m[logLinePattern.SubexpIndex("repo")],
			m[logLinePattern.SubexpIndex("root")], m[logLinePattern.SubexpIndex("account")],
			m[logLinePattern.SubexpIndex("source")], argc,
			m[logLinePattern.SubexpIndex("attempts")], m[logLinePattern.SubexpIndex("refresh")],
			m[logLinePattern.SubexpIndex("result")], line, time.Now().Unix())
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			st.Logs++
		}
	}
	return nil
}

type htmlMeta struct{ Key, Value string }
type htmlRepo struct{ Path, Account string }
type htmlAffinity struct{ Key, Account string }
type htmlUsage struct {
	Account string
	Count   int
}
type htmlMessage struct {
	Role    string
	Content string
}
type htmlChat struct {
	Notebook, Conversation, Status, Updated, Source string
	Messages                                        []htmlMessage
	Count, Bytes                                    int
}
type htmlLog struct {
	Day, TS, Repo, Account, Source, Attempts, Result string
	Argc                                             int
}

type htmlView struct {
	Generated string
	DBPath    string
	DBSize    int64
	Schema    int
	Meta      []htmlMeta
	Repos     []htmlRepo
	Affinity  []htmlAffinity
	Usage     []htmlUsage
	Chats     []htmlChat
	Logs      []htmlLog
}

func cmdDBHTML(s *store, p paths, rest []string) int {
	if _, err := importNlmFiles(s, p.NlmDir); err != nil {
		fmt.Fprintf(os.Stderr, "nlmx: db html: import: %v\n", err)
		return 1
	}
	out := filepath.Join(p.NlmDir, "nlmx.html")
	open := false
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case "--out":
			if i+1 >= len(rest) {
				fmt.Fprintln(os.Stderr, "usage: nlmx db html [--out FILE] [--open]")
				return 2
			}
			i++
			out = rest[i]
		case "--open":
			open = true
		default:
			fmt.Fprintf(os.Stderr, "nlmx: db html: unknown argument %q\n", rest[i])
			return 2
		}
	}
	view, err := loadHTMLView(s, p)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nlmx: db html: %v\n", err)
		return 1
	}
	page, err := renderHTML(view)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nlmx: db html: %v\n", err)
		return 1
	}
	if err := writeFileAtomic(out, page); err != nil {
		fmt.Fprintf(os.Stderr, "nlmx: db html: %v\n", err)
		return 1
	}
	fmt.Println(out)
	if open {
		if err := openBrowser(out); err != nil {
			fmt.Fprintf(os.Stderr, "nlmx: open %s: %v\n", out, err)
		}
	}
	return 0
}

func openBrowser(path string) error {
	var cmd string
	switch {
	case isDarwin():
		cmd = "open"
	default:
		cmd = "xdg-open"
	}
	return startDetached(cmd, path)
}

func loadHTMLView(s *store, p paths) (htmlView, error) {
	view := htmlView{
		Generated: time.Now().Format("2006-01-02 15:04:05"),
		DBPath:    p.DB,
		Schema:    schemaVersion,
	}
	if info, err := os.Stat(p.DB); err == nil {
		view.DBSize = info.Size()
	}

	rows, err := s.db.Query("SELECT key, value FROM meta ORDER BY key")
	if err != nil {
		return view, err
	}
	for rows.Next() {
		var m htmlMeta
		if err := rows.Scan(&m.Key, &m.Value); err != nil {
			rows.Close()
			return view, err
		}
		view.Meta = append(view.Meta, m)
	}
	rows.Close()

	rows, err = s.db.Query("SELECT path, account FROM repo ORDER BY path")
	if err != nil {
		return view, err
	}
	for rows.Next() {
		var r htmlRepo
		if err := rows.Scan(&r.Path, &r.Account); err != nil {
			rows.Close()
			return view, err
		}
		view.Repos = append(view.Repos, r)
	}
	rows.Close()

	rows, err = s.db.Query("SELECT key, account FROM affinity ORDER BY key")
	if err != nil {
		return view, err
	}
	for rows.Next() {
		var a htmlAffinity
		if err := rows.Scan(&a.Key, &a.Account); err != nil {
			rows.Close()
			return view, err
		}
		view.Affinity = append(view.Affinity, a)
	}
	rows.Close()

	rows, err = s.db.Query("SELECT account, count FROM usage ORDER BY account")
	if err != nil {
		return view, err
	}
	for rows.Next() {
		var u htmlUsage
		if err := rows.Scan(&u.Account, &u.Count); err != nil {
			rows.Close()
			return view, err
		}
		view.Usage = append(view.Usage, u)
	}
	rows.Close()

	var chatCount int
	if err := s.db.QueryRow("SELECT count(*) FROM chat").Scan(&chatCount); err == nil && chatCount > 0 {
		rows, err = s.db.Query(`SELECT notebook_id, conversation_id, status, updated_at, source_path, bytes, messages
			FROM chat ORDER BY updated_at DESC`)
		if err != nil {
			return view, err
		}
		for rows.Next() {
			var c htmlChat
			var raw string
			if err := rows.Scan(&c.Notebook, &c.Conversation, &c.Status, &c.Updated,
				&c.Source, &c.Bytes, &raw); err != nil {
				rows.Close()
				return view, err
			}
			var messages []htmlMessage
			if json.Unmarshal([]byte(raw), &messages) == nil {
				c.Count = len(messages)
				c.Messages = previewMessages(messages)
			}
			view.Chats = append(view.Chats, c)
		}
		rows.Close()
	}

	rows, err = s.db.Query(`SELECT day, ts, repo, account, source, argc, attempts, result
		FROM log ORDER BY ts DESC`)
	if err != nil {
		return view, err
	}
	for rows.Next() {
		var l htmlLog
		if err := rows.Scan(&l.Day, &l.TS, &l.Repo, &l.Account, &l.Source,
			&l.Argc, &l.Attempts, &l.Result); err != nil {
			rows.Close()
			return view, err
		}
		view.Logs = append(view.Logs, l)
	}
	rows.Close()
	return view, rows.Err()
}

// previewMessages keeps the HTML readable: long conversations show their first
// and last messages only. The full JSON stays in the database.
func previewMessages(messages []htmlMessage) []htmlMessage {
	const maxMessages, head, tail, maxChars = 40, 20, 10, 4000
	if len(messages) > maxMessages {
		out := append([]htmlMessage{}, messages[:head]...)
		out = append(out, htmlMessage{Role: "…", Content: fmt.Sprintf("(%d messages omitted)", len(messages)-head-tail)})
		out = append(out, messages[len(messages)-tail:]...)
		messages = out
	}
	for i, m := range messages {
		if len(m.Content) > maxChars {
			messages[i].Content = m.Content[:maxChars] + "…"
		}
	}
	return messages
}

const htmlTemplate = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>nlmx database</title>
<style>
:root { color-scheme: light dark; }
body { font: 14px/1.45 -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; margin: 0 auto; max-width: 1200px; padding: 1.5rem; }
h1 { font-size: 1.4rem; margin: 0 0 .3rem; }
h2 { font-size: 1.05rem; margin: 1.6rem 0 .5rem; }
.muted { color: #777; }
table { border-collapse: collapse; width: 100%; }
th, td { border: 1px solid #bbb4; padding: .25rem .5rem; text-align: left; vertical-align: top; }
th { background: #8881; position: sticky; top: 0; }
td.num { text-align: right; font-variant-numeric: tabular-nums; }
.badge { border-radius: 4px; padding: 0 .35rem; background: #8882; }
details { border: 1px solid #bbb4; border-radius: 6px; padding: .4rem .6rem; margin: .3rem 0; }
summary { cursor: pointer; }
pre { white-space: pre-wrap; word-break: break-word; margin: .3rem 0; padding: .4rem .6rem; background: #8881; border-radius: 4px; }
.role { font-weight: 600; }
.ok { color: #11883b; } .fail { color: #c22; }
input.filter { padding: .3rem .5rem; width: 22rem; margin-bottom: .5rem; }
</style>
</head>
<body>
<h1>nlmx database</h1>
<p class="muted">{{.DBPath}} · {{.DBSize}} bytes · schema {{.Schema}} · generated {{.Generated}}</p>

<h2>State</h2>
<table>
<tr><th>meta</th><th>value</th></tr>
{{range .Meta}}<tr><td>{{.Key}}</td><td>{{.Value}}</td></tr>{{end}}
</table>
<table>
<tr><th>usage</th><th class="num">runs</th></tr>
{{range .Usage}}<tr><td>{{.Account}}</td><td class="num">{{.Count}}</td></tr>{{end}}
</table>
<details><summary>repositories ({{len .Repos}}) and affinity ({{len .Affinity}})</summary>
<table><tr><th>repo</th><th>account</th></tr>
{{range .Repos}}<tr><td>{{.Path}}</td><td>{{.Account}}</td></tr>{{end}}
</table>
<table><tr><th>topic</th><th>account</th></tr>
{{range .Affinity}}<tr><td>{{.Key}}</td><td>{{.Account}}</td></tr>{{end}}
</table>
</details>

<h2>Chats ({{len .Chats}})</h2>
<input class="filter" data-filter="chats" placeholder="filter chats: notebook, conversation, status, text">
<div id="chats">
{{range .Chats}}<details class="row">
<summary><span class="badge">{{if eq .Status "complete"}}<span class="ok">complete</span>{{else}}{{.Status}}{{end}}</span>
 {{.Updated}} · {{.Notebook}} / {{.Conversation}} · {{.Count}} messages · {{.Bytes}} bytes</summary>
{{range .Messages}}<pre><span class="role">{{.Role}}</span>: {{.Content}}</pre>{{end}}
<p class="muted">source: {{.Source}}</p>
</details>{{end}}
</div>

<h2>Logs ({{len .Logs}})</h2>
<input class="filter" data-filter="logs" placeholder="filter logs: repo, account, source, result">
<table id="logs">
<tr><th>ts</th><th>repo</th><th>account</th><th>source</th><th class="num">argc</th><th>attempts</th><th>result</th></tr>
{{range .Logs}}<tr><td>{{.TS}}</td><td>{{.Repo}}</td><td>{{.Account}}</td><td>{{.Source}}</td><td class="num">{{.Argc}}</td><td>{{.Attempts}}</td><td>{{.Result}}</td></tr>{{end}}
</table>

<script>
document.querySelectorAll('input.filter').forEach(function (input) {
  var root = document.getElementById(input.dataset.filter);
  var rows = root.querySelectorAll(input.dataset.filter === 'logs' ? 'tr' : 'details.row');
  input.addEventListener('input', function () {
    var needle = input.value.toLowerCase();
    rows.forEach(function (row) {
      row.style.display = row.textContent.toLowerCase().indexOf(needle) === -1 ? 'none' : '';
    });
  });
});
</script>
</body>
</html>
`

func renderHTML(view htmlView) ([]byte, error) {
	tmpl, err := template.New("db").Parse(htmlTemplate)
	if err != nil {
		return nil, err
	}
	var buf strings.Builder
	if err := tmpl.Execute(&buf, view); err != nil {
		return nil, err
	}
	return []byte(buf.String()), nil
}

func isDarwin() bool {
	return runtime.GOOS == "darwin"
}

func startDetached(cmd string, arg string) error {
	return exec.Command(cmd, arg).Start()
}
