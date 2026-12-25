package wishlist

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	qrViewBoxRe = regexp.MustCompile(`viewBox="0 0 (\d+) (\d+)"`)
	qrCellRe    = regexp.MustCompile(`M(\d+) (\d+)h1v1h-1z`)
)

func parseSVGQRMatrix(t *testing.T, svg string, expectedVersion int) [][]bool {
	t.Helper()
	vb := qrViewBoxRe.FindStringSubmatch(svg)
	if vb == nil || vb[1] != vb[2] {
		t.Fatalf("invalid or non-square viewBox in SVG: %q", svg)
	}
	dim, err := strconv.Atoi(vb[1])
	if err != nil {
		t.Fatalf("invalid viewBox dim: %v", err)
	}
	const quiet = 4
	expectedSize := 21 + (expectedVersion-1)*4
	size := dim - quiet*2
	if size != expectedSize {
		t.Fatalf("module grid size=%d, want %d (version %d, viewBox dim=%d)", size, expectedSize, expectedVersion, dim)
	}

	grid := make([][]bool, size)
	for r := range grid {
		grid[r] = make([]bool, size)
	}
	matches := qrCellRe.FindAllStringSubmatch(svg, -1)
	if len(matches) == 0 {
		t.Fatalf("SVG has no dark modules")
	}
	for _, m := range matches {
		x, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[2])
		if x < quiet || x >= dim-quiet || y < quiet || y >= dim-quiet {
			t.Fatalf("dark module (%d,%d) violates 4-module quiet zone (dim=%d)", x, y, dim)
		}
		grid[y-quiet][x-quiet] = true
	}
	return grid
}

func assertQRStructuralInvariants(t *testing.T, grid [][]bool, spec qrVersionSpec) {
	t.Helper()
	size := len(grid)
	if want := 21 + (spec.version-1)*4; size != want {
		t.Fatalf("version %d grid size=%d, want %d", spec.version, size, want)
	}

	// Three 7x7 finder patterns at TL, TR, BL and 1-module white separators.
	corners := [][2]int{{0, 0}, {0, size - 7}, {size - 7, 0}}
	for _, corner := range corners {
		r0, c0 := corner[0], corner[1]
		for dr := -1; dr <= 7; dr++ {
			for dc := -1; dc <= 7; dc++ {
				r, c := r0+dr, c0+dc
				if r < 0 || r >= size || c < 0 || c >= size {
					continue
				}
				want := dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6 &&
					(dr == 0 || dr == 6 || dc == 0 || dc == 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4))
				if grid[r][c] != want {
					t.Fatalf("version %d finder/separator mismatch at (%d,%d) corner (%d,%d): got=%v want=%v",
						spec.version, r, c, r0, c0, grid[r][c], want)
				}
			}
		}
	}

	// Timing patterns at row 6 and col 6 between separators.
	for i := 8; i < size-8; i++ {
		want := i%2 == 0
		if grid[6][i] != want {
			t.Fatalf("version %d horizontal timing mismatch at (6,%d): got=%v want=%v", spec.version, i, grid[6][i], want)
		}
		if grid[i][6] != want {
			t.Fatalf("version %d vertical timing mismatch at (%d,6): got=%v want=%v", spec.version, i, grid[i][6], want)
		}
	}

	// Fixed dark module at (size-8, 8).
	if !grid[size-8][8] {
		t.Fatalf("version %d missing dark module at (%d,8)", spec.version, size-8)
	}

	// 5x5 alignment patterns for versions 2..9.
	for _, r0 := range spec.align {
		for _, c0 := range spec.align {
			if (r0 == 6 && c0 == 6) || (r0 == 6 && c0 == size-7) || (r0 == size-7 && c0 == 6) {
				continue
			}
			for dr := -2; dr <= 2; dr++ {
				for dc := -2; dc <= 2; dc++ {
					want := dr == -2 || dr == 2 || dc == -2 || dc == 2 || (dr == 0 && dc == 0)
					if grid[r0+dr][c0+dc] != want {
						t.Fatalf("version %d alignment pattern mismatch at (%d,%d): got=%v want=%v",
							spec.version, r0+dr, c0+dc, grid[r0+dr][c0+dc], want)
					}
				}
			}
		}
	}

	// Format bits around TL and TR/BL must match one of the 8 valid EC-M masks identically in both copies.
	matchedMask := -1
	for mask := 0; mask < 8; mask++ {
		bits := qrFormatBits(mask)
		ok := true
		for i := 0; i <= 5; i++ {
			if grid[8][i] != (((bits >> i) & 1) != 0) {
				ok = false
			}
		}
		if grid[8][7] != (((bits >> 6) & 1) != 0) ||
			grid[8][8] != (((bits >> 7) & 1) != 0) ||
			grid[7][8] != (((bits >> 8) & 1) != 0) {
			ok = false
		}
		for i := 9; i < 15; i++ {
			if grid[14-i][8] != (((bits >> i) & 1) != 0) {
				ok = false
			}
		}
		for i := 0; i < 8; i++ {
			if grid[8][size-1-i] != (((bits >> i) & 1) != 0) {
				ok = false
			}
		}
		for i := 8; i < 15; i++ {
			if grid[size-15+i][8] != (((bits >> i) & 1) != 0) {
				ok = false
			}
		}
		if ok {
			matchedMask = mask
			break
		}
	}
	if matchedMask == -1 {
		t.Fatalf("version %d format information bits do not match any valid EC-M mask", spec.version)
	}
}

