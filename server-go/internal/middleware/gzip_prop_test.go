package middleware

import (
	"bytes"
	"compress/gzip"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPropertyGZipThresholdPrecompressedSkipAndRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(17171, 1))
	mw := GZip{}.Middleware

	// 1. Precompressed extensions and MIMEs must NEVER be gzipped even when >= 500 bytes.
	exts := []string{".png", ".jpg", ".jpeg", ".webp", ".gif", ".ico", ".woff", ".woff2", ".zip", ".gz", ".br", ".zst"}
	for _, ext := range exts {
		payload := bytes.Repeat([]byte("A"), 2000)
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(payload)
		}))
		req := httptest.NewRequest(http.MethodGet, "/assets/file"+ext, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Header().Get("Content-Encoding") == "gzip" {
			t.Fatalf("precompressed extension %s must skip gzip", ext)
		}
		if !bytes.Equal(rec.Body.Bytes(), payload) {
			t.Fatalf("precompressed extension %s body altered", ext)
		}
	}

	// 2. image/svg+xml and text/plain / application/json >= gzipMinSize MUST compress and round-trip cleanly.
	for i := 0; i < 60; i++ {
		n := gzipMinSize + rng.IntN(4096)
		payload := make([]byte, n)
		for j := range payload {
			payload[j] = byte('a' + rng.IntN(26))
		}
		ct := "application/json"
		if i%2 == 0 {
			ct = "image/svg+xml"
		}
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", ct)
			_, _ = w.Write(payload)
		}))
		req := httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
		req.Header.Set("Accept-Encoding", "gzip, deflate")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("expected gzip for %s len=%d", ct, n)
		}
		if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
			t.Fatalf("missing Vary: Accept-Encoding header: %q", rec.Header().Get("Vary"))
		}
		gr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
		if err != nil {
			t.Fatalf("invalid gzip stream: %v", err)
		}
		decoded, err := io.ReadAll(gr)
		_ = gr.Close()
		if err != nil || !bytes.Equal(decoded, payload) {
			t.Fatalf("gzip round-trip mismatch: err=%v len=%d vs %d", err, len(decoded), len(payload))
		}
	}

	// 3. Payloads < gzipMinSize and text/event-stream must pass through uncompressed.
	for i := 0; i < 40; i++ {
		n := rng.IntN(gzipMinSize)
		payload := bytes.Repeat([]byte("x"), n)
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(payload)
		}))
		req := httptest.NewRequest(http.MethodGet, "/api/v1/small", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Header().Get("Content-Encoding") == "gzip" {
			t.Fatalf("small payload len=%d must not be gzipped", n)
		}
		if !bytes.Equal(rec.Body.Bytes(), payload) {
			t.Fatalf("small payload body altered")
		}
	}

	sseHandler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(bytes.Repeat([]byte("data: ok\n\n"), 200))
	}))
	sseReq := httptest.NewRequest(http.MethodGet, "/api/v1/events/stream", nil)
	sseReq.Header.Set("Accept-Encoding", "gzip")
	sseRec := httptest.NewRecorder()
	sseHandler.ServeHTTP(sseRec, sseReq)
	if sseRec.Header().Get("Content-Encoding") == "gzip" {
		t.Fatal("SSE stream must never be gzipped")
	}
}
