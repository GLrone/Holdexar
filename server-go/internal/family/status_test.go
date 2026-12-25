package family

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holdexar/server-go/internal/store"
)

type familyStatusResponse struct {
	MemberDetailsPending bool `json:"memberDetailsPending"`
	Members              []map[string]any
	Groups               []struct{ Members []map[string]any }
}

func statusServer(t *testing.T, s *Service) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	s.Register(mux)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func getFamilyStatus(t *testing.T, client *http.Client, url string) familyStatusResponse {
	t.Helper()
	resp, err := client.Get(url + "/api/v1/family/status")
	if err != nil {
		t.Fatalf("GET family status: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET family status: HTTP %d", resp.StatusCode)
	}
	var status familyStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func waitFamilyStatus(t *testing.T, client *http.Client, url string) familyStatusResponse {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		status := getFamilyStatus(t, client, url)
		if !status.MemberDetailsPending {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("healing did not settle: %+v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestFamilyStatusReturnsSnapshotBeforeHealingAndSharesOneFlight(t *testing.T) {
	const avatar = "https://avatars.fastly.steamstatic.com/hash_full.jpg"
	var profiles, summaries atomic.Int64
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		summaries.Add(1)
		if got := r.URL.Query().Get("steamids"); got != sidB {
			t.Errorf("unexpected country lookup for %q", got)
		}
		fmt.Fprintf(w, `{"response":{"players":[{"steamid":%q,"loccountrycode":"UA"}]}}`, sidB)
	}))
	t.Cleanup(upstream.Close)
	s, db := fixture(t, Options{
		APIKey:       func(context.Context) (string, error) { return "test-key", nil },
		SummariesURL: upstream.URL,
		Profile: func(ctx context.Context, sid string) (map[string]any, error) {
			profiles.Add(1)
			select {
			case <-release:
				return map[string]any{"persona_name": "Steam name", "avatar_url": avatar}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	})
	bound(t, db, sidA)
	bound(t, db, sidB)
	if _, err := db.Exec(`INSERT INTO family_groups(steamid,family_groupid,members_json,fetch_ok,member_count,updated_at) SELECT steam_id,'42',?,1,1,'2026-11-01' FROM steam_accounts`, packed([]map[string]any{{"steamid": sidB, "origin": "steam"}})); err != nil {
		t.Fatal(err)
	}
	server := statusServer(t, s)
	client := &http.Client{Timeout: 2 * time.Second}
	lease, err := s.gate.Acquire(context.Background(), store.PriorityInteractive)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Done()
	start := time.Now()
	status := getFamilyStatus(t, client, server.URL)
	if !status.MemberDetailsPending || len(status.Members) != 1 || status.Members[0]["personaName"] != "" {
		t.Fatalf("missing initial snapshot while upstream stalled: %+v", status)
	}
	t.Logf("HTTP 200 in %s before upstream release: pending=%t name=%q", time.Since(start), status.MemberDetailsPending, status.Members[0]["personaName"])
	t.Run("concurrent readers", func(t *testing.T) {
		for i := range 8 {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				if st := getFamilyStatus(t, client, server.URL); !st.MemberDetailsPending {
					t.Fatalf("lost active healing state: %+v", st)
				}
			})
		}
	})
	unblock()
	if status = getFamilyStatus(t, client, server.URL); !status.MemberDetailsPending || status.Members[0]["personaName"] != "" {
		t.Fatalf("expected the original snapshot while a writer had the gate: %+v", status)
	}
	lease.Done()
	status = waitFamilyStatus(t, client, server.URL)
	if len(status.Groups) != 2 {
		t.Fatalf("missing bound groups: %+v", status)
	}
	for _, group := range status.Groups {
		if len(group.Members) != 1 || group.Members[0]["personaName"] != "Steam name" || group.Members[0]["avatarUrl"] != avatar || group.Members[0]["region"] != "ua" || group.Members[0]["regionSource"] != "profile" {
			t.Fatalf("healed data did not reach both snapshots: %+v", status)
		}
	}
	if profiles.Load() != 1 || summaries.Load() != 1 {
		t.Fatalf("duplicated upstream work: profile=%d summaries=%d", profiles.Load(), summaries.Load())
	}
	t.Logf("HTTP 200 after one profile lookup and one country batch: pending=%t member=%v", status.MemberDetailsPending, status.Members[0])
}

func TestFamilyStatusCloseCancelsPendingUpstreamAndLeavesOriginalSnapshot(t *testing.T) {
	started, canceled := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(canceled)
	}))
	t.Cleanup(upstream.Close)
	s, db := fixture(t, Options{
		APIKey:       func(context.Context) (string, error) { return "test-key", nil },
		SummariesURL: upstream.URL,
		Profile: func(ctx context.Context, sid string) (map[string]any, error) {
			<-ctx.Done()
			return map[string]any{"persona_name": "Must not be saved"}, nil
		},
	})
	bound(t, db, sidA)
	if _, err := s.AddMember(context.Background(), sidB, "", "", sidA); err != nil {
		t.Fatal(err)
	}
	server := statusServer(t, s)
	client := &http.Client{Timeout: 2 * time.Second}
	if status := getFamilyStatus(t, client, server.URL); !status.MemberDetailsPending {
		t.Fatalf("no pending upstream operation: %+v", status)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("country lookup never started")
	}
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("outbound HTTP request was not canceled")
	}
	group, err := readGroup(ctx, db, sidA)
	if err != nil || group == nil || len(group.Members) != 1 || memberName(group.Members[0]) != "" || str(group.Members[0]["loccountrycode"]) != "" {
		t.Fatalf("close altered original members: %+v, %v", group, err)
	}
	t.Log("service close canceled country lookup and waited for member work; database member remained unchanged")
}

func TestFamilyStatusDebouncesUnresolvedMembersWithoutSkippingNewMembers(t *testing.T) {
	var callsA, callsB atomic.Int64
	s, db := fixture(t, Options{Profile: func(_ context.Context, sid string) (map[string]any, error) {
		if sid == sidA {
			callsA.Add(1)
		} else if sid == sidB {
			callsB.Add(1)
		}
		return nil, nil
	}})
	ctx := context.Background()
	bound(t, db, sidA)
	if _, err := s.AddMember(ctx, sidA, "", "", sidA); err != nil {
		t.Fatal(err)
	}
	server := statusServer(t, s)
	client := &http.Client{Timeout: 2 * time.Second}
	waitFamilyStatus(t, client, server.URL)
	if _, err := s.AddMember(ctx, sidB, "", "", sidA); err != nil {
		t.Fatal(err)
	}
	waitFamilyStatus(t, client, server.URL)
	if a, b := callsA.Load(), callsB.Load(); a != 1 || b != 1 {
		t.Fatalf("expected one attempt per member during the retry window: A=%d B=%d", a, b)
	}
}
