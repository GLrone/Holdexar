package plugins

import (
	"fmt"
	"strings"
	"time"

	"holdexar/server-go/internal/timeutil"
)

// 静态数据源只供观测，商品身份与价格合流由核心决定。

type DataSourceData struct {
	AppID        int64              `json:"appid,omitempty"`
	Region       string             `json:"region,omitempty"`
	Observations []DataSourcePoint  `json:"observations,omitempty"`
	Items        []DataSourceSeries `json:"items,omitempty"`
}

type DataSourceSeries struct {
	AppID        int64             `json:"appid"`
	Region       string            `json:"region"`
	Observations []DataSourcePoint `json:"observations"`
}

func (d *DataSourceData) ObservationsFor(appid int64, region string) (string, []DataSourcePoint) {
	if d == nil {
		return "", nil
	}
	for _, item := range d.Items {
		if item.AppID == appid && strings.EqualFold(item.Region, region) {
			return item.Region, item.Observations
		}
	}
	if d.AppID == appid && strings.EqualFold(d.Region, region) {
		return d.Region, d.Observations
	}
	return "", nil
}

type DataSourcePoint struct {
	Date           string `json:"date"`
	PriceMinor     *int64 `json:"priceMinor,omitempty"`
	CnyFen         *int64 `json:"cnyFen,omitempty"`
	ProductUnknown bool   `json:"productUnknown,omitempty"`
}

// maxDataSourceData 数据文件字节上限（与安装包上限一致）。
const maxDataSourceData = 256 << 10

// maxDataSourcePoints 单包观测条目上限（对齐合流写入器单批上限）。
const maxDataSourcePoints = 5000

func ValidateDataSourceData(raw []byte) (*DataSourceData, error) {
	if len(raw) > maxDataSourceData {
		return nil, fmt.Errorf("数据文件 %d 字节超过上限 %d", len(raw), maxDataSourceData)
	}
	var data DataSourceData
	if e := strictJSON(raw, &data); e != nil {
		return nil, fmt.Errorf("数据文件不是合法的观测集")
	}
	if len(data.Items) > 0 {
		if data.AppID != 0 || data.Region != "" || len(data.Observations) != 0 {
			return nil, fmt.Errorf("多游戏观测集不能同时顶层声明单游戏字段")
		}
		totalPoints := 0
		seenSeries := map[string]struct{}{}
		for i := range data.Items {
			item := &data.Items[i]
			if e := validateDataSourceSeries(&item.AppID, &item.Region, item.Observations); e != nil {
				return nil, e
			}
			key := fmt.Sprintf("%d:%s", item.AppID, item.Region)
			if _, dup := seenSeries[key]; dup {
				return nil, fmt.Errorf("数据文件存在重复的游戏地区组 %s", key)
			}
			seenSeries[key] = struct{}{}
			totalPoints += len(item.Observations)
			if totalPoints > maxDataSourcePoints {
				return nil, fmt.Errorf("数据文件观测 %d 条超过上限 %d", totalPoints, maxDataSourcePoints)
			}
		}
		data.AppID = data.Items[0].AppID
		data.Region = data.Items[0].Region
		data.Observations = data.Items[0].Observations
		return &data, nil
	}
	if e := validateDataSourceSeries(&data.AppID, &data.Region, data.Observations); e != nil {
		return nil, e
	}
	return &data, nil
}

func validateDataSourceSeries(appid *int64, region *string, observations []DataSourcePoint) error {
	if *appid <= 0 {
		return fmt.Errorf("数据文件缺少有效的游戏编号")
	}
	*region = strings.ToLower(strings.TrimSpace(*region))
	if *region == "" || len(*region) > 5 || strings.ToLower(*region) != *region {
		return fmt.Errorf("数据文件地区码不合法")
	}
	if len(observations) == 0 {
		return fmt.Errorf("数据文件不包含任何观测")
	}
	if len(observations) > maxDataSourcePoints {
		return fmt.Errorf("数据文件观测 %d 条超过上限 %d", len(observations), maxDataSourcePoints)
	}
	seen := map[string]struct{}{}
	beijing := timeutil.ZoneUTC8
	now := time.Now().In(beijing)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, beijing)
	for i := range observations {
		point := &observations[i]
		if _, dup := seen[point.Date]; dup {
			return fmt.Errorf("观测日期 %s 重复", point.Date)
		}
		seen[point.Date] = struct{}{}
		day, e := time.ParseInLocation("2006-01-02", point.Date, beijing)
		if e != nil {
			return fmt.Errorf("观测日期 %s 不是 YYYY-MM-DD", point.Date)
		}
		if day.After(today) {
			return fmt.Errorf("观测日期 %s 晚于当前时间", point.Date)
		}
		if point.PriceMinor == nil {
			return fmt.Errorf("观测 %s 缺少本币价格", point.Date)
		}
		if point.PriceMinor != nil && *point.PriceMinor <= 0 {
			return fmt.Errorf("观测 %s 价格必须为正数", point.Date)
		}
		if point.CnyFen != nil && *point.CnyFen <= 0 {
			return fmt.Errorf("观测 %s 折算价必须为正数", point.Date)
		}
	}
	return nil
}

const DataSourceMember = "observations.json"

// validateDataSourceManifest 数据源 kind 的清单约束：无网络投递面。
func (m Manifest) validateDataSourceManifest() error {
	if m.Endpoint != "" || len(m.Domains) != 0 || len(m.Headers) != 0 || m.Body != nil {
		return fmt.Errorf("数据源插件不携带网络投递面")
	}
	if len(m.ConfigSchema.Properties) != 0 || len(m.ConfigSchema.Required) != 0 {
		return fmt.Errorf("数据源插件不接受配置项")
	}
	return nil
}
