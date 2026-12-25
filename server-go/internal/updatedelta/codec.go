package updatedelta

import (
	"errors"
	"io"
	"math/bits"

	"github.com/klauspost/compress/zstd"
)

const (
	MaxFileSize  = 128 << 20
	dictionaryID = 1
)

// Make compresses the new file using the original bytes as a raw dictionary.
func Make(base, target []byte) ([]byte, error) {
	if len(base) > MaxFileSize || len(target) > MaxFileSize {
		return nil, errors.New("delta file too large")
	}
	window := 1 << bits.Len(uint(max(zstd.MinWindowSize, len(base)+len(target))-1))
	enc, err := zstd.NewWriter(nil,
		zstd.WithEncoderDictRaw(dictionaryID, base),
		zstd.WithEncoderLevel(zstd.SpeedBestCompression),
		zstd.WithWindowSize(min(window, MaxFileSize)),
		zstd.WithEncoderConcurrency(1),
		zstd.WithZeroFrames(true),
	)
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	// Independent frames bound the streaming history and share the original dictionary.
	const frameSize = 2 << 20
	var patch []byte
	for len(target) > frameSize {
		patch = enc.EncodeAll(target[:frameSize], patch)
		target = target[frameSize:]
	}
	return enc.EncodeAll(target, patch), nil
}

// Apply reconstructs exactly size bytes. The caller verifies the signed file hashes.
func Apply(base, patch []byte, size int64) ([]byte, error) {
	if len(base) > MaxFileSize || len(patch) == 0 || size < 0 || size > MaxFileSize {
		return nil, errors.New("invalid delta size")
	}
	dec, err := zstd.NewReader(nil,
		zstd.WithDecoderDictRaw(dictionaryID, base),
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxMemory(MaxFileSize),
		zstd.WithDecodeAllCapLimit(true),
	)
	if err != nil {
		return nil, err
	}
	defer dec.Close()
	out, err := dec.DecodeAll(patch, make([]byte, 0, size))
	if err != nil {
		return nil, err
	}
	if int64(len(out)) != size {
		return nil, errors.New("delta output size mismatch")
	}
	return out, nil
}

// Decoder reuses the history window across files in one update.
type Decoder struct{ r *zstd.Decoder }

func (d *Decoder) Reset(base []byte, patch io.Reader) (io.Reader, error) {
	if len(base) > MaxFileSize {
		return nil, errors.New("delta file too large")
	}
	dict := zstd.WithDecoderDictRaw(dictionaryID, base)
	var err error
	if d.r == nil {
		d.r, err = zstd.NewReader(patch, dict, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(MaxFileSize), zstd.WithDecodeBuffersBelow(0))
	} else {
		err = d.r.ResetWithOptions(patch, dict)
	}
	return d.r, err
}

func (d *Decoder) Close() {
	if d.r != nil {
		d.r.Close()
	}
}
