package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// nlmx keeps its durable state in one SQLite database
// (~/.nlm/nlmx.db, override NLMX_DB) instead of the two JSON files the
// Python wrapper used:
//
//	meta       default account, rotation cursor, unknown legacy keys
//	repo       repository path -> account
//	affinity   topic key -> account
//	usage      account -> successful runs
//	chat       conversation cache from ~/.nlm/chat-*.json (db import)
//	log        memo lines from ~/.nlm/logs/*.md (db import)
//
// The legacy files (~/.nlm/affinity.json, ~/.config/gx/repo-accounts.json)
// are imported once (PRAGMA user_version 0 -> 1) and then left untouched.
// They are never written again; deleting the DB re-imports them.
// Schema 2 adds chat/log; `nlmx db import` fills them from the loose files.
// Schema 3 adds the per-file import watermark so repeated imports skip files.
// Schema 4 adds run history and the conversation -> project (repo) links that
// make past chats reusable from the project that produced them.

const schemaVersion = 4

const schemaSQL = `
CREATE TABLE IF NOT EXISTS meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS repo (
	path       TEXT PRIMARY KEY,
	account    TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS affinity (
	key        TEXT PRIMARY KEY,
	account    TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS usage (
	account    TEXT PRIMARY KEY,
	count      INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS chat (
	conversation_id TEXT PRIMARY KEY,
	notebook_id     TEXT NOT NULL,
	status          TEXT,
	created_at      TEXT,
	updated_at      TEXT,
	messages        TEXT NOT NULL,
	source_path     TEXT NOT NULL,
	bytes           INTEGER NOT NULL DEFAULT 0,
	imported_at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS chat_notebook ON chat(notebook_id);
CREATE TABLE IF NOT EXISTS log (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	day         TEXT NOT NULL,
	ts          TEXT NOT NULL,
	repo        TEXT,
	root        TEXT,
	account     TEXT,
	source      TEXT,
	argc        INTEGER NOT NULL DEFAULT 0,
	attempts    TEXT,
	refresh     TEXT,
	result      TEXT,
	line        TEXT NOT NULL,
	imported_at INTEGER NOT NULL,
	UNIQUE(day, line)
);
CREATE INDEX IF NOT EXISTS log_ts ON log(ts);
CREATE TABLE IF NOT EXISTS file (
	path        TEXT PRIMARY KEY,
	mtime       INTEGER NOT NULL,
	size        INTEGER NOT NULL,
	imported_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS run (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	repo       TEXT NOT NULL,
	root       TEXT NOT NULL,
	account    TEXT,
	source     TEXT,
	mode       TEXT NOT NULL,
	args       TEXT NOT NULL,
	started_at TEXT NOT NULL,
	result     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS run_repo ON run(repo, id);
CREATE TABLE IF NOT EXISTS chat_project (
	conversation_id TEXT NOT NULL,
	notebook_id     TEXT NOT NULL,
	repo            TEXT NOT NULL,
	root            TEXT NOT NULL,
	account         TEXT,
	first_seen      INTEGER NOT NULL,
	last_seen       INTEGER NOT NULL,
	runs            INTEGER NOT NULL DEFAULT 1,
	PRIMARY KEY (conversation_id, repo)
);
`

type store struct {
	db *sql.DB
}

func (s *store) Close() error { return s.db.Close() }

func openDB(path string, create bool) (*store, error) {
	if create {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
	}
	u := url.URL{Scheme: "file", Path: path}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	if create {
		q.Add("_pragma", "journal_mode(WAL)")
	}
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	if create {
		if err := os.Chmod(path, 0600); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &store{db: db}, nil
}

// openState returns the live store plus the state snapshot. With create=false
// the database is only opened when it exists, and the legacy JSON files are
// read (without writing anything) otherwise.
func openState(p paths, accounts []string, create bool) (*store, state, repoConfig, error) {
	def := defaultAccount(accounts)
	if !create {
		if _, err := os.Stat(p.DB); errors.Is(err, os.ErrNotExist) {
			return nil, readLegacyState(p.LegacyState, accounts),
				readLegacyRepoConfig(p.LegacyRepo, accounts, def), nil
		} else if err != nil {
			return nil, state{}, repoConfig{}, err
		}
	}
	s, err := openDB(p.DB, create)
	if err != nil {
		return nil, state{}, repoConfig{}, err
	}
	if create {
		if err := s.ensureSchema(p, accounts, def); err != nil {
			s.Close()
			return nil, state{}, repoConfig{}, err
		}
	}
	st, cfg, err := s.load(accounts, def)
	if err != nil {
		s.Close()
		return nil, state{}, repoConfig{}, err
	}
	return s, st, cfg, nil
}

func (s *store) ensureSchema(p paths, accounts []string, def string) error {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version >= schemaVersion {
		return nil
	}
	if _, err := s.db.Exec(schemaSQL); err != nil {
		return err
	}
	if version == 0 {
		st := readLegacyState(p.LegacyState, accounts)
		cfg := readLegacyRepoConfig(p.LegacyRepo, accounts, def)
		if err := s.save(st, cfg); err != nil {
			return err
		}
		sources := []string{}
		for _, path := range []string{p.LegacyState, p.LegacyRepo} {
			if _, err := os.Stat(path); err == nil {
				sources = append(sources, path)
			}
		}
		if err := s.setMeta("migrated_from", strings.Join(sources, ",")); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion))
	return err
}

