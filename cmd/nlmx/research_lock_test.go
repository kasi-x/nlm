package main

import (
	"path/filepath"
	"testing"
	"time"
)

func TestResearchLimitEnv(t *testing.T) {
	t.Setenv("NLMX_RESEARCH_LIMIT", "")
	if got := researchLimit(); got != 1 {
		t.Fatalf("default limit = %d, want 1", got)
	}
	t.Setenv("NLMX_RESEARCH_LIMIT", "3")
	if got := researchLimit(); got != 3 {
		t.Fatalf("limit = %d, want 3", got)
	}
	t.Setenv("NLMX_RESEARCH_LIMIT", "0")
	if got := researchLimit(); got != 1 {
		t.Fatalf("zero limit = %d, want 1", got)
	}
}

func TestIsResearch(t *testing.T) {
	tests := []struct {
		args []string
		want bool
	}{
		{[]string{"research", "nb", "q"}, true},
		{[]string{"--mode", "deep", "research", "nb", "q"}, true},
		{[]string{"chat", "nb", "q"}, false},
		{[]string{"notebooks", "list"}, false},
		{[]string{"log"}, false},
	}
	for _, tc := range tests {
		if got := isResearch(tc.args); got != tc.want {
			t.Fatalf("isResearch(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestResearchSlotSerializesOne(t *testing.T) {
	dir := t.TempDir()
	release, err := acquireResearchSlot(dir, "iida", 1)
	if err != nil {
		t.Fatal(err)
	}
	acquired := make(chan struct{})
	go func() {
		release2, err := acquireResearchSlot(dir, "iida", 1)
		if err != nil {
			t.Error(err)
			return
		}
		close(acquired)
		release2()
	}()

	select {
	case <-acquired:
		t.Fatal("second slot acquired while the first was held")
	case <-time.After(150 * time.Millisecond):
	}
	release()
	select {
	case <-acquired:
	case <-time.After(5 * time.Second):
		t.Fatal("second slot never acquired after release")
	}
}

func TestResearchSlotLimitTwo(t *testing.T) {
	dir := t.TempDir()
	release1, err := acquireResearchSlot(dir, "ano", 2)
	if err != nil {
		t.Fatal(err)
	}
	release2, err := acquireResearchSlot(dir, "ano", 2)
	if err != nil {
		t.Fatal(err)
	}

	acquired := make(chan struct{})
	go func() {
		release3, err := acquireResearchSlot(dir, "ano", 2)
		if err != nil {
			t.Error(err)
			return
		}
		close(acquired)
		release3()
	}()
	select {
	case <-acquired:
		t.Fatal("third slot acquired while limit is two")
	case <-time.After(150 * time.Millisecond):
	}
	release1()
	select {
	case <-acquired:
	case <-time.After(5 * time.Second):
		t.Fatal("third slot never acquired after release")
	}
	release2()
}

func TestResearchSlotForOtherCommandsIsNoop(t *testing.T) {
	p := paths{StateDir: filepath.Join(t.TempDir(), "state")}
	release, err := researchSlotFor(p, "saitama", []string{"chat", "nb", "q"})
	if err != nil {
		t.Fatal(err)
	}
	release()
	if _, err := acquireResearchSlot(p.StateDir, "saitama", 1); err != nil {
		t.Fatalf("slot after noop release: %v", err)
	}
}
