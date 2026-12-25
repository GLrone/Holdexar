//go:build windows

package devwatch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const notifyChangeMask = windows.FILE_NOTIFY_CHANGE_FILE_NAME |
	windows.FILE_NOTIFY_CHANGE_DIR_NAME |
	windows.FILE_NOTIFY_CHANGE_LAST_WRITE |
	windows.FILE_NOTIFY_CHANGE_SIZE |
	windows.FILE_NOTIFY_CHANGE_CREATION

type dirWatcher struct {
	stopEvent windows.Handle
	events    chan struct{}

	mu       sync.Mutex
	stopping bool
	watched  map[string]bool
	wg       sync.WaitGroup
}

func startSourceWatcher(ctx context.Context, root string, _ io.Writer) (<-chan struct{}, func(), error) {
	cleanRoot := filepath.Clean(root)
	info, err := os.Stat(cleanRoot)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("源码监视目录不是文件夹：%s", cleanRoot)
	}

	stopEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, nil, err
	}

	w := &dirWatcher{
		stopEvent: stopEvent,
		events:    make(chan struct{}, 1),
		watched:   make(map[string]bool),
	}

	cleanupOnErr := func() {
		w.mu.Lock()
		w.stopping = true
		w.mu.Unlock()
		_ = windows.SetEvent(stopEvent)
		w.wg.Wait()
		_ = windows.CloseHandle(stopEvent)
	}

	if err := w.startDir(cleanRoot, false, true, true); err != nil {
		cleanupOnErr()
		return nil, nil, err
	}
	for _, t := range sourceTargets(cleanRoot) {
		st, err := os.Stat(t.dir)
		if err != nil || !st.IsDir() {
			continue
		}
		if err := w.startDir(t.dir, true, t.allowSQL, false); err != nil {
			cleanupOnErr()
			return nil, nil, err
		}
	}

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = windows.SetEvent(stopEvent)
		case <-done:
		}
	}()

	var closeOnce sync.Once
	stop := func() {
		closeOnce.Do(func() {
			close(done)
			cleanupOnErr()
		})
	}
	return w.events, stop, nil
}

func (w *dirWatcher) notify() {
	select {
	case w.events <- struct{}{}:
	default:
	}
}

func (w *dirWatcher) startDir(dir string, recursive, allowSQL, isRoot bool) error {
	key := strings.ToLower(filepath.Clean(dir))
	w.mu.Lock()
	if w.stopping || w.watched[key] {
		w.mu.Unlock()
		return nil
	}
	pathPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		w.mu.Unlock()
		return err
	}
	handle, err := windows.CreateFile(
		pathPtr,
		windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		w.mu.Unlock()
		return err
	}
	ioEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(handle)
		w.mu.Unlock()
		return err
	}
	w.watched[key] = true
	w.wg.Add(1)
	w.mu.Unlock()

	go func() {
		defer func() {
			_ = windows.CloseHandle(ioEvent)
			_ = windows.CloseHandle(handle)
			w.mu.Lock()
			delete(w.watched, key)
			w.mu.Unlock()
			w.wg.Done()
		}()
		buf := make([]byte, 64*1024)
		for {
			if err := windows.ResetEvent(ioEvent); err != nil {
				return
			}
			var ov windows.Overlapped
			ov.HEvent = ioEvent
			err := windows.ReadDirectoryChanges(handle, &buf[0], uint32(len(buf)), recursive, notifyChangeMask, nil, &ov, 0)
			if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
				w.notify()
				return
			}
			waitRes, err := windows.WaitForMultipleObjects([]windows.Handle{ioEvent, w.stopEvent}, false, windows.INFINITE)
			if err != nil || waitRes != windows.WAIT_OBJECT_0 {
				// Cancel overlapped I/O and wait for completion before buf/ov leave scope.
				_ = windows.CancelIoEx(handle, &ov)
				var dummy uint32
				_ = windows.GetOverlappedResult(handle, &ov, &dummy, true)
				return
			}
			var n uint32
			err = windows.GetOverlappedResult(handle, &ov, &n, true)
			if err != nil {
				if errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
					return
				}
				if errors.Is(err, windows.ERROR_NOTIFY_ENUM_DIR) {
					w.notify()
					continue
				}
				w.notify()
				return
			}
			if n == 0 {
				w.notify()
				continue
			}
			if w.handleNotifications(buf[:n], dir, allowSQL, isRoot) {
				w.notify()
			}
		}
	}()
	return nil
}

func (w *dirWatcher) handleNotifications(raw []byte, dir string, allowSQL, isRoot bool) bool {
	const headerSize = uint32(unsafe.Offsetof(windows.FileNotifyInformation{}.FileName))
	offset := uint32(0)
	triggered := false
	for {
		if offset+headerSize > uint32(len(raw)) {
			break
		}
		info := (*windows.FileNotifyInformation)(unsafe.Pointer(&raw[offset]))
		nameStart := offset + headerSize
		nameEnd := nameStart + info.FileNameLength
		if nameEnd > uint32(len(raw)) {
			break
		}
		var relName string
		if info.FileNameLength >= 2 {
			u16 := unsafe.Slice(&info.FileName, info.FileNameLength/2)
			relName = windows.UTF16ToString(u16)
		}
		if isRoot {
			if strings.EqualFold(relName, "go.mod") || strings.EqualFold(relName, "go.sum") {
				triggered = true
			} else if (info.Action == windows.FILE_ACTION_ADDED || info.Action == windows.FILE_ACTION_RENAMED_NEW_NAME) &&
				(strings.EqualFold(relName, "cmd") || strings.EqualFold(relName, "internal")) {
				sub := filepath.Join(dir, relName)
				if st, err := os.Stat(sub); err == nil && st.IsDir() {
					_ = w.startDir(sub, true, true, false)
					triggered = true
				}
			}
		} else if relName != "" && shouldWatchEvent(relName, info.Action, allowSQL) {
			triggered = true
		}
		if info.NextEntryOffset == 0 || offset+info.NextEntryOffset <= offset {
			break
		}
		offset += info.NextEntryOffset
	}
	return triggered
}

func shouldWatchEvent(relName string, action uint32, allowSQL bool) bool {
	if watchedSourceFile(relName, allowSQL) {
		return true
	}
	if action == windows.FILE_ACTION_MODIFIED {
		return false
	}
	return filepath.Ext(relName) == ""
}