func (s *store) meta(key string) (string, bool, error) {
	var value string
	err := s.db.QueryRow("SELECT value FROM meta WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return value, err == nil, err
}

func (s *store) setMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *store) load(accounts []string, def string) (state, repoConfig, error) {
	st := newState(accounts)

	rows, err := s.db.Query("SELECT key, account FROM affinity")
	if err != nil {
		return st, repoConfig{}, err
	}
	for rows.Next() {
		var key, account string
		if err := rows.Scan(&key, &account); err != nil {
			rows.Close()
			return st, repoConfig{}, err
		}
		st.Affinity[key] = account
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, repoConfig{}, err
	}

	rows, err = s.db.Query("SELECT account, count FROM usage")
	if err != nil {
		return st, repoConfig{}, err
	}
	for rows.Next() {
		var account string
		var count int
		if err := rows.Scan(&account, &count); err != nil {
			rows.Close()
			return st, repoConfig{}, err
		}
		st.Usage[account] = count
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, repoConfig{}, err
	}

	if value, ok, err := s.meta("rotation"); err != nil {
		return st, repoConfig{}, err
	} else if ok {
		if rotation, err := strconv.Atoi(value); err == nil {
			st.Rotation = rotation
		}
	}

	cfg := repoConfig{Default: def, Repos: map[string]string{}, Extra: map[string]json.RawMessage{}}
	if value, ok, err := s.meta("default"); err != nil {
		return st, cfg, err
	} else if ok {
		cfg.Default = value
	}
	if value, ok, err := s.meta("repo_extra"); err != nil {
		return st, cfg, err
	} else if ok && value != "" {
		if err := json.Unmarshal([]byte(value), &cfg.Extra); err != nil {
			cfg.Extra = map[string]json.RawMessage{}
		}
	}

	rows, err = s.db.Query("SELECT path, account FROM repo")
	if err != nil {
		return st, cfg, err
	}
	for rows.Next() {
		var path, account string
		if err := rows.Scan(&path, &account); err != nil {
			rows.Close()
			return st, cfg, err
		}
		cfg.Repos[path] = account
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, cfg, err
	}
	normalizeRepoConfig(&cfg, accounts, def)
	return st, cfg, nil
}

