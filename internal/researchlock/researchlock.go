// Package researchlock serialises NotebookLM research runs per account.
//
// NotebookLM rejects a research start with RESOURCE_EXHAUSTED once an account
// already has the maximum number of concurrent runs. That is a concurrency
// cap, not quota depletion, so waiting is enough: callers queue on flock
// slots and retry instead of failing over to another account.
package researchlock

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmc/nlm/nlmauth"
)

const (
	limitEnv = "NLMX_RESEARCH_LIMIT"
	keyEnv   = "NLMX_RESEARCH_LOCK_KEY"
)

// Limit is the per-account concurrency cap. Unset or invalid means 1; 0
// disables queueing.
func Limit() int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(limitEnv)))
	if err != nil {
		return 1
	}
	if n < 0 {
		return 0
	}
	return n
}

// Key resolves the account a research run is charged to: an explicit
// NLMX_RESEARCH_LOCK_KEY (set by nlmx to the canonical account) wins,
// otherwise the active nlm identity.
func Key() string {
	if k := strings.TrimSpace(os.Getenv(keyEnv)); k != "" {
		return k
	}
	if name, err := nlmauth.CurrentIdentity(); err == nil && name != "" {
		return name
	}
	return nlmauth.DefaultIdentity
}

// Dir is where the slot and ticket locks live.
func Dir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "nlm-research")
	}
	return filepath.Join(home, ".nlm", "state")
}

// Acquire waits for a research slot for key and returns the release function.
// extra accounts (e.g. credentials injected by a wrapper) share the same
// filesystem locks.
func Acquire(key string) (func(), error) {
	return AcquireIn(Dir(), key, Limit())
}

// AcquireIn is Acquire with an explicit directory and limit (tests).
func AcquireIn(dir, key string, limit int) (func(), error) {
	if limit <= 0 {
		return func() {}, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	safe := safeKey(key)
	if f, ok, err := trySlots(dir, safe, limit); err != nil {
		return nil, err
	} else if ok {
		return releaser(f), nil
	}

	fmt.Fprintf(os.Stderr, "nlm: %s: waiting for a research slot (limit %d)\n", key, limit)
	ticket, err := os.OpenFile(filepath.Join(dir, "research-"+safe+".wait"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockBlocking(ticket); err != nil {
		ticket.Close()
		return nil, err
	}
	defer func() {
		unlockFile(ticket)
		ticket.Close()
	}()
	for {
		f, ok, err := trySlots(dir, safe, limit)
		if err != nil {
			return nil, err
		}
		if ok {
			return releaser(f), nil
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func trySlots(dir, safe string, limit int) (*os.File, bool, error) {
	for i := 0; i < limit; i++ {
		f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("research-%s.%d.lock", safe, i)), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, false, err
		}
		ok, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, false, err
		}
		if ok {
			return f, true, nil
		}
		f.Close()
	}
	return nil, false, nil
}

func releaser(f *os.File) func() {
	return func() {
		unlockFile(f)
		f.Close()
	}
}

func safeKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return "default"
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '.', r == '_', r == '-', r == '@':
			return r
		default:
			return '_'
		}
	}, key)
}
