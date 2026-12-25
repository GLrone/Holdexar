package events

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const CriticalMax = 256

const ProgressMax = 64

var progressTypes = map[string]bool{"crawl.progress": true}

// KV 用切片保持事件字段序列化键序。
type KV struct {
	Key string
	Val any
}

type Event struct {
	Type string
	Ts   float64
	Data []KV
}

func Now() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// AsSSE 渲染为 SSE event/data 帧，ts 置首且载荷含 "ts" 时覆盖事件时刻。
func (e *Event) AsSSE() string {
	tsVal := any(e.Ts)
	data := make([]KV, 0, len(e.Data)+1)
	for _, kv := range e.Data {
		if kv.Key == "ts" {
			tsVal = kv.Val
			continue
		}
		data = append(data, kv)
	}
	pairs := make([]KV, 0, len(data)+1)
	pairs = append(pairs, KV{Key: "ts", Val: tsVal})
	pairs = append(pairs, data...)
	return "event: " + e.Type + "\ndata: " + marshalSSE(pairs) + "\n\n"
}

func PyJSONString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}

func marshalSSE(v any) string {
	if pairs, ok := v.([]KV); ok {
		var b strings.Builder
		b.WriteByte('{')
		for i, kv := range pairs {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(PyJSONString(kv.Key))
			b.WriteString(": ")
			b.WriteString(marshalSSE(kv.Val))
		}
		b.WriteByte('}')
		return b.String()
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return PyJSONString(fmt.Sprint(v))
	}
	return strings.TrimSuffix(buf.String(), "\n")
}