func (s *store) save(st state, cfg repoConfig) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().Unix()
	extra := "{}"
	if len(cfg.Extra) > 0 {
		data, err := json.Marshal(cfg.Extra)
		if err != nil {
			return err
		}
		extra = string(data)
	}
	meta := map[string]string{
		"default":    cfg.Default,
		"rotation":   strconv.Itoa(st.Rotation),
		"repo_extra": extra,
	}
	for key, value := range meta {
		if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
			return err
		}
	}

	if _, err := tx.Exec("DELETE FROM repo"); err != nil {
		return err
	}
	repoStmt, err := tx.Prepare(`INSERT INTO repo (path, account, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET account = excluded.account, updated_at = excluded.updated_at`)
	if err != nil {
		return err
	}
	defer repoStmt.Close()
	for path, account := range cfg.Repos {
		if _, err := repoStmt.Exec(path, account, now); err != nil {
			return err
		}
	}

	affinityStmt, err := tx.Prepare(`INSERT INTO affinity (key, account, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET account = excluded.account, updated_at = excluded.updated_at`)
	if err != nil {
		return err
	}
	defer affinityStmt.Close()
	for key, account := range st.Affinity {
		if _, err := affinityStmt.Exec(key, account, now); err != nil {
			return err
		}
	}

	usageStmt, err := tx.Prepare(`INSERT INTO usage (account, count, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(account) DO UPDATE SET count = excluded.count, updated_at = excluded.updated_at`)
	if err != nil {
		return err
	}
	defer usageStmt.Close()
	for account, count := range st.Usage {
		if _, err := usageStmt.Exec(account, count, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// readLegacyState reads the pre-SQLite ~/.nlm/affinity.json snapshot.
func readLegacyState(path string, accounts []string) state {
	st := newState(accounts)
	data, err := os.ReadFile(path)
	if err != nil {
		return st
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return newState(accounts)
	}
	if st.Affinity == nil {
		st.Affinity = map[string]string{}
	}
	if st.Usage == nil {
		st.Usage = map[string]int{}
	}
	for _, a := range accounts {
		if _, ok := st.Usage[a]; !ok {
			st.Usage[a] = 0
		}
	}
	return st
}

// readLegacyRepoConfig reads the pre-SQLite ~/.config/gx/repo-accounts.json.
func readLegacyRepoConfig(path string, accounts []string, def string) repoConfig {
	cfg := repoConfig{Default: def, Repos: map[string]string{}, Extra: map[string]json.RawMessage{}}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			cfg = repoConfig{Repos: map[string]string{}, Extra: map[string]json.RawMessage{}}
		}
	}
	normalizeRepoConfig(&cfg, accounts, def)
	return cfg
}

func normalizeRepoConfig(cfg *repoConfig, accounts []string, def string) bool {
	changed := false
	set := make(map[string]bool, len(accounts))
	for _, a := range accounts {
		set[a] = true
	}
	if !set[cfg.Default] {
		cfg.Default = def
		changed = true
	}
	if cfg.Repos == nil {
		cfg.Repos = map[string]string{}
		changed = true
	}
	if cfg.Extra == nil {
		cfg.Extra = map[string]json.RawMessage{}
	}
	return changed
}

func cmdDB(rest []string, p paths, accounts []string) int {
	action := "show"
	if len(rest) > 0 {
		action = rest[0]
	}
	switch action {
	case "path":
		fmt.Println(p.DB)
		return 0
	case "show", "check", "vacuum", "import", "html":
	default:
		fmt.Fprintln(os.Stderr, "usage: nlmx db [path|check|vacuum|import|html]")
		return 2
	}

	s, st, cfg, err := openState(p, accounts, true)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nlmx: db: %v\n", err)
		return 1
	}
	defer s.Close()
	switch action {
	case "import":
		return cmdDBImport(s, p.NlmDir)
	case "html":
		return cmdDBHTML(s, p, rest[1:])
	}
	if action == "vacuum" {
		if _, err := s.db.Exec("VACUUM"); err != nil {
			fmt.Fprintf(os.Stderr, "nlmx: vacuum: %v\n", err)
			return 1
		}
	}
	if action == "check" {
		var verdict string
		if err := s.db.QueryRow("PRAGMA integrity_check").Scan(&verdict); err != nil {
			fmt.Fprintf(os.Stderr, "nlmx: integrity_check: %v\n", err)
			return 1
		}
		fmt.Printf("integrity: %s\n", verdict)
		if verdict != "ok" {
			return 1
		}
	}
	info, err := os.Stat(p.DB)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nlmx: db: %v\n", err)
		return 1
	}
	usage := make([]string, 0, len(accounts))
	for _, a := range accounts {
		usage = append(usage, fmt.Sprintf("%s=%d", a, st.Usage[a]))
	}
	counts := make(map[string]int)
	for _, table := range []string{"chat", "log", "run", "chat_project"} {
		var n int
		if err := s.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
			fmt.Fprintf(os.Stderr, "nlmx: db: %v\n", err)
			return 1
		}
		counts[table] = n
	}
	fmt.Printf("path: %s\n", p.DB)
	fmt.Printf("size: %d\n", info.Size())
	fmt.Printf("schema: %d\n", schemaVersion)
	fmt.Printf("default: %s\n", cfg.Default)
	fmt.Printf("repos: %d\n", len(cfg.Repos))
	fmt.Printf("affinity: %d\n", len(st.Affinity))
	fmt.Printf("usage: %s\n", strings.Join(usage, " "))
	fmt.Printf("chats: %d\n", counts["chat"])
	fmt.Printf("logs: %d\n", counts["log"])
	fmt.Printf("runs: %d\n", counts["run"])
	fmt.Printf("projects: %d\n", counts["chat_project"])
	return 0
}
