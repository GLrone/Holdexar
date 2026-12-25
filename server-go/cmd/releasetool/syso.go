package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"unicode/utf16"

	"holdexar/hostkit"
)

const (
	rtIcon      uint32 = 3
	rtGroupIcon uint32 = 14
	rtVersion   uint32 = 16
	rtManifest  uint32 = 24
	langEnUS    uint32 = 0x0409
)

type peRoleMeta struct {
	description      string
	internalName     string
	originalFilename string
	includeManifest  bool
}

var peRoleTable = map[string]peRoleMeta{
	"windowhost": {
		description:      hostkit.AppName + " Desktop",
		internalName:     hostkit.AppName,
		originalFilename: hostkit.AppName + ".exe",
		includeManifest:  true,
	},
	"serverd": {
		description:      hostkit.AppName + " Local Service",
		internalName:     "serverd",
		originalFilename: "serverd.exe",
		includeManifest:  false,
	},
	"updatehost": {
		description:      hostkit.AppName + " Update Host",
		internalName:     "UpdateHost",
		originalFilename: "UpdateHost.exe",
		includeManifest:  true,
	},
}

const (
	peCompanyName    = hostkit.AppName + " Contributors"
	peLegalCopyright = "Copyright (c) " + hostkit.AppName + " contributors. Licensed under GPL-3.0."
)

var digitsRE = regexp.MustCompile(`\d+`)

func numericVersion(text string) [4]uint16 {
	var out [4]uint16
	for i, s := range digitsRE.FindAllString(text, 4) {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			n = 0
		}
		if n > 0xFFFF {
			n = 0xFFFF
		}
		out[i] = uint16(n)
	}
	return out
}

func numericVersionStr(text string) string {
	v := numericVersion(text)
	return fmt.Sprintf("%d.%d.%d.%d", v[0], v[1], v[2], v[3])
}

type resItem struct {
	typeID uint32
	resID  uint32
	langID uint32
	data   []byte
}

func parseICO(raw []byte) (groupData []byte, icons [][]byte, err error) {
	if len(raw) < 6 {
		return nil, nil, errors.New("ICO 文件头不完整")
	}
	reserved := binary.LittleEndian.Uint16(raw[0:2])
	typ := binary.LittleEndian.Uint16(raw[2:4])
	count := int(binary.LittleEndian.Uint16(raw[4:6]))
	if reserved != 0 || typ != 1 || count <= 0 {
		return nil, nil, errors.New("ICO 文件头格式非法")
	}
	dirEnd := 6 + count*16
	if len(raw) < dirEnd {
		return nil, nil, errors.New("ICO 目录项截断")
	}
	var grp bytes.Buffer
	_ = binary.Write(&grp, binary.LittleEndian, uint16(0))
	_ = binary.Write(&grp, binary.LittleEndian, uint16(1))
	_ = binary.Write(&grp, binary.LittleEndian, uint16(count))

	icons = make([][]byte, 0, count)
	for i := 0; i < count; i++ {
		off := 6 + i*16
		entry := raw[off : off+16]
		size := int(binary.LittleEndian.Uint32(entry[8:12]))
		imgOff := int(binary.LittleEndian.Uint32(entry[12:16]))
		if size <= 0 || imgOff < dirEnd || imgOff+size > len(raw) {
			return nil, nil, fmt.Errorf("ICO 第 %d 项偏移越界", i)
		}
		img := make([]byte, size)
		copy(img, raw[imgOff:imgOff+size])
		icons = append(icons, img)
		grp.Write(entry[0:12])
		_ = binary.Write(&grp, binary.LittleEndian, uint16(i+1))
	}
	return grp.Bytes(), icons, nil
}

func utf16ZBytes(s string) []byte {
	words := utf16.Encode([]rune(s))
	out := make([]byte, (len(words)+1)*2)
	for i, w := range words {
		binary.LittleEndian.PutUint16(out[i*2:], w)
	}
	return out
}

func align4(buf *bytes.Buffer) {
	for buf.Len()%4 != 0 {
		buf.WriteByte(0)
	}
}

