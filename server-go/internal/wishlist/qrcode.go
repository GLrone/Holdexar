package wishlist

import (
	"encoding/base64"
	"fmt"
	"strings"
)

type qrVersionSpec struct {
	version, totalCodewords, ecPerBlock, g1Blocks, g1Data, g2Blocks, g2Data int
	align                                                                   []int
}

// EC level M versions 1-9 fit up to 180 UTF-8 bytes in byte mode.
var qrVersions = []qrVersionSpec{
	{1, 26, 10, 1, 16, 0, 0, nil},
	{2, 44, 16, 1, 28, 0, 0, []int{6, 18}},
	{3, 70, 26, 1, 44, 0, 0, []int{6, 22}},
	{4, 100, 18, 2, 32, 0, 0, []int{6, 26}},
	{5, 134, 24, 2, 43, 0, 0, []int{6, 30}},
	{6, 172, 16, 4, 27, 0, 0, []int{6, 34}},
	{7, 196, 18, 4, 31, 0, 0, []int{6, 22, 38}},
	{8, 242, 22, 2, 38, 2, 39, []int{6, 24, 42}},
	{9, 292, 22, 3, 36, 2, 37, []int{6, 26, 46}},
}

func qrDataURL(text string) (string, error) {
	svg, err := encodeQRSVG(text)
	if err != nil {
		return "", err
	}
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg)), nil
}

func encodeQRSVG(text string) (string, error) {
	raw := []byte(text)
	if len(raw) == 0 {
		return "", fmt.Errorf("二维码内容不能为空")
	}
	var spec *qrVersionSpec
	for i := range qrVersions {
		capBytes := qrVersions[i].g1Blocks*qrVersions[i].g1Data + qrVersions[i].g2Blocks*qrVersions[i].g2Data
		if len(raw)+2 <= capBytes {
			spec = &qrVersions[i]
			break
		}
	}
	if spec == nil {
		return "", fmt.Errorf("二维码内容超出支持长度")
	}
	bits := encodeQRBytes(raw, spec.g1Blocks*qrVersions[spec.version-1].g1Data+spec.g2Blocks*spec.g2Data)
	codewords := interleaveQRBlocks(bits, *spec)
	modules := buildQRMatrix(codewords, *spec)
	size := len(modules)
	quiet := 4
	dim := size + quiet*2
	var path strings.Builder
	for r := 0; r < size; r++ {
		for c := 0; c < size; c++ {
			if modules[r][c] {
				fmt.Fprintf(&path, "M%d %dh1v1h-1z", c+quiet, r+quiet)
			}
		}
	}
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#ffffff"/><path fill="#111111" d="%s"/></svg>`, dim, dim, dim, dim, path.String()), nil
}

func encodeQRBytes(data []byte, dataCap int) []byte {
	var bits []byte
	pushBits := func(val, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, byte((val>>i)&1))
		}
	}
	pushBits(0b0100, 4)
	pushBits(len(data), 8)
	for _, b := range data {
		pushBits(int(b), 8)
	}
	maxBits := dataCap * 8
	for i := 0; i < 4 && len(bits) < maxBits; i++ {
		bits = append(bits, 0)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, 0)
	}
	out := make([]byte, 0, dataCap)
	for i := 0; i < len(bits); i += 8 {
		var v byte
		for j := 0; j < 8; j++ {
			v = (v << 1) | bits[i+j]
		}
		out = append(out, v)
	}
	pad := [2]byte{0xEC, 0x11}
	for idx := 0; len(out) < dataCap; idx++ {
		out = append(out, pad[idx%2])
	}
	return out
}

