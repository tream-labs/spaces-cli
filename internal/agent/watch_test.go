package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotSkipsBuildOutputAndTemporaryFiles(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "src", "Main.kt"), "a")
	write(t, filepath.Join(root, "build", "Main.class"), "a")
	write(t, filepath.Join(root, "src", "node_modules", "x.js"), "a")
	write(t, filepath.Join(root, "src", ".Main.kt.swp"), "a")
	write(t, filepath.Join(root, "src", ".mutagen-temporary-123"), "a")

	files := snapshot([]string{root})

	if len(files) != 1 {
		t.Fatalf("want only src/Main.kt, got %v", files)
	}
	if _, ok := files[filepath.Join(root, "src", "Main.kt")]; !ok {
		t.Fatalf("src/Main.kt missing from %v", files)
	}
}

func TestSnapshotToleratesAMissingRootAndAcceptsAFile(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "application.yml")
	write(t, file, "a")

	files := snapshot([]string{filepath.Join(root, "not-there-yet"), file})

	if len(files) != 1 {
		t.Fatalf("got %v", files)
	}
}

func TestDiffSeesAddedRemovedAndModified(t *testing.T) {
	now := time.Now()
	before := map[string]stamp{"a": {now, 1}, "b": {now, 1}, "c": {now, 1}}
	after := map[string]stamp{"a": {now, 1}, "b": {now, 2}, "d": {now, 1}}

	example, count := diff(before, after)

	if count != 3 { // b modified, c removed, d added
		t.Errorf("count = %d, want 3", count)
	}
	if example != "b" {
		t.Errorf("example = %q, want the first changed path", example)
	}
	if _, none := diff(before, before); none != 0 {
		t.Errorf("identical snapshots differ by %d", none)
	}
}

func TestWatchReportsABurstOfChangesOnce(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "src", "A.kt"), "a")
	changes := make(chan string, 1)
	stop := make(chan struct{})
	defer close(stop)
	go watch([]string{root}, 20*time.Millisecond, changes, stop)
	time.Sleep(60 * time.Millisecond) // let it take its first snapshot

	for i, name := range []string{"B.kt", "C.kt", "D.kt"} {
		write(t, filepath.Join(root, "src", name), strings.Repeat("x", i+1))
		time.Sleep(5 * time.Millisecond)
	}

	select {
	case what := <-changes:
		if !strings.Contains(what, "and 2 more") {
			t.Errorf("want one report covering all three files, got %q", what)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no change reported")
	}
	select {
	case extra := <-changes:
		t.Errorf("unexpected second report: %q", extra)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestWatchIgnoresBuildOutput(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "src", "A.kt"), "a")
	changes := make(chan string, 1)
	stop := make(chan struct{})
	defer close(stop)
	go watch([]string{root}, 20*time.Millisecond, changes, stop)
	time.Sleep(60 * time.Millisecond)

	write(t, filepath.Join(root, "build", "A.class"), "compiled")

	select {
	case what := <-changes:
		t.Fatalf("a write to build/ must not count as a change, got %q", what)
	case <-time.After(200 * time.Millisecond):
	}
}
