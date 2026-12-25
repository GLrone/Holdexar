package proxypool

import (
	"context"
	"database/sql"

	"holdexar/server-go/internal/netenv"
)

// ResolveDomesticDirect 境内站点（SteamPY / SteamCici）出口：程序自己接管出网（路由策略非直连）
// 且本机没有 TUN 接管时改走国内直连；程序跟随本机网络时沿用通用解析。
func ResolveDomesticDirect(ctx context.Context, db *sql.DB, fallback func(context.Context) (string, error)) (string, error) {
	if !netenv.NetworkTakenOver(ctx) {
		var strategy string
		err := db.QueryRowContext(ctx, `SELECT COALESCE((SELECT json_extract(value_json,'$') FROM app_settings WHERE key='proxy.strategy'),'direct_only')`).Scan(&strategy)
		if err == nil && strategy != "" && strategy != "direct_only" {
			return "", nil
		}
	}
	if fallback == nil {
		return "", nil
	}
	return fallback(ctx)
}