func interleaveQRBlocks(data []byte, spec qrVersionSpec) []byte {
	totalBlocks := spec.g1Blocks + spec.g2Blocks
	dataBlocks := make([][]byte, 0, totalBlocks)
	ecBlocks := make([][]byte, 0, totalBlocks)
	gen := rsGeneratorPoly(spec.ecPerBlock)
	pos := 0
	for i := 0; i < totalBlocks; i++ {
		sz := spec.g1Data
		if i >= spec.g1Blocks {
			sz = spec.g2Data
		}
		block := data[pos : pos+sz]
		pos += sz
		dataBlocks = append(dataBlocks, block)
		ecBlocks = append(ecBlocks, rsRemainder(block, gen))
	}
	out := make([]byte, 0, spec.totalCodewords)
	maxData := spec.g1Data
	if spec.g2Data > maxData {
		maxData = spec.g2Data
	}
	for i := 0; i < maxData; i++ {
		for _, b := range dataBlocks {
			if i < len(b) {
				out = append(out, b[i])
			}
		}
	}
	for i := 0; i < spec.ecPerBlock; i++ {
		for _, ec := range ecBlocks {
			out = append(out, ec[i])
		}
	}
	return out
}

func gfMul(x, y byte) byte {
	var r byte
	for i := 0; i < 8; i++ {
		if y&1 != 0 {
			r ^= x
		}
		hi := x & 0x80
		x <<= 1
		if hi != 0 {
			x ^= 0x1D
		}
		y >>= 1
	}
	return r
}

func rsGeneratorPoly(degree int) []byte {
	poly := []byte{1}
	root := byte(1)
	for i := 0; i < degree; i++ {
		next := make([]byte, len(poly)+1)
		for j, coef := range poly {
			next[j] ^= coef
			next[j+1] ^= gfMul(coef, root)
		}
		poly = next
		root = gfMul(root, 2)
	}
	return poly
}

func rsRemainder(data, gen []byte) []byte {
	ecLen := len(gen) - 1
	res := make([]byte, ecLen)
	for _, b := range data {
		factor := b ^ res[0]
		copy(res, res[1:])
		res[ecLen-1] = 0
		for j := 0; j < ecLen; j++ {
			res[j] ^= gfMul(gen[j+1], factor)
		}
	}
	return res
}

func buildQRMatrix(codewords []byte, spec qrVersionSpec) [][]bool {
	size := spec.version*4 + 17
	dark := make([][]bool, size)
	funcMask := make([][]bool, size)
	for r := 0; r < size; r++ {
		dark[r] = make([]bool, size)
		funcMask[r] = make([]bool, size)
	}
	setFunc := func(r, c int, v bool) {
		dark[r][c] = v
		funcMask[r][c] = true
	}
	drawFinder := func(r0, c0 int) {
		for dr := -1; dr <= 7; dr++ {
			for dc := -1; dc <= 7; dc++ {
				r, c := r0+dr, c0+dc
				if r < 0 || r >= size || c < 0 || c >= size {
					continue
				}
				on := dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6 &&
					(dr == 0 || dr == 6 || dc == 0 || dc == 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4))
				setFunc(r, c, on)
			}
		}
	}
	drawFinder(0, 0)
	drawFinder(0, size-7)
	drawFinder(size-7, 0)
	for i := 8; i < size-8; i++ {
		on := i%2 == 0
		setFunc(6, i, on)
		setFunc(i, 6, on)
	}
	setFunc(size-8, 8, true)
	for _, r0 := range spec.align {
		for _, c0 := range spec.align {
			if (r0 == 6 && c0 == 6) || (r0 == 6 && c0 == size-7) || (r0 == size-7 && c0 == 6) {
				continue
			}
			for dr := -2; dr <= 2; dr++ {
				for dc := -2; dc <= 2; dc++ {
					on := dr == -2 || dr == 2 || dc == -2 || dc == 2 || (dr == 0 && dc == 0)
					setFunc(r0+dr, c0+dc, on)
				}
			}
		}
	}
	for i := 0; i < 9; i++ {
		if i != 6 {
			funcMask[8][i] = true
			funcMask[i][8] = true
		}
	}
	for i := 0; i < 8; i++ {
		funcMask[8][size-1-i] = true
		funcMask[size-1-i][8] = true
	}
	if spec.version >= 7 {
		vBits := qrVersionBits(spec.version)
		for i := 0; i < 18; i++ {
			bit := ((vBits >> i) & 1) != 0
			a, b := size-11+i%3, i/3
			setFunc(a, b, bit)
			setFunc(b, a, bit)
		}
	}

	bitIdx := 0
	totalBits := len(codewords) * 8
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < size; vert++ {
			for j := 0; j < 2; j++ {
				c := right - j
				r := size - 1 - vert
				if ((right+1)&2) != 0 {
					r = vert
				}
				if !funcMask[r][c] && bitIdx < totalBits {
					dark[r][c] = ((codewords[bitIdx>>3] >> (7 - (bitIdx & 7))) & 1) != 0
					bitIdx++
				}
			}
		}
	}

	bestMask := 0
	bestScore := int(^uint(0) >> 1)
	var bestGrid [][]bool
	for mask := 0; mask < 8; mask++ {
		cand := make([][]bool, size)
		for r := 0; r < size; r++ {
			cand[r] = make([]bool, size)
			copy(cand[r], dark[r])
			for c := 0; c < size; c++ {
				if !funcMask[r][c] && qrMaskBit(mask, r, c) {
					cand[r][c] = !cand[r][c]
				}
			}
		}
		applyFormatBits(cand, mask)
		score := qrPenalty(cand)
		if score < bestScore {
			bestScore = score
			bestMask = mask
			bestGrid = cand
		}
	}
	_ = bestMask
	return bestGrid
}

