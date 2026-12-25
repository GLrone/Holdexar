package updatebundle

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"holdexar/hostkit"
	"holdexar/server-go/internal/updatedelta"
)

func index(archive *zip.ReadCloser) (map[string]*zip.File, error) {
	files := map[string]*zip.File{}
	for _, f := range archive.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rel, ok := strings.CutPrefix(f.Name, hostkit.AppName+"/")
		if !ok || !hostkit.ValidPayloadRelPath(rel) || files[rel] != nil {
			return nil, errors.New("invalid archive member")
		}
		files[rel] = f
	}
	return files, nil
}

func trustedSource(idx map[string]*zip.File) (string, map[string]string, error) {
	f := idx[hostkit.EmbeddedPayloadManifestRel]
	if f == nil {
		return "", nil, errors.New("missing signed source manifest")
	}
	raw, err := readEntry(f, 4<<20)
	if err != nil {
		return "", nil, err
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return "", nil, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return "", nil, errors.New("trailing source manifest data")
	}
	if ok, reason := hostkit.CheckManifestTrusted(m); !ok {
		return "", nil, errors.New(reason)
	}
	v, _ := m["version"].(string)
	files, ok := hostkit.ValidPayloadFiles(m["files"])
	if !ok || m["kind"] != hostkit.PayloadManifestKind || m["tag"] != "v"+v {
		return "", nil, errors.New("invalid source manifest")
	}
	return v, files, nil
}

// Build emits one entry per distinct target hash. Only signed source files can be reused.
func Build(source, target, to string, files map[string]string) (from string, patch []byte, err error) {
	files, ok := hostkit.ValidPayloadFiles(files)
	if !ok {
		return "", nil, errors.New("invalid target file list")
	}
	old, err := zip.OpenReader(source)
	if err != nil {
		return "", nil, err
	}
	defer old.Close()
	next, err := zip.OpenReader(target)
	if err != nil {
		return "", nil, err
	}
	defer next.Close()
	prior, err := index(old)
	if err != nil {
		return "", nil, err
	}
	current, err := index(next)
	if err != nil {
		return "", nil, err
	}
	from, baseHashes, err := trustedSource(prior)
	if err != nil {
		return "", nil, err
	}
	if Name(from, to) == "" || len(files) != len(current) {
		return "", nil, errors.New("invalid version pair or target index")
	}
	buf := new(bytes.Buffer)
	w := zip.NewWriter(buf)
	if err := w.SetComment(Name(from, to)); err != nil {
		return "", nil, err
	}
	seen := map[string]bool{}
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		digest := files[rel]
		if current[rel] == nil {
			return "", nil, errors.New("missing target file")
		}
		b, err := readEntry(current[rel], updatedelta.MaxFileSize)
		if err != nil || hash(b) != digest {
			return "", nil, fmt.Errorf("target mismatch: %s", rel)
		}
		if seen[digest] {
			continue
		}
		seen[digest] = true
		hdr := &zip.FileHeader{Name: digest, Method: zip.Deflate}
		name := sourcePath(rel, from, to)
		if oldHash, ok := baseHashes[name]; ok && (oldHash == digest || strings.HasSuffix(rel, ".exe")) {
			if prior[name] == nil {
				return "", nil, errors.New("missing source file")
			}
			base, e := readEntry(prior[name], updatedelta.MaxFileSize)
			if e != nil || hash(base) != oldHash {
				return "", nil, fmt.Errorf("source mismatch: %s", name)
			}
			if oldHash == digest {
				hdr.Method, hdr.Comment, b = zip.Store, oldHash, nil
			} else {
				diff, e := updatedelta.Make(base, b)
				if e != nil {
					return "", nil, e
				}
				if len(diff)+4 < int(current[rel].CompressedSize64) {
					hdr.Method, hdr.Comment = zip.Store, oldHash
					b = append(binary.LittleEndian.AppendUint32(nil, uint32(len(b))), diff...)
				}
			}
		}
		dst, e := w.CreateHeader(hdr)
		if e != nil {
			return "", nil, e
		}
		if _, e = dst.Write(b); e != nil {
			return "", nil, e
		}
	}
	if e := w.Close(); e != nil {
		return "", nil, e
	}
	return from, buf.Bytes(), nil
}