func TestQRCodeMatrixStructureAcrossVersions1To9(t *testing.T) {
	prevMax := 0
	for _, spec := range qrVersions {
		capBytes := spec.g1Blocks*spec.g1Data + spec.g2Blocks*spec.g2Data
		maxInput := capBytes - 2
		minInput := prevMax + 1
		prevMax = maxInput

		for _, length := range []int{minInput, maxInput} {
			t.Run(fmt.Sprintf("v%d_len%d", spec.version, length), func(t *testing.T) {
				payload := strings.Repeat("A", length)
				svg, err := encodeQRSVG(payload)
				if err != nil {
					t.Fatalf("encodeQRSVG(len=%d) failed: %v", length, err)
				}
				grid := parseSVGQRMatrix(t, svg, spec.version)
				assertQRStructuralInvariants(t, grid, spec)
			})
		}
	}
}

func TestQRCodeCapacityBoundariesAndDataURL(t *testing.T) {
	if _, err := encodeQRSVG(""); err == nil {
		t.Fatal("empty input must fail")
	}
	if _, err := qrDataURL(""); err == nil {
		t.Fatal("qrDataURL empty input must fail")
	}

	// Exact max capacity: 180 UTF-8 bytes fits version 9 (53x53).
	maxASCII := strings.Repeat("x", 180)
	svg, err := encodeQRSVG(maxASCII)
	if err != nil {
		t.Fatalf("180 ASCII bytes should fit version 9: %v", err)
	}
	grid := parseSVGQRMatrix(t, svg, 9)
	assertQRStructuralInvariants(t, grid, qrVersions[8])

	// 60 x 3-byte UTF-8 runes = 180 bytes -> fits version 9.
	maxUTF8 := strings.Repeat("中", 60)
	if len(maxUTF8) != 180 {
		t.Fatalf("unexpected byte length %d", len(maxUTF8))
	}
	svgUTF8, err := encodeQRSVG(maxUTF8)
	if err != nil {
		t.Fatalf("180 UTF-8 bytes should fit version 9: %v", err)
	}
	assertQRStructuralInvariants(t, parseSVGQRMatrix(t, svgUTF8, 9), qrVersions[8])

	dataURL, err := qrDataURL(maxASCII)
	if err != nil {
		t.Fatalf("qrDataURL(180) failed: %v", err)
	}
	const prefix = "data:image/svg+xml;base64,"
	if !strings.HasPrefix(dataURL, prefix) {
		t.Fatalf("unexpected data URL prefix: %q", dataURL)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, prefix))
	if err != nil || string(decoded) != svg {
		t.Fatalf("decoded data URL SVG mismatch (err=%v)", err)
	}

	// 181 ASCII bytes and 183 UTF-8 bytes must fail.
	if _, err := encodeQRSVG(strings.Repeat("x", 181)); err == nil {
		t.Fatal("181 ASCII bytes must exceed QR capacity")
	}
	if _, err := encodeQRSVG(strings.Repeat("中", 61)); err == nil {
		t.Fatal("183 UTF-8 bytes must exceed QR capacity")
	}
	if _, err := qrDataURL(strings.Repeat("x", 181)); err == nil {
		t.Fatal("qrDataURL(181) must fail")
	}
}
