package crawl

import (
	"fmt"
	"strings"
)

var planLabels = map[string]string{
	"missing":             "欠账补抓",
	"pool":                "监控队列",
	"discounts":           "折扣队列",
	"catalog":             "全部游戏目录",
	"specials":            "特惠榜回补",
	"specials_backfill":   "特惠榜回补",
	"repair":              "失败修复",
	"wishlist":            "愿望单抓取",
	"wishlist_only":       "愿望单抓取",
	"owned":               "已购游戏抓取",
	"manual":              "手动指定抓取",
	"scheduled":           "定时队列",
	"backfill":            "孤儿回补",
	"import":              "批量导入首爬",
	"fav_import":          "收藏导入首爬",
	"pool_add":            "加入监控首爬",
	"family_wishlist":     "家庭愿望单同步",
	"wishlist_sync":       "账号愿望单同步",
	"wishlist_sync_owned": "账号已购同步",
	"removed_retry":       "下架复查",
	"comingsoon_retry":    "即将推出重探",
	"free_promo_retry":    "免费促销重试",
	"catalog_restore":     "恢复监控首爬",
	"discovery_admit":     "自动发现首爬",
	"top100_backfill":     "热销榜回补",
	"popularnew_backfill": "热门新品回补",
	"comingsoon_backfill": "即将推出回补",
	"hb_backfill":         "Humble Choice 首爬",
	"bundle_apps":         "捆绑包内游戏首爬",
}

func resolvePlan(kind, scope string) (plan string, label string) {
	kind = strings.TrimSpace(kind)
	scope = strings.TrimSpace(scope)
	key := kind
	if key == "" || key == "manual" || key == "scheduled" {
		if scope != "" && scope != "appids" {
			key = scope
		} else if key == "" {
			key = scope
		}
	}
	if key == "" {
		return "", ""
	}
	if label, ok := planLabels[key]; ok {
		return key, label
	}
	return key, key
}

func resolveSpecPlan(spec Spec) (string, string) {
	scope := strings.TrimSpace(spec.Scope)
	kind := strings.TrimSpace(spec.Kind)
	plan, label := resolvePlan(kind, scope)
	if plan == "" {
		return resolvePlan("missing", "")
	}
	if plan == "specials" {
		return resolvePlan("specials_backfill", scope)
	}
	return plan, label
}

func cycleStagesPlannedText(specs []Spec) string {
	if len(specs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(specs))
	for _, spec := range specs {
		plan, label := resolveSpecPlan(spec)
		parts = append(parts, fmt.Sprintf("%s(%s)", label, plan))
	}
	return strings.Join(parts, ",")
}

func cycleStagesDoneText(specs []Spec) string {
	if len(specs) == 0 {
		return "无"
	}
	parts := make([]string, 0, len(specs))
	for _, spec := range specs {
		plan, label := resolveSpecPlan(spec)
		state, _ := spec.Execution["state"].(string)
		if state == "" {
			state = "pending"
		}
		parts = append(parts, fmt.Sprintf("%s(%s)=%s", label, plan, state))
	}
	return strings.Join(parts, ",")
}
