package main

import (
	"debug/pe"
	"encoding/binary"
	"flag"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"holdexar/hostkit"
)

var (
	peExts = map[string]bool{
		".exe": true, ".dll": true, ".pyd": true, ".sys": true,
		".cpl": true, ".ocx": true, ".drv": true, ".scr": true,
	}
	packerSections = []string{"upx", "aspack", "nsp", "petite", "themida", "vmp", "y0da", "npack"}
	runtimeAPIs    = map[string]bool{
		"virtualalloc": true, "virtualprotect": true, "writeprocessmemory": true, "createremotethread": true,
		"loadlibrarya": true, "loadlibraryw": true, "urldownloadtofilea": true, "urldownloadtofilew": true,
		"winexec": true, "shellexecutea": true, "shellexecutew": true,
	}
)

const highEntropyThreshold = 7.5

type peInspectResult struct {
	rel       string
	size      int64
	ok        bool
	errText   string
	bits      int
	subsystem uint16
	signed    bool
	hasVer    bool
	hasIcon   bool
	entropy   float64
	sections  []string
	apis      []string
	props     map[string]string
}

func shannonEntropy(data []byte) float64 {
	if len(data) == 0 {
		return 0
	}
	var counts [256]int
	for _, b := range data {
		counts[b]++
	}
	total := float64(len(data))
	var ent float64
	for _, c := range counts {
		if c == 0 {
			continue
		}
		p := float64(c) / total
		ent -= p * math.Log2(p)
	}
	return ent
}

// inspectPEResources 解析 PE 的 .rsrc 顶级资源目录，检测 RT_VERSION(16) 与 RT_GROUP_ICON(14)。
func inspectPEResources(f *pe.File) (hasVersion, hasIcon bool) {
	var rsrcRVA, rsrcSize uint32
	switch oh := f.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		if len(oh.DataDirectory) > pe.IMAGE_DIRECTORY_ENTRY_RESOURCE {
			rsrcRVA = oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_RESOURCE].VirtualAddress
			rsrcSize = oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_RESOURCE].Size
		}
	case *pe.OptionalHeader32:
		if len(oh.DataDirectory) > pe.IMAGE_DIRECTORY_ENTRY_RESOURCE {
			rsrcRVA = oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_RESOURCE].VirtualAddress
			rsrcSize = oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_RESOURCE].Size
		}
	}
	if rsrcRVA == 0 || rsrcSize < 16 {
		return false, false
	}
	var sec *pe.Section
	for _, s := range f.Sections {
		if rsrcRVA >= s.VirtualAddress && rsrcRVA < s.VirtualAddress+max(s.VirtualSize, s.Size) {
			sec = s
			break
		}
	}
	if sec == nil {
		return false, false
	}
	data, err := sec.Data()
	if err != nil {
		return false, false
	}
	off := int(rsrcRVA - sec.VirtualAddress)
	if off < 0 || off+16 > len(data) {
		return false, false
	}
	nNamed := int(binary.LittleEndian.Uint16(data[off+12 : off+14]))
	nID := int(binary.LittleEndian.Uint16(data[off+14 : off+16]))
	entryBase := off + 16
	for i := 0; i < nNamed+nID; i++ {
		eOff := entryBase + i*8
		if eOff+8 > len(data) {
			break
		}
		id := binary.LittleEndian.Uint32(data[eOff : eOff+4])
		if id == rtVersion {
			hasVersion = true
		}
		if id == rtGroupIcon {
			hasIcon = true
		}
	}
	return hasVersion, hasIcon
}

func inspectPEFile(fullPath, root string) peInspectResult {
	rel, err := filepath.Rel(root, fullPath)
	if err != nil {
		rel = fullPath
	}
	rel = filepath.ToSlash(rel)
	info, statErr := os.Stat(fullPath)
	res := peInspectResult{rel: rel}
	if statErr == nil {
		res.size = info.Size()
	}
	f, err := pe.Open(fullPath)
	if err != nil {
		res.errText = err.Error()
		return res
	}
	defer f.Close()

	res.ok = true
	switch oh := f.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		res.bits = 64
		res.subsystem = oh.Subsystem
		if len(oh.DataDirectory) > pe.IMAGE_DIRECTORY_ENTRY_SECURITY {
			sd := oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
			res.signed = sd.VirtualAddress > 0 && sd.Size > 0
		}
	case *pe.OptionalHeader32:
		res.bits = 32
		res.subsystem = oh.Subsystem
		if len(oh.DataDirectory) > pe.IMAGE_DIRECTORY_ENTRY_SECURITY {
			sd := oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
			res.signed = sd.VirtualAddress > 0 && sd.Size > 0
		}
	}
	res.hasVer, res.hasIcon = inspectPEResources(f)
	for _, s := range f.Sections {
		res.sections = append(res.sections, strings.TrimRight(s.Name, "\x00"))
		if raw, err := s.Data(); err == nil {
			if e := shannonEntropy(raw); e > res.entropy {
				res.entropy = e
			}
		}
	}
	if strings.EqualFold(filepath.Ext(fullPath), ".exe") {
		if syms, err := f.ImportedSymbols(); err == nil {
			seen := map[string]bool{}
			for _, sym := range syms {
				name, _, _ := strings.Cut(sym, ":")
				low := strings.ToLower(name)
				if runtimeAPIs[low] && !seen[low] {
					seen[low] = true
					res.apis = append(res.apis, low)
				}
			}
			sort.Strings(res.apis)
		}
		res.props = readPEVersionProperties(fullPath)
	}
	return res
}

