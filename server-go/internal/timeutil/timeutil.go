package timeutil

import (
	"math"
	"sync"
	"time"
	_ "time/tzdata"
)

const (
	layoutMicro = "2006-01-02 15:04:05.000000"
	layoutSec   = "2006-01-02 15:04:05"
)

// 东八区 Location 按 zone 名缓存为单例；zone 名进入 time.String() 等输出不得改。
const east8Offset = 8 * 3600

var (
	Beijing     = time.FixedZone("Asia/Shanghai", east8Offset)
	ZoneBeijing = time.FixedZone("Beijing", east8Offset)
	ZoneUTC8    = time.FixedZone("UTC+8", east8Offset)
	ZoneCST     = time.FixedZone("CST", east8Offset)
)

var pacificLoc = sync.OnceValue(func() *time.Location {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil || loc == nil {
		return time.FixedZone("PST", -8*3600)
	}
	return loc
})

func Now() time.Time {
	return time.Now().In(Beijing)
}

func FormatMicro(t time.Time) string {
	return t.Format(layoutMicro)
}

func FormatSec(t time.Time) string {
	return t.Format(layoutSec)
}

func FormatRFC3339(t time.Time) string {
	return t.In(Beijing).Format(time.RFC3339)
}

func Pacific() *time.Location {
	return pacificLoc()
}

// ParseStored 按北京时间解析库内 naive datetime 或 RFC3339 时间文本。
func ParseStored(text string) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339Nano, text); err == nil {
		return t.In(Beijing), true
	}
	for _, layout := range []string{"2006-01-02 15:04:05.999999999", "2006-01-02T15:04:05.999999999"} {
		if t, err := time.ParseInLocation(layout, text, Beijing); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func FormatISO(text string) string {
	t, ok := ParseStored(text)
	if !ok {
		return text
	}
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02T15:04:05")
	}
	return t.Format("2006-01-02T15:04:05.000000")
}

func FormatISOPtr(v *string) *string {
	if v == nil {
		return nil
	}
	s := FormatISO(*v)
	return &s
}

// PyHours 按微秒整数先除 1e6 再除 3600，保持小时浮点舍入边界一致。
func PyHours(d time.Duration) float64 {
	return (float64(int64(d)/1000) / 1e6) / 3600.0
}

func RoundN(x float64, n int) float64 {
	p := math.Pow10(n)
	return math.RoundToEven(x*p) / p
}
