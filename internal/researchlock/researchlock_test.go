package researchlock

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestLimitEnv(t *testing.T) {
	cases := map[string]int{"": 1, "2": 2, "0": 0, "-3": 0, "bogus": 1}
	for value, want := range cases {
		t.Setenv("NLMX_RESEARCH_LIMIT", value)
		if got := Limit(); got != want {
			t.Errorf("Limit() with %q = %d, want %d", value, got, want)
		}
	}
}

func TestKeyEnvOverride(t *testing.T) {
	t.Setenv("NLMX_RESEARCH_LOCK_KEY", "iida")
	if got := Key(); got != "iida" {
		t.Fatalf("Key() = %q, want iida", got)
	}
}

func TestAcquireSerializesOne(t *testing.T) {
	dir := t.TempDir()
	release, err := AcquireIn(dir, "iida", 1)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	acquired := make(chan func(), 1)
	go func() {
		r, err := AcquireIn(dir, "iida", 1)
		if err == nil {
			acquired <- r
		}
	}()
	select {
	case r := <-acquired:
		r()
		t.Fatal("second acquire did not wait")
	case <-time.After(150 * time.Millisecond):
	}
	release()
	select {
	case r := <-acquired:
		r()
	case <-time.After(2 * time.Second):
		t.Fatal("second acquire never proceeded")
	}
}

func TestAcquireLimitTwo(t *testing.T) {
	dir := t.TempDir()
	r1, err := AcquireIn(dir, "ano", 2)
	if err != nil {
		t.Fatalf("acquire 1: %v", err)
	}
	r2, err := AcquireIn(dir, "ano", 2)
	if err != nil {
		t.Fatalf("acquire 2: %v", err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	blocked := make(chan struct{})
	go func() {
		defer wg.Done()
		r, err := AcquireIn(dir, "ano", 2)
		if err != nil {
			return
		}
		close(blocked)
		r()
	}()
	select {
	case <-blocked:
		t.Fatal("third acquire did not wait")
	case <-time.After(150 * time.Millisecond):
	}
	r1()
	select {
	case <-blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("third acquire never proceeded")
	}
	r2()
	wg.Wait()
}

func TestAcquireZeroDisables(t *testing.T) {
	release, err := AcquireIn(t.TempDir(), "x", 0)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	release()
	if _, err := os.Stat(filepath.Join(Dir(), "research-x.0.lock")); err == nil {
		t.Fatal("limit 0 created a lock file")
	}
}
