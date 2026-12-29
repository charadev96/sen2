package config

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

const watchDebounce = 150 * time.Millisecond

// Watch monitors path for file changes and invokes onChange whenever a valid
// updated Config is loaded. Writes are debounced to coalesce atomic editor
// saves, and parse or read errors are passed to onErr without stopping the
// watcher. Watch blocks until ctx is canceled.
func Watch(ctx context.Context, path string, onChange func(Config), onErr func(error)) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve config path %q: %w", path, err)
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("create config watcher: %w", err)
	}
	defer watcher.Close()

	dir := filepath.Dir(absPath)
	base := filepath.Base(absPath)
	if err := watcher.Add(dir); err != nil {
		return fmt.Errorf("watch config dir %q: %w", dir, err)
	}

	lastRaw, _ := os.ReadFile(absPath)

	reloadCh := make(chan struct{}, 1)
	go func() {
		var (
			timer  *time.Timer
			fireCh <-chan time.Time
		)
		defer func() {
			if timer != nil {
				timer.Stop()
			}
		}()

		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-watcher.Events:
				if !ok {
					return
				}
				if filepath.Base(ev.Name) != base {
					continue
				}
				if !ev.Has(fsnotify.Write) && !ev.Has(fsnotify.Create) && !ev.Has(fsnotify.Rename) {
					continue
				}
				if timer == nil {
					timer = time.NewTimer(watchDebounce)
					fireCh = timer.C
				} else {
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(watchDebounce)
				}
			case <-fireCh:
				fireCh = nil
				timer = nil
				select {
				case reloadCh <- struct{}{}:
				default:
				}
			case werr, ok := <-watcher.Errors:
				if !ok {
					return
				}
				if onErr != nil {
					onErr(werr)
				}
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-reloadCh:
			raw, err := os.ReadFile(absPath)
			if err != nil {
				if onErr != nil {
					onErr(fmt.Errorf("read config %q: %w", path, err))
				}
				continue
			}
			if bytes.Equal(raw, lastRaw) {
				continue
			}
			cfg, err := Load(absPath)
			if err != nil {
				if onErr != nil {
					onErr(err)
				}
				continue
			}
			lastRaw = raw
			if onChange != nil {
				onChange(cfg)
			}
		}
	}
}
