package humblechoice

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

type fanFeedTransport func(*http.Request) (*http.Response, error)

func (f fanFeedTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFanFeedRefreshAfterOutage(t *testing.T) {
	db, gate := humbleDB(t)
	now := time.Unix(100, 0)
	const listing = `[{"slug":"offer","type":"bundle","name":"Set","display_type":"bundle","available_valid_until":300,"bundle_tiers":[{"displayTotal":1,"price":{"USD":3},"products":[{"name":"Title","slug":"title","type":"game","drm":["steam"],"steamIdType":"app","steamId":123}]}]}]`
	var n int
	client := &http.Client{Transport: fanFeedTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != fanBase+"/api/algolia/bundles" || r.Header.Get("Accept") != "application/json" ||
			r.UserAgent() != "Holdexar" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected catalog request %s", r.URL.Path)
		}
		n++
		status, body := 200, listing
		switch n {
		case 2:
			status, body = 403, "forbidden"
		case 3:
			body = "<html>challenge</html>"
		case 4:
			status, body = 502, "bad gateway"
		case 5:
			body = strings.Replace(listing, `"USD":3`, `"USD":4`, 1)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	s := New(db, gate, Options{Client: client, Now: func() time.Time { return now }})
	ctx := t.Context()
	defer s.Close(ctx)
	check := func(wantCalls int, wantPrice float64, updated time.Time, wantErr bool) {
		t.Helper()
		_, err := s.SyncFanatical(ctx)
		if (err != nil) != wantErr || n != wantCalls {
			t.Fatalf("calls=%d err=%v", n, err)
		}
		current, err := s.stores["fanatical"].readStore(ctx, db)
		if err != nil || current.RefreshFailed != wantErr || len(current.Items) != 1 || len(current.Items[0].Tiers) != 1 ||
			current.Items[0].Tiers[0].Price != wantPrice || current.UpdatedAt != updated.UTC().Format(time.RFC3339) ||
			current.Items[0].UpdatedAt != current.UpdatedAt {
			t.Fatalf("snapshot=%+v err=%v", current, err)
		}
	}
	first := now
	check(1, 3, first, false)
	now = now.Add(time.Minute)
	check(2, 3, first, true)
	check(3, 3, first, true)
	check(5, 4, now, false)
}

func TestFanFeedRetryLimit(t *testing.T) {
	now := time.Date(2026, 10, 15, 1, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		status int
		header http.Header
		calls  int
		delay  time.Duration
	}{
		{0, nil, 2, 15 * time.Minute},
		{200, nil, 2, 15 * time.Minute},
		{401, nil, 1, 0},
		{403, http.Header{"Retry-After": {"1800"}}, 1, 0},
		{408, nil, 2, 0},
		{429, nil, 1, 15 * time.Minute},
		{429, http.Header{"Retry-After": {"25200"}}, 1, 7 * time.Hour},
		{500, nil, 1, 15 * time.Minute},
		{503, nil, 2, 15 * time.Minute},
		{503, http.Header{"Retry-After": {"180"}}, 1, 15 * time.Minute},
		{503, http.Header{"Retry-After": {now.Add(9 * time.Hour).Format(http.TimeFormat)}}, 1, 9 * time.Hour},
		{503, http.Header{"Cf-Mitigated": {"challenge"}}, 1, 0},
		{429, http.Header{"Cf-Mitigated": {"challenge"}}, 1, 0},
	} {
		n := 0
		client := &http.Client{Transport: fanFeedTransport(func(r *http.Request) (*http.Response, error) {
			n++
			switch tc.status {
			case 0:
				return nil, io.ErrUnexpectedEOF
			case 200:
				return &http.Response{StatusCode: 200, Body: io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))}, nil
			}
			return &http.Response{StatusCode: tc.status, Header: tc.header, Body: http.NoBody}, nil
		})}
		s := &Service{opts: Options{Client: client}}
		_, err := s.fanCatalog(t.Context())
		if err == nil || n != tc.calls {
			t.Errorf("status=%d calls=%d err=%v", tc.status, n, err)
		}
		var recovery interface{ RetryAt(time.Time) time.Time }
		if errors.As(err, &recovery) != (tc.delay > 0) || recovery != nil && !recovery.RetryAt(now).Equal(now.Add(tc.delay)) {
			t.Errorf("status=%d header=%v want delay %s err=%T", tc.status, tc.header, tc.delay, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	n := 0
	client := &http.Client{Transport: fanFeedTransport(func(r *http.Request) (*http.Response, error) {
		n++
		cancel()
		return nil, io.EOF
	})}
	s := &Service{opts: Options{Client: client}}
	if _, err := s.fanCatalog(ctx); !errors.Is(err, context.Canceled) || n != 1 {
		t.Errorf("calls=%d err=%v", n, err)
	}
}
