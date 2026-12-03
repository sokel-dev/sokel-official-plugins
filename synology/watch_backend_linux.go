package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sys/unix"
)

const watchMask = unix.IN_ONLYDIR | unix.IN_CREATE | unix.IN_MODIFY | unix.IN_DELETE |
	unix.IN_MOVED_TO | unix.IN_MOVED_FROM | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF

type directoryWatcher struct {
	Events chan fsnotify.Event
	Errors chan error
	file   *os.File
	stop   chan struct{}
	done   chan struct{}

	mu          sync.Mutex
	paths       map[int32]string
	descriptors map[string]int32
}

func newDirectoryWatcher() (*directoryWatcher, error) {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, err
	}
	w := &directoryWatcher{
		Events:      make(chan fsnotify.Event),
		Errors:      make(chan error),
		file:        os.NewFile(uintptr(fd), "inotify"),
		stop:        make(chan struct{}),
		done:        make(chan struct{}),
		paths:       make(map[int32]string),
		descriptors: make(map[string]int32),
	}
	go w.readEvents()
	return w, nil
}

func (w *directoryWatcher) Close() error {
	close(w.stop)
	err := w.file.Close()
	<-w.done
	return err
}

func (w *directoryWatcher) add(path string, dir *os.File) error {
	// Register the directory opened through os.Root. inotify resolves this link
	// to the already opened inode, and keeps the watch after the caller closes dir.
	// Keep the configured path only as an event label.
	dirPath := fmt.Sprintf("/proc/self/fd/%d", dir.Fd())
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.control(func(fd int) error {
		descriptor, err := unix.InotifyAddWatch(fd, dirPath, watchMask)
		if err != nil {
			return err
		}
		wd := int32(descriptor)
		if _, exists := w.paths[wd]; exists {
			return nil
		}
		if _, replaced := w.descriptors[path]; replaced {
			// Retire the old inode's watch before assigning its label to a new
			// inode. This also discards self-removal events queued for the old one.
			err = w.removeTree(fd, path)
		}
		w.paths[wd] = path
		w.descriptors[path] = wd
		return err
	})
}

func (w *directoryWatcher) control(fn func(fd int) error) error {
	conn, err := w.file.SyscallConn()
	if err != nil {
		return err
	}
	var opErr error
	if err := conn.Control(func(fd uintptr) { opErr = fn(int(fd)) }); err != nil {
		return err
	}
	return opErr
}

func (w *directoryWatcher) readEvents() {
	defer close(w.done)
	defer close(w.Events)
	defer close(w.Errors)

	var buf [64 * 1024]byte
	for {
		n, err := w.file.Read(buf[:])
		if err != nil {
			if !errors.Is(err, os.ErrClosed) {
				w.report(err)
			}
			return
		}
		for raw := buf[:n]; len(raw) > 0; {
			if len(raw) < unix.SizeofInotifyEvent {
				w.report(errors.New("short inotify event header"))
				break
			}
			order := binary.NativeEndian
			size := order.Uint32(raw[12:16])
			if size > uint32(len(raw)-unix.SizeofInotifyEvent) {
				w.report(errors.New("short inotify event name"))
				break
			}
			end := unix.SizeofInotifyEvent + int(size)
			name, _, _ := bytes.Cut(raw[unix.SizeofInotifyEvent:end], []byte{0})
			ev, err := w.event(int32(order.Uint32(raw[0:4])), order.Uint32(raw[4:8]), string(name))
			raw = raw[end:]
			if err != nil {
				w.report(err)
			}
			if ev.Op != 0 {
				select {
				case w.Events <- ev:
				case <-w.stop:
					return
				}
			}
		}
	}
}

func (w *directoryWatcher) report(err error) {
	select {
	case w.Errors <- err:
	case <-w.stop:
	}
}

func (w *directoryWatcher) event(wd int32, mask uint32, entry string) (fsnotify.Event, error) {
	if mask&unix.IN_Q_OVERFLOW != 0 {
		return fsnotify.Event{}, fsnotify.ErrEventOverflow
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	path, exists := w.paths[wd]
	if !exists {
		return fsnotify.Event{}, nil
	}
	if mask&(unix.IN_IGNORED|unix.IN_UNMOUNT) != 0 {
		delete(w.paths, wd)
		delete(w.descriptors, path)
		return fsnotify.Event{}, nil
	}
	if entry != "" {
		path = filepath.Join(path, entry)
	}
	var op fsnotify.Op
	if mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0 {
		op |= fsnotify.Create
	}
	if mask&unix.IN_MODIFY != 0 {
		op |= fsnotify.Write
	}
	if mask&(unix.IN_DELETE|unix.IN_DELETE_SELF) != 0 {
		op |= fsnotify.Remove
	}
	if mask&(unix.IN_MOVED_FROM|unix.IN_MOVE_SELF) != 0 {
		op |= fsnotify.Rename
	}
	ev := fsnotify.Event{Name: path, Op: op}
	if mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) != 0 ||
		mask&unix.IN_ISDIR != 0 && mask&(unix.IN_MOVED_FROM|unix.IN_DELETE) != 0 {
		return ev, w.control(func(fd int) error { return w.removeTree(fd, path) })
	}
	return ev, nil
}

// Called with mu held. A moved-out subtree's watches must be removed even
// when only its top-level directory receives a rename event.
func (w *directoryWatcher) removeTree(fd int, path string) error {
	prefix := strings.TrimSuffix(path, string(filepath.Separator)) + string(filepath.Separator)
	var firstErr error
	for wd, name := range w.paths {
		if name != path && !strings.HasPrefix(name, prefix) {
			continue
		}
		delete(w.paths, wd)
		delete(w.descriptors, name)
		_, err := unix.InotifyRmWatch(fd, uint32(wd))
		// The kernel may already have dropped this watch if its directory was deleted.
		if err != nil && !errors.Is(err, unix.EINVAL) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
