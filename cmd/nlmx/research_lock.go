package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// researchLimit returns how many research calls may run per account at once.
// The server rejects excess concurrent research starts with RESOURCE_EXHAUSTED,
// so nlmx queues them instead of spending quota on doomed calls.
func researchLimit() int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("NLMX_RESEARCH_LIMIT")))
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// isResearch reports whether the child arguments run a research job. Flags may
// precede the command, so a small window is scanned instead of args[0].
func isResearch(args []string) bool {
	for i, arg := range args {
		if i >= 4 {
			break
		}
		if arg == "research" {
			return true
		}
	}
	return false
}

// acquireResearchSlot blocks until one of the account's research slots is
// free. Locks are flock(2) files so the queue works across nlmx processes and
// a crashed holder releases its slot automatically.
func acquireResearchSlot(dir, account string, limit int) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if limit < 1 {
		limit = 1
	}
	if f, ok, err := tryResearchSlot(dir, account, limit); err != nil {
		return nil, err
	} else if ok {
		return researchRelease(f), nil
	}

	fmt.Fprintf(os.Stderr, "nlmx: %s: waiting for a research slot (limit %d)\n", account, limit)
	ticket, err := os.OpenFile(filepath.Join(dir, "research-"+account+".wait"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockBlocking(ticket); err != nil {
		ticket.Close()
		return nil, err
	}
	for {
		f, ok, err := tryResearchSlot(dir, account, limit)
		if err != nil {
			unlockFile(ticket)
			ticket.Close()
			return nil, err
		}
		if ok {
			unlockFile(ticket)
			ticket.Close()
			return researchRelease(f), nil
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func tryResearchSlot(dir, account string, limit int) (*os.File, bool, error) {
	for i := range limit {
		path := filepath.Join(dir, fmt.Sprintf("research-%s.%d.lock", account, i))
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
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

func researchRelease(f *os.File) func() {
	return func() {
		unlockFile(f)
		f.Close()
	}
}

// researchSlotFor acquires a slot only for research commands; other commands
// get a no-op release.
func researchSlotFor(p paths, account string, args []string) (func(), error) {
	if !isResearch(args) {
		return func() {}, nil
	}
	return acquireResearchSlot(p.StateDir, account, researchLimit())
}