func qrMaskBit(mask, r, c int) bool {
	switch mask {
	case 0:
		return (r+c)%2 == 0
	case 1:
		return r%2 == 0
	case 2:
		return c%3 == 0
	case 3:
		return (r+c)%3 == 0
	case 4:
		return (r/2+c/3)%2 == 0
	case 5:
		return (r*c)%2+(r*c)%3 == 0
	case 6:
		return ((r*c)%2+(r*c)%3)%2 == 0
	default:
		return ((r+c)%2+(r*c)%3)%2 == 0
	}
}

func qrFormatBits(mask int) int {
	// EC level M = 00 -> data = mask & 7
	data := mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ (((rem >> 9) & 1) * 0x537)
	}
	return ((data << 10) | rem) ^ 0x5412
}

func qrVersionBits(version int) int {
	rem := version
	for i := 0; i < 12; i++ {
		rem = (rem << 1) ^ (((rem >> 11) & 1) * 0x1F25)
	}
	return (version << 12) | rem
}

func applyFormatBits(grid [][]bool, mask int) {
	size := len(grid)
	bits := qrFormatBits(mask)
	for i := 0; i <= 5; i++ {
		grid[8][i] = ((bits >> i) & 1) != 0
	}
	grid[8][7] = ((bits >> 6) & 1) != 0
	grid[8][8] = ((bits >> 7) & 1) != 0
	grid[7][8] = ((bits >> 8) & 1) != 0
	for i := 9; i < 15; i++ {
		grid[14-i][8] = ((bits >> i) & 1) != 0
	}
	for i := 0; i < 8; i++ {
		grid[8][size-1-i] = ((bits >> i) & 1) != 0
	}
	for i := 8; i < 15; i++ {
		grid[size-15+i][8] = ((bits >> i) & 1) != 0
	}
}

func qrPenalty(grid [][]bool) int {
	size := len(grid)
	score := 0
	for r := 0; r < size; r++ {
		runColor := false
		runLen := 0
		for c := 0; c < size; c++ {
			if grid[r][c] == runColor {
				runLen++
				if runLen == 5 {
					score += 3
				} else if runLen > 5 {
					score++
				}
			} else {
				runColor = grid[r][c]
				runLen = 1
			}
		}
	}
	for c := 0; c < size; c++ {
		runColor := false
		runLen := 0
		for r := 0; r < size; r++ {
			if grid[r][c] == runColor {
				runLen++
				if runLen == 5 {
					score += 3
				} else if runLen > 5 {
					score++
				}
			} else {
				runColor = grid[r][c]
				runLen = 1
			}
		}
	}
	for r := 0; r < size-1; r++ {
		for c := 0; c < size-1; c++ {
			v := grid[r][c]
			if v == grid[r][c+1] && v == grid[r+1][c] && v == grid[r+1][c+1] {
				score += 3
			}
		}
	}
	return score
}
