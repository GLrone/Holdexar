package main

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"holdexar/hostkit"
)

func TestPackZipBestDeflate(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, hostkit.AppName)
	if err := os.Mkdir(app, 0o755); err != nil {
		t.Fatal(err)
	}
	var data, best bytes.Buffer
	for i := range 2048 {
		fmt.Fprintf(&data, "item-%d=%d\n", i%101, i%43)
	}
	if err := os.WriteFile(filepath.Join(app, "快速上手.txt"), data.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := flate.NewWriter(&best, flate.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(dir, appZipName("1.0.0"))
	if code := cmdPackZip([]string{"--dir", app, "--out", out}); code != 0 {
		t.Fatalf("pack-zip exit %d", code)
	}
	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if len(zr.File) != 1 || zr.File[0].Name != hostkit.AppName+"/快速上手.txt" || zr.File[0].Method != zip.Deflate {
		t.Fatal("expected a single UTF-8 file compressed with Deflate")
	}
	if got := zr.File[0].CompressedSize64; got != uint64(best.Len()) {
		t.Fatalf("compressed size = %d, want BestCompression size %d", got, best.Len())
	}
}