func packerHits(sections []string) string {
	var hits []string
	for _, s := range sections {
		low := strings.ToLower(s)
		for _, p := range packerSections {
			if strings.Contains(low, p) {
				hits = append(hits, s)
				break
			}
		}
	}
	return strings.Join(hits, ",")
}

func verifyExpectedVersionProps(exes []peInspectResult, expectedVersion string) []string {
	if expectedVersion == "" {
		return nil
	}
	wantFileVer := numericVersionStr(expectedVersion)
	var errs []string
	for _, s := range exes {
		if !s.ok {
			errs = append(errs, fmt.Sprintf("%s: PE 解析失败", s.rel))
			continue
		}
		if !s.hasVer {
			errs = append(errs, fmt.Sprintf("%s: 缺少 RT_VERSION 资源", s.rel))
		}
		if !s.hasIcon {
			errs = append(errs, fmt.Sprintf("%s: 缺少 RT_GROUP_ICON 图标资源", s.rel))
		}
		if len(s.props) == 0 {
			continue
		}
		if s.props["ProductName"] != hostkit.AppName {
			errs = append(errs, fmt.Sprintf("%s: ProductName=%q 期望 %q", s.rel, s.props["ProductName"], hostkit.AppName))
		}
		if s.props["ProductVersion"] != expectedVersion {
			errs = append(errs, fmt.Sprintf("%s: ProductVersion=%q 期望 %q", s.rel, s.props["ProductVersion"], expectedVersion))
		}
		if s.props["FileVersion"] != wantFileVer {
			errs = append(errs, fmt.Sprintf("%s: FileVersion=%q 期望 %q", s.rel, s.props["FileVersion"], wantFileVer))
		}
		if s.props["CompanyName"] != peCompanyName {
			errs = append(errs, fmt.Sprintf("%s: CompanyName=%q 期望 %q", s.rel, s.props["CompanyName"], peCompanyName))
		}
	}
	return errs
}

func cmdCheckPE(args []string) int {
	flags := flag.NewFlagSet("check-pe", flag.ContinueOnError)
	dir := flags.String("dir", "", "待检目录（默认 release/build/Holdexar）")
	version := flags.String("version", "", "校验 EXE 版本资源必须匹配的目标版本号")
	allSections := flags.Bool("all-sections", false, "逐条列出 DLL/PYD")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	targetDir := *dir
	if targetDir == "" {
		root, err := findRepoRoot()
		if err != nil {
			fmt.Fprintf(os.Stderr, "[PE 体检] %v\n", err)
			return 1
		}
		targetDir = filepath.Join(root, "release", "build", hostkit.AppName)
	}
	absDir, err := filepath.Abs(targetDir)
	if err != nil || !dirExists(absDir) {
		fmt.Fprintf(os.Stderr, "[PE 体检] 目录不存在：%s\n", targetDir)
		return 1
	}

	var files []string
	_ = filepath.WalkDir(absDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if peExts[strings.ToLower(filepath.Ext(p))] {
			files = append(files, p)
		}
		return nil
	})
	sort.Strings(files)

	var stats, exes, libs, broken []peInspectResult
	for _, p := range files {
		s := inspectPEFile(p, absDir)
		stats = append(stats, s)
		if !s.ok {
			broken = append(broken, s)
		}
		if strings.HasSuffix(strings.ToLower(s.rel), ".exe") {
			exes = append(exes, s)
		} else {
			libs = append(libs, s)
		}
	}

	yesNo := func(b bool) string {
		if b {
			return "有"
		}
		return "无"
	}
	fmt.Printf("[PE 体检] %s\n", absDir)
	fmt.Printf("  扫描 %d 个 PE（EXE %d / DLL·PYD %d）\n\n", len(stats), len(exes), len(libs))
	fmt.Println("EXE")
	for _, s := range exes {
		if !s.ok {
			fmt.Printf("  %s  解析失败：%s\n", s.rel, s.errText)
			continue
		}
		pack := packerHits(s.sections)
		if pack == "" {
			pack = "无"
		}
		apis := strings.Join(s.apis, ", ")
		if apis == "" {
			apis = "无"
		}
		fmt.Printf("  %s\n      大小 %.1fMB  %d位  子系统 %d  签名 %s  版本资源 %s  图标 %s  最大节熵 %.2f\n      壳节名 %s  动态加载API %s\n",
			s.rel, float64(s.size)/1048576.0, s.bits, s.subsystem, yesNo(s.signed), yesNo(s.hasVer), yesNo(s.hasIcon), s.entropy, pack, apis)
	}

	signedLibs, verLibs, hotLibs := 0, 0, 0
	for _, s := range libs {
		if s.signed {
			signedLibs++
		}
		if s.hasVer {
			verLibs++
		}
		if s.entropy > highEntropyThreshold {
			hotLibs++
		}
	}
	fmt.Printf("\nDLL / PYD（%d 个）：有签名 %d  有版本资源 %d  高熵(>%.1f) %d\n", len(libs), signedLibs, verLibs, highEntropyThreshold, hotLibs)
	if *allSections {
		for _, s := range libs {
			fmt.Printf("  %s  %.1fMB  签名 %s  版本资源 %s  熵 %.2f\n", s.rel, float64(s.size)/1048576.0, yesNo(s.signed), yesNo(s.hasVer), s.entropy)
		}
	}

	verErrs := verifyExpectedVersionProps(exes, *version)
	if len(broken) > 0 || len(verErrs) > 0 {
		for _, e := range verErrs {
			fmt.Fprintf(os.Stderr, "  ✗ %s\n", e)
		}
		return 1
	}
	return 0
}