func buildVersionBlock(key string, wType uint16, value []byte, valueWords uint16, children [][]byte) []byte {
	var body bytes.Buffer
	// 占位：wLength(2) + wValueLength(2) + wType(2)
	body.Write([]byte{0, 0, 0, 0, 0, 0})
	body.Write(utf16ZBytes(key))
	align4(&body)
	if len(value) > 0 {
		body.Write(value)
	}
	if len(children) > 0 {
		align4(&body)
		for idx, child := range children {
			if idx > 0 {
				align4(&body)
			}
			body.Write(child)
		}
	}
	out := body.Bytes()
	binary.LittleEndian.PutUint16(out[0:2], uint16(len(out)))
	binary.LittleEndian.PutUint16(out[2:4], valueWords)
	binary.LittleEndian.PutUint16(out[4:6], wType)
	return out
}

func buildVersionInfoBytes(version string, meta peRoleMeta) []byte {
	v := numericVersion(version)
	fileVerMS := (uint32(v[0]) << 16) | uint32(v[1])
	fileVerLS := (uint32(v[2]) << 16) | uint32(v[3])

	var ffi bytes.Buffer
	for _, field := range []uint32{
		0xFEEF04BD, // dwSignature
		0x00010000, // dwStrucVersion
		fileVerMS,
		fileVerLS,
		fileVerMS,
		fileVerLS,
		0x0000003F, // dwFileFlagsMask
		0x00000000, // dwFileFlags
		0x00040004, // VOS_NT_WINDOWS32
		0x00000001, // VFT_APP
		0x00000000, // dwFileSubtype
		0x00000000, // dwFileDateMS
		0x00000000, // dwFileDateLS
	} {
		_ = binary.Write(&ffi, binary.LittleEndian, field)
	}

	kvPairs := [][2]string{
		{"CompanyName", peCompanyName},
		{"FileDescription", meta.description},
		{"FileVersion", numericVersionStr(version)},
		{"InternalName", meta.internalName},
		{"LegalCopyright", peLegalCopyright},
		{"OriginalFilename", meta.originalFilename},
		{"ProductName", hostkit.AppName},
		{"ProductVersion", version},
	}
	var stringEntries [][]byte
	for _, kv := range kvPairs {
		valBytes := utf16ZBytes(kv[1])
		stringEntries = append(stringEntries, buildVersionBlock(kv[0], 1, valBytes, uint16(len(valBytes)/2), nil))
	}
	stringTable := buildVersionBlock("040904B0", 1, nil, 0, stringEntries)
	stringFileInfo := buildVersionBlock("StringFileInfo", 1, nil, 0, [][]byte{stringTable})

	var transVal bytes.Buffer
	_ = binary.Write(&transVal, binary.LittleEndian, uint16(0x0409))
	_ = binary.Write(&transVal, binary.LittleEndian, uint16(0x04B0))
	varNode := buildVersionBlock("Translation", 0, transVal.Bytes(), uint16(transVal.Len()), nil)
	varFileInfo := buildVersionBlock("VarFileInfo", 0, nil, 0, [][]byte{varNode})

	return buildVersionBlock("VS_VERSION_INFO", 0, ffi.Bytes(), uint16(ffi.Len()), [][]byte{stringFileInfo, varFileInfo})
}

const appManifestXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity version="1.0.0.0" processorArchitecture="amd64" name="Holdexar" type="win32"/>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security>
      <requestedPrivileges>
        <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
      </requestedPrivileges>
    </security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2,PerMonitor</dpiAwareness>
    </windowsSettings>
  </application>
