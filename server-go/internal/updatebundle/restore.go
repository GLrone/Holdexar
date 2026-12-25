// Package updatebundle reconstructs a single signed release in a fresh staging directory.
package updatebundle

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"holdexar/hostkit"
	"holdexar/server-go/internal/updatedelta"
)

const Format = "holdexar-delta-v1"

var versionName = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)

func Name(from, to string) string {
	if !versionName.MatchString(from) || !versionName.MatchString(to) || !hostkit.IsManagedVersionName(from) || !hostkit.IsManagedVersionName(to) || !hostkit.VersionGT(to, from) {
		return ""
	}
	return fmt.Sprintf("Holdexar-win64-v%s-from-v%s.hdelta", to, from)
}

// Source paths are derived from the final signed file list, never from the patch.
func sourcePath(rel, from, to string) string {
	prefix := "versions/" + to + "/"
	switch {
	case strings.HasPrefix(rel, prefix):
		return "versions/" + from + "/" + strings.TrimPrefix(rel, prefix)
	case rel == "Holdexar.exe":
		return "versions/" + from + "/Holdexar.exe"
	case rel == "updater/UpdateHost.exe":
		return rel
	}
	return ""
}

func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func readSized(r io.ReadCloser, size int64, b []byte) ([]byte, error) {
	defer r.Close()
	if size < 0 || size > updatedelta.MaxFileSize {
		return nil, errors.New("update entry too large")
	}
	if int64(cap(b)) <= size {
		b = make([]byte, size+1)
	} else {
		b = b[:size+1]
	}
	n, err := io.ReadFull(r, b)
	if int64(n) != size || (err != io.ErrUnexpectedEOF && err != io.EOF) {
		return nil, errors.New("update entry size or checksum mismatch")
	}
	return b[:n], nil
}

// ReadPatch verifies the exact bytes passed to Restore against the signed transfer.
func ReadPatch(path string, size int64, digest string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	data, err := readSized(f, size, nil)
	if err != nil || hash(data) != digest {
		return nil, errors.New("差量包校验失败")
	}
	return data, nil
}

func readEntry(f *zip.File, limit int64) ([]byte, error) {
	if f.UncompressedSize64 > uint64(limit) || !f.Mode().IsRegular() {
		return nil, errors.New("invalid update entry")
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	return readSized(r, int64(f.UncompressedSize64), nil)
}

type restoreBuffers struct {
	base, block []byte
	decoder     updatedelta.Decoder
}

func (b *restoreBuffers) copySized(dst io.Writer, src io.Reader, size int64) (int64, error) {
	n, err := io.CopyBuffer(dst, io.LimitReader(src, size), b.block)
	if err != nil {
		return 0, err
	}
	if _, err := io.ReadFull(src, b.block[:1]); n != size || err != io.EOF {
		return 0, errors.New("update output size or checksum mismatch")
	}
	return n, nil
}

func (b *restoreBuffers) restoreFile(root *os.Root, entry *zip.File, rel, from, to string, limit int64, w io.Writer) (int64, error) {
	if entry.UncompressedSize64 > uint64(limit) || !entry.Mode().IsRegular() {
		return 0, errors.New("invalid update entry")
	}
	r, err := entry.Open()
	if err != nil {
		return 0, err
	}
	defer r.Close()
	if entry.Comment == "" {
		return b.copySized(w, r, int64(entry.UncompressedSize64))
	}
	name := sourcePath(rel, from, to)
	if name == "" || len(entry.Comment) != 64 {
		return 0, errors.New("invalid base reference")
	}
	f, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		return 0, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return 0, errors.New("invalid source file")
	}
	base, err := readSized(f, info.Size(), b.base)
	if err != nil || hash(base) != entry.Comment {
		return 0, errors.New("installed file differs from patch base")
	}
	b.base = base
	if entry.UncompressedSize64 == 0 && entry.Comment == entry.Name {
		if _, err := b.copySized(io.Discard, r, 0); err != nil {
			return 0, err
		}
		if int64(len(base)) > limit {
			return 0, errors.New("file too large")
		}
		n, e := w.Write(base)
		return int64(n), e
	}
	var size uint32
	if entry.UncompressedSize64 < 5 || binary.Read(r, binary.LittleEndian, &size) != nil || int64(size) > limit {
		return 0, errors.New("invalid patch output size")
	}
	stream, err := b.decoder.Reset(base, r)
	if err != nil {
		return 0, err
	}
	return b.copySized(w, stream, int64(size))
}

// Restore only writes target paths authorized by the signed full-package manifest.
func Restore(ctx context.Context, root, dest, from, to string, files map[string]string, data []byte, limit int64) error {
	expected, ok := hostkit.ValidPayloadFiles(files)
	if !ok || Name(from, to) == "" || limit <= 0 {
		return errors.New("invalid update target")
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	if z.Comment != Name(from, to) || len(z.File) > len(expected) {
		return errors.New("different patch target")
	}
	entries := make(map[string]*zip.File, len(z.File))
	for _, f := range z.File {
		if len(f.Name) != 64 || entries[f.Name] != nil {
			return errors.New("invalid patch index")
		}
		entries[f.Name] = f
	}
	src, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := os.Mkdir(dest, 0755); err != nil {
		return err
	}
	out, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer out.Close()

	paths := slices.Sorted(maps.Keys(expected))
	for _, rel := range paths {
		if entries[expected[rel]] == nil {
			return errors.New("missing update entry")
		}
	}
	// Larger entries usually need the largest dictionary. Keep the original path order for ties.
	slices.SortStableFunc(paths, func(a, b string) int {
		return cmp.Compare(entries[expected[b]].UncompressedSize64, entries[expected[a]].UncompressedSize64)
	})
	buf := restoreBuffers{block: make([]byte, 128<<10)}
	defer buf.decoder.Close()
	type written struct {
		path string
		size int64
	}
	seen := map[string]written{}
	for _, rel := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		digest := expected[rel]
		name := filepath.FromSlash(rel)
		if err := out.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return err
		}
		dst, err := out.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		h := sha256.New()
		w := io.MultiWriter(dst, h)
		remaining := min(limit, updatedelta.MaxFileSize)
		var n int64
		if prev, ok := seen[digest]; ok {
			var srcFile *os.File
			srcFile, err = out.Open(prev.path)
			if err == nil {
				if prev.size > remaining {
					err = errors.New("restored files exceed limit")
				} else {
					n, err = buf.copySized(w, srcFile, prev.size)
				}
				srcFile.Close()
			}
		} else {
			n, err = buf.restoreFile(src, entries[digest], rel, from, to, remaining, w)
		}
		closeErr := dst.Close()
		if err != nil {
			return fmt.Errorf("reconstruct %s: %w", rel, err)
		}
		if closeErr != nil {
			return closeErr
		}
		if n > remaining || hex.EncodeToString(h.Sum(nil)) != digest {
			return errors.New("restored file failed verification")
		}
		limit -= n
		seen[digest] = written{name, n}
	}
	if len(seen) != len(entries) {
		return errors.New("unused update entry")
	}
	return ctx.Err()
}
