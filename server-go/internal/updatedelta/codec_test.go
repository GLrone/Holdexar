package updatedelta

import (
	"bytes"
	"io"
	"math/rand"
	"testing"
)

func TestDictionaryRoundTrip(t *testing.T) {
	base := make([]byte, 3<<20)
	rand.New(rand.NewSource(1)).Read(base)
	target := append([]byte("new prefix"), base...)
	target[len(target)/2] ^= 1
	patch, err := Make(base, target)
	if err != nil {
		t.Fatal(err)
	}
	if len(patch) >= len(target)/10 {
		t.Fatalf("patch lost dictionary matches: %d bytes", len(patch))
	}
	size := int64(len(target))
	got, err := Apply(base, patch, size)
	if err != nil || !bytes.Equal(got, target) {
		t.Fatalf("round trip: len=%d err=%v", len(got), err)
	}

	var dec Decoder
	defer dec.Close()
	for i := 0; i < 2; i++ {
		src, err := dec.Reset(base, bytes.NewReader(patch))
		if err != nil {
			t.Fatal(err)
		}
		streamed, err := io.ReadAll(io.LimitReader(src, size+1))
		if err != nil || !bytes.Equal(streamed, target) {
			t.Fatalf("stream %d: len=%d err=%v", i, len(streamed), err)
		}
	}
	damaged := bytes.Clone(patch)
	damaged[len(damaged)-1] ^= 1
	for _, tc := range []struct {
		name        string
		base, patch []byte
		size        int64
	}{
		{"missing", base, nil, 0},
		{"wrong dictionary", make([]byte, len(base)), patch, size},
		{"truncated", base, patch[:len(patch)-1], size},
		{"damaged", base, damaged, size},
		{"extra frame", base, bytes.Repeat(patch, 2), size},
		{"too small", base, patch, size - 1},
		{"too large", base, patch, size + 1},
		{"negative", base, patch, -1},
		{"over limit", base, patch, MaxFileSize + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := Apply(tc.base, tc.patch, tc.size); err == nil || got != nil {
				t.Fatalf("invalid patch returned %d bytes, err=%v", len(got), err)
			}
		})
	}
}

func TestEmptyAndTinyFiles(t *testing.T) {
	for _, tc := range []struct{ base, target string }{{"a", ""}, {"", "b"}, {"a", "b"}} {
		patch, err := Make([]byte(tc.base), []byte(tc.target))
		if err != nil {
			t.Fatal(err)
		}
		got, err := Apply([]byte(tc.base), patch, int64(len(tc.target)))
		if err != nil || string(got) != tc.target {
			t.Fatalf("base %q target %q: got %q, err=%v", tc.base, tc.target, got, err)
		}
	}
}