</assembly>
`

// buildRsrcCOFF 生成 amd64 COFF .syso 目标文件，含 .rsrc 三级目录与 ADDR32NB 重定位项。
func buildRsrcCOFF(items []resItem) []byte {
	type idGroup struct {
		resID uint32
		items []resItem
	}
	type typeGroup struct {
		typeID uint32
		ids    []idGroup
	}

	sorted := append([]resItem(nil), items...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].typeID != sorted[j].typeID {
			return sorted[i].typeID < sorted[j].typeID
		}
		if sorted[i].resID != sorted[j].resID {
			return sorted[i].resID < sorted[j].resID
		}
		return sorted[i].langID < sorted[j].langID
	})

	var tree []typeGroup
	for _, it := range sorted {
		if len(tree) == 0 || tree[len(tree)-1].typeID != it.typeID {
			tree = append(tree, typeGroup{typeID: it.typeID})
		}
		tg := &tree[len(tree)-1]
		if len(tg.ids) == 0 || tg.ids[len(tg.ids)-1].resID != it.resID {
			tg.ids = append(tg.ids, idGroup{resID: it.resID})
		}
		ig := &tg.ids[len(tg.ids)-1]
		ig.items = append(ig.items, it)
	}

	// 计算 .rsrc 内各区偏移：L1 目录 -> L2 目录 -> L3 目录 -> DataEntries -> 载荷数据
	offset := uint32(16 + len(tree)*8)
	l2Off := make([]uint32, len(tree))
	for i, tg := range tree {
		l2Off[i] = offset
		offset += uint32(16 + len(tg.ids)*8)
	}
	l3Off := make([][]uint32, len(tree))
	for i, tg := range tree {
		l3Off[i] = make([]uint32, len(tg.ids))
		for j, ig := range tg.ids {
			l3Off[i][j] = offset
			offset += uint32(16 + len(ig.items)*8)
		}
	}
	dataEntryOff := make([][][]uint32, len(tree))
	var relocOffsets []uint32
	for i, tg := range tree {
		dataEntryOff[i] = make([][]uint32, len(tg.ids))
		for j, ig := range tg.ids {
			dataEntryOff[i][j] = make([]uint32, len(ig.items))
			for k := range ig.items {
				dataEntryOff[i][j][k] = offset
				relocOffsets = append(relocOffsets, offset)
				offset += 16
			}
		}
	}
	payloadOff := make([][][]uint32, len(tree))
	for i, tg := range tree {
		payloadOff[i] = make([][]uint32, len(tg.ids))
		for j, ig := range tg.ids {
			payloadOff[i][j] = make([]uint32, len(ig.items))
			for k, it := range ig.items {
				for offset%4 != 0 {
					offset++
				}
				payloadOff[i][j][k] = offset
				offset += uint32(len(it.data))
			}
		}
	}

	var rsrc bytes.Buffer
	writeDirHeader := func(n int) {
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0)) // Characteristics
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0)) // TimeDateStamp
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // MajorVersion
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // MinorVersion
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // NumberOfNamedEntries
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(n)) // NumberOfIdEntries
	}

	writeDirHeader(len(tree))
	for i, tg := range tree {
		_ = binary.Write(&rsrc, binary.LittleEndian, tg.typeID)
		_ = binary.Write(&rsrc, binary.LittleEndian, l2Off[i]|0x80000000)
	}
	for i, tg := range tree {
		writeDirHeader(len(tg.ids))
		for j, ig := range tg.ids {
			_ = binary.Write(&rsrc, binary.LittleEndian, ig.resID)
			_ = binary.Write(&rsrc, binary.LittleEndian, l3Off[i][j]|0x80000000)
		}
	}
	for i, tg := range tree {
		for j, ig := range tg.ids {
			writeDirHeader(len(ig.items))
			for k, it := range ig.items {
				_ = binary.Write(&rsrc, binary.LittleEndian, it.langID)
				_ = binary.Write(&rsrc, binary.LittleEndian, dataEntryOff[i][j][k])
			}
		}
	}
	for i, tg := range tree {
		for j, ig := range tg.ids {
			for k, it := range ig.items {
				_ = binary.Write(&rsrc, binary.LittleEndian, payloadOff[i][j][k])
				_ = binary.Write(&rsrc, binary.LittleEndian, uint32(len(it.data)))
				_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0))
				_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0))
			}
		}
	}
	for _, tg := range tree {
		for _, ig := range tg.ids {
			for _, it := range ig.items {
				align4(&rsrc)
				rsrc.Write(it.data)
			}
		}
	}
	align4(&rsrc)

	rsrcBytes := rsrc.Bytes()
	const coffHeaderSize = 20
	const secHeaderSize = 40
	rawDataPtr := uint32(coffHeaderSize + secHeaderSize)
	relocPtr := rawDataPtr + uint32(len(rsrcBytes))
	symTablePtr := relocPtr + uint32(len(relocOffsets)*10)

	var obj bytes.Buffer
	// COFF File Header (20 bytes)
	_ = binary.Write(&obj, binary.LittleEndian, uint16(0x8664)) // IMAGE_FILE_MACHINE_AMD64
	_ = binary.Write(&obj, binary.LittleEndian, uint16(1))      // NumberOfSections
	_ = binary.Write(&obj, binary.LittleEndian, uint32(0))      // TimeDateStamp
	_ = binary.Write(&obj, binary.LittleEndian, symTablePtr)    // PointerToSymbolTable
	_ = binary.Write(&obj, binary.LittleEndian, uint32(1))      // NumberOfSymbols
	_ = binary.Write(&obj, binary.LittleEndian, uint16(0))      // SizeOfOptionalHeader
	_ = binary.Write(&obj, binary.LittleEndian, uint16(0))      // Characteristics

	// Section Header ".rsrc" (40 bytes)
	obj.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	_ = binary.Write(&obj, binary.LittleEndian, uint32(len(rsrcBytes))) // VirtualSize
	_ = binary.Write(&obj, binary.LittleEndian, uint32(0))              // VirtualAddress
	_ = binary.Write(&obj, binary.LittleEndian, uint32(len(rsrcBytes))) // SizeOfRawData
	_ = binary.Write(&obj, binary.LittleEndian, rawDataPtr)             // PointerToRawData
	_ = binary.Write(&obj, binary.LittleEndian, relocPtr)               // PointerToRelocations
	_ = binary.Write(&obj, binary.LittleEndian, uint32(0))              // PointerToLinenumbers
	_ = binary.Write(&obj, binary.LittleEndian, uint16(len(relocOffsets)))
	_ = binary.Write(&obj, binary.LittleEndian, uint16(0))
	_ = binary.Write(&obj, binary.LittleEndian, uint32(0x40000040)) // CNT_INITIALIZED_DATA | MEM_READ

	obj.Write(rsrcBytes)

	// Relocations (10 bytes each): IMAGE_REL_AMD64_ADDR32NB = 3
	for _, rva := range relocOffsets {
		_ = binary.Write(&obj, binary.LittleEndian, rva)
		_ = binary.Write(&obj, binary.LittleEndian, uint32(0)) // symbol 0 = .rsrc
		_ = binary.Write(&obj, binary.LittleEndian, uint16(3)) // IMAGE_REL_AMD64_ADDR32NB
	}

	// Symbol Table (18 bytes): .rsrc section symbol
	obj.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	_ = binary.Write(&obj, binary.LittleEndian, uint32(0)) // Value
	_ = binary.Write(&obj, binary.LittleEndian, int16(1))  // SectionNumber (1-based)
	_ = binary.Write(&obj, binary.LittleEndian, uint16(0)) // Type
	obj.WriteByte(3)                                       // IMAGE_SYM_CLASS_STATIC
	obj.WriteByte(0)                                       // NumberOfAuxSymbols

	// String table (empty, size = 4)
	_ = binary.Write(&obj, binary.LittleEndian, uint32(4))
	return obj.Bytes()
}

func generateSysoFile(role, version, icoPath, outPath string) error {
	meta, ok := peRoleTable[role]
	if !ok {
		return fmt.Errorf("未知角色 %q（支持 windowhost / serverd / updatehost）", role)
	}
	var items []resItem
	if icoPath != "" {
		raw, err := os.ReadFile(icoPath)
		if err != nil {
			return fmt.Errorf("读取图标失败：%w", err)
		}
		grp, icons, err := parseICO(raw)
		if err != nil {
			return err
		}
		for i, img := range icons {
			items = append(items, resItem{typeID: rtIcon, resID: uint32(i + 1), langID: langEnUS, data: img})
		}
		items = append(items, resItem{typeID: rtGroupIcon, resID: 1, langID: langEnUS, data: grp})
	}
	items = append(items, resItem{
		typeID: rtVersion,
		resID:  1,
		langID: langEnUS,
		data:   buildVersionInfoBytes(version, meta),
	})
	if meta.includeManifest {
		items = append(items, resItem{
			typeID: rtManifest,
			resID:  1,
			langID: langEnUS,
			data:   []byte(appManifestXML),
		})
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(outPath, buildRsrcCOFF(items), 0o644)
}

func cmdGenSyso(args []string) int {
	fs := flag.NewFlagSet("gen-syso", flag.ContinueOnError)
	role := fs.String("role", "", "目标角色：windowhost / serverd / updatehost")
	version := fs.String("version", "", "版本号（默认读取 config.go）")
	ico := fs.String("ico", "", "Windows .ico 图标路径（可选）")
	out := fs.String("out", "", "输出 .syso 文件路径")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *role == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "[syso] 必须指定 --role 与 --out")
		return 2
	}
	ver := *version
	if ver == "" {
		root, err := findRepoRoot()
		if err != nil {
			fmt.Fprintf(os.Stderr, "[syso] %v\n", err)
			return 1
		}
		ver, err = readConfigVersion(root)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[syso] %v\n", err)
			return 1
		}
	}
	if err := generateSysoFile(*role, ver, *ico, *out); err != nil {
		fmt.Fprintf(os.Stderr, "[syso] %v\n", err)
		return 1
	}
	fmt.Printf("[syso] 已生成 %s（role=%s version=%s）\n", *out, *role, ver)
	return 0
}
