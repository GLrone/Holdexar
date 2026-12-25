package httpx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func WriteJSON(w http.ResponseWriter, status int, payload any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		http.Error(w, "响应序列化失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}))
}

// WriteError 输出统一错误响应 {"detail": detail}。
func WriteError(w http.ResponseWriter, status int, detail string) {
	WriteJSON(w, status, map[string]string{"detail": detail})
}

// WriteValidationError 输出 422 参数校验错误 {"detail": detail}。
func WriteValidationError(w http.ResponseWriter, detail string) {
	WriteError(w, http.StatusUnprocessableEntity, detail)
}

func DetailNull() map[string]any {
	return map[string]any{"detail": nil}
}

func MethodNotAllowed(allow string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", allow)
		WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"detail": "Method Not Allowed"})
	}
}

func ParseIntParam(raw, field string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("参数 %s 必须为整数", field)
	}
	return n, nil
}

func DecodeJSONObject(w http.ResponseWriter, r *http.Request, limit int64) (map[string]any, error) {
	if r.Body == nil {
		return nil, fmt.Errorf("请求体不能为空")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.UseNumber()
	var fields map[string]any
	if err := dec.Decode(&fields); err != nil || fields == nil {
		return nil, fmt.Errorf("请求体必须为有效 JSON 对象")
	}
	return fields, nil
}

// DecodeJSON 严格解码单个 JSON 对象（拒绝未知字段与尾随数据）。
func DecodeJSON[T any](w http.ResponseWriter, r *http.Request, limit int64, dst *T) error {
	if r.Body == nil {
		return fmt.Errorf("请求体不能为空")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("请求体包含多余内容")
	}
	return nil
}

func QueryInt(q url.Values, field string, def int64, ge, le *int64) (int64, bool, error) {
	vals, ok := q[field]
	if !ok || len(vals) == 0 {
		return def, false, nil
	}
	n, err := strconv.ParseInt(strings.TrimSpace(vals[0]), 10, 64)
	if err != nil {
		return 0, true, fmt.Errorf("参数 %s 必须为整数", field)
	}
	if ge != nil && n < *ge {
		return 0, true, fmt.Errorf("参数 %s 不能小于 %d", field, *ge)
	}
	if le != nil && n > *le {
		return 0, true, fmt.Errorf("参数 %s 不能大于 %d", field, *le)
	}
	return n, true, nil
}
