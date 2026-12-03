package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestDirectoryWatcherRetainsWatchesAfterClosingDirectoryHandles(t *testing.T) {
	root := t.TempDir()
	w, err := newDirectoryWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	files := make(map[string]bool)
	for _, name := range []string{"one", "two"} {
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		registerTestDirectory(t, w, path)
		files[filepath.Join(path, "report.txt")] = true
	}
	for name := range files {
		if err := os.WriteFile(name, []byte("report"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	timeout := time.After(3 * time.Second)
	for len(files) > 0 {
		select {
		case ev := <-w.Events:
			if ev.Has(fsnotify.Create) {
				delete(files, ev.Name)
			}
		case err := <-w.Errors:
			t.Fatal(err)
		case <-timeout:
			t.Fatalf("missing file creation events: %v", files)
		}
	}
}

func TestDirectoryWatcherReleasesMovedSubtree(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "reports")
	child := filepath.Join(target, "daily")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := newDirectoryWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	for _, path := range []string{root, target, child} {
		registerTestDirectory(t, w, path)
	}
	if err := os.Rename(target, filepath.Join(root, "archive")); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(3 * time.Second)
	for {
		select {
		case ev := <-w.Events:
			if ev.Name != target || !ev.Has(fsnotify.Rename) {
				continue
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			if len(w.paths) != 1 {
				t.Fatalf("expected just the parent watch after moving a subtree: %v", w.paths)
			}
			for _, path := range w.paths {
				if path != root {
					t.Fatalf("unexpected remaining watch path %q", path)
				}
			}
			return
		case err := <-w.Errors:
			t.Fatal(err)
		case <-timeout:
			t.Fatal("missing directory rename event")
		}
	}
}

func TestDirectoryWatcherKeepsReplacementDirectory(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "reports")
	child := filepath.Join(path, "monthly")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := newDirectoryWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	registerTestDirectory(t, w, path)
	registerTestDirectory(t, w, child)
	if err := os.Rename(path, filepath.Join(root, "archive")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	registerTestDirectory(t, w, path)
	target := filepath.Join(path, "report.txt")
	if err := os.WriteFile(target, []byte("report"), 0o644); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(3 * time.Second)
	for {
		select {
		case ev := <-w.Events:
			if ev.Name == target && ev.Has(fsnotify.Create) {
				w.mu.Lock()
				defer w.mu.Unlock()
				if len(w.paths) != 1 || w.paths[w.descriptors[path]] != path {
					t.Fatalf("expected only the replacement watch: %v", w.paths)
				}
				return
			}
		case err := <-w.Errors:
			t.Fatal(err)
		case <-timeout:
			t.Fatal("replacement watch did not report a file creation")
		}
	}
}

func registerTestDirectory(t *testing.T, w *directoryWatcher, path string) {
	t.Helper()
	dir, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := w.add(path, dir); err != nil {
		t.Fatal(err)
	}
}
