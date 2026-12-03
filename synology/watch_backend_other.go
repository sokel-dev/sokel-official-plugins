//go:build !linux

package main

import (
	"os"

	"github.com/fsnotify/fsnotify"
)

type directoryWatcher struct {
	*fsnotify.Watcher
}

func newDirectoryWatcher() (*directoryWatcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	return &directoryWatcher{Watcher: w}, nil
}

func (w *directoryWatcher) add(path string, _ *os.File) error {
	return w.Add(path)
}
