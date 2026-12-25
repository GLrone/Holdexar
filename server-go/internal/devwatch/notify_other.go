//go:build !windows

package devwatch

import (
	"context"
	"io"
	"time"
)

func startSourceWatcher(ctx context.Context, root string, _ io.Writer) (<-chan struct{}, func(), error) {
	lastStamp, err := statStamp(root)
	if err != nil {
		return nil, nil, err
	}
	events := make(chan struct{}, 1)
	stopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopCtx.Done():
				return
			case <-ticker.C:
				stamp, err := statStamp(root)
				if err != nil {
					continue
				}
				if stamp != lastStamp {
					lastStamp = stamp
					select {
					case events <- struct{}{}:
					default:
					}
				}
			}
		}
	}()
	stop := func() {
		cancel()
		<-done
	}
	return events, stop, nil
}
