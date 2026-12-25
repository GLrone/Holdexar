package humblechoice

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"holdexar/server-go/internal/httpx"
	"holdexar/server-go/internal/sched"
)

var monthlyMark = regexp.MustCompile(`^HB慈善包([0-9]{2})年(1[0-2]|[1-9])月包$`)

func historyPeriod(label string) string {
	m := monthlyMark.FindStringSubmatch(label)
	if m == nil {
		return ""
	}
	return fmt.Sprintf("20%s-%02s", m[1], m[2])
}

func (s *Service) historyCutoff(months int) string {
	if months <= 0 {
		return ""
	}
	now := s.opts.Now().In(sched.DefaultLoc)
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).AddDate(0, 1-months, 0).Format("2006-01")
}

type monthEdition struct {
	Period string `json:"period"`
	Games  []game `json:"games"`
}

func (s *Service) archive(ctx context.Context, months int) (map[string]any, error) {
	running := s.historyBusy.Load()
	st, err := s.state(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.readGames(ctx, "g.is_hb=1 AND g.hb_data IS NOT NULL")
	if err != nil {
		return nil, err
	}
	cutoff := s.historyCutoff(months)
	byPeriod := map[string][]game{}
	seen := map[string]map[int64]bool{}
	for _, g := range rows {
		for label := range strings.SplitSeq(g.labels, ",") {
			key := historyPeriod(strings.TrimSpace(label))
			if key == "" || key < cutoff {
				continue
			}
			if seen[key] == nil {
				seen[key] = map[int64]bool{}
			}
			if !seen[key][g.AppID] {
				byPeriod[key] = append(byPeriod[key], g)
				seen[key][g.AppID] = true
			}
		}
	}
	current := historyPeriod(monthLabel(month{Machine: st.Machine, Product: st.Product}))
	if current != "" && current >= cutoff && (len(st.PlatformGames) > 0 || len(st.UnresolvedGames) > 0) {
		byPeriod[current] = withOtherPlatforms(byPeriod[current], st)
	}
	monthEditions := make([]monthEdition, 0, len(byPeriod))
	for period, games := range byPeriod {
		monthEditions = append(monthEditions, monthEdition{period, games})
	}
	slices.SortFunc(monthEditions, func(a, b monthEdition) int { return strings.Compare(b.Period, a.Period) })
	return map[string]any{"months": monthEditions, "running": running || s.historyBusy.Load()}, nil
}

func (s *Service) historyHTTP(w http.ResponseWriter, r *http.Request) {
	months := 6
	var err error
	if q := r.URL.Query(); q.Has("months") {
		months, err = strconv.Atoi(q.Get("months"))
	}
	if err != nil || months < 0 || months > 24 {
		httpx.WriteValidationError(w, "请选择 1 至 24 个月，或用 0 查看全部")
		return
	}
	if r.Method == http.MethodPost {
		res, err := s.syncHistory(r.Context(), false, months)
		if err != nil {
			s.respond(w, nil, err)
			return
		}
		if res["ok"] != true {
			httpx.WriteJSON(w, http.StatusConflict, map[string]any{"detail": "请先启用 Humble Choice"})
			return
		}
	}
	result, err := s.archive(r.Context(), months)
	s.respond(w, result, err)
}
