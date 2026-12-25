package humblechoice

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

type publicStatusError struct {
	code      int
	after     string
	challenge bool
}

func (e *publicStatusError) Error() string { return fmt.Sprintf("公开来源返回 HTTP %d", e.code) }

type fanCatalogUnavailable struct {
	error
	after string
}

func (e fanCatalogUnavailable) RetryAt(now time.Time) time.Time {
	const delay = 15 * time.Minute
	if seconds, err := strconv.ParseUint(e.after, 10, 32); err == nil {
		return now.Add(max(delay, time.Duration(seconds)*time.Second))
	}
	earliest := now.Add(delay)
	if deadline, err := http.ParseTime(e.after); err == nil && deadline.After(earliest) {
		return deadline
	}
	return earliest
}

func (s *Service) fanJSON(ctx context.Context, path string, limit int64) ([]byte, bool, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, fanBase+path, nil)
	if err != nil {
		return nil, false, err
	}
	r.Header.Set("User-Agent", "Holdexar")
	r.Header.Set("Accept", "application/json")
	raw, retry, err := s.readPublic(r, limit)
	if retry && ctx.Err() == nil {
		raw, retry, err = s.readPublic(r.Clone(ctx), limit)
	}
	return raw, retry, err
}

func (s *Service) fanCatalog(ctx context.Context) ([]byte, error) {
	raw, retry, err := s.fanJSON(ctx, "/api/algolia/bundles", 8<<20)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if status, ok := err.(*publicStatusError); ok {
		if !status.challenge && (status.code == http.StatusTooManyRequests || status.code/100 == 5) {
			return nil, fanCatalogUnavailable{err, status.after}
		}
	} else if retry {
		return nil, fanCatalogUnavailable{err, ""}
	}
	return raw, err
}
