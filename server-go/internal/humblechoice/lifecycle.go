package humblechoice

import (
	"context"
	"errors"
)

const ModuleEnabledKey = "module.humble_choice.enabled"

var ErrDisabled = errors.New("Humble Choice 每月合集功能已停用")

// SetEnabled 停用时经 slot 等待在途执行收尾。
func (s *Service) SetEnabled(ctx context.Context, enabled bool) error {
	if e := s.ctl.SetEnabled(ctx, s.db, s.gate, enabled); e != nil {
		return e
	}
	if !enabled {
		for _, slot := range []chan struct{}{s.slot, s.stores["hb"].slot} {
			select {
			case slot <- struct{}{}:
				<-slot
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		s.historyMu.Lock()
		cancel := s.historyCancel
		done := s.historyDone
		s.historyMu.Unlock()
		if cancel != nil {
			cancel()
		}
		if done != nil {
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	s.opts.Log("Humble Choice 功能状态已更新 │ 开启=%t", enabled)
	return nil
}

func (s *Service) State(ctx context.Context) (bool, bool, error) {
	enabled, e := s.ctl.Enabled(ctx, s.db)
	if e != nil {
		return false, false, e
	}
	return enabled, s.busy.Load() || s.historyBusy.Load() || len(s.stores["hb"].slot) > 0, nil
}

func (s *Service) moduleEnabled(ctx context.Context) (bool, error) {
	return s.ctl.Enabled(ctx, s.db)
}
