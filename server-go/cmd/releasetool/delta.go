package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"holdexar/hostkit"
	"holdexar/server-go/internal/updatebundle"
)

func priorArchive(dir, version string) string {
	entries, _ := os.ReadDir(dir)
	last := ""
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		v := strings.TrimSuffix(strings.TrimPrefix(entry.Name(), "Holdexar-win64-v"), ".zip")
		if appZipName(v) == entry.Name() && updatebundle.Name(v, version) != "" && (last == "" || hostkit.VersionGT(v, last)) {
			last = v
		}
	}
	if last == "" {
		return ""
	}
	return filepath.Join(dir, appZipName(last))
}

func writeTransfer(path string, data []byte) error {
	return hostkit.AtomicWriteFile(path, data, 0o644)
}

func installName(version string) string {
	return strings.TrimSuffix(appZipName(version), ".zip") + ".7z"
}

// Keep the legacy app asset unchanged. All optional downloads share its manifest signature.
func addTransfers(m map[string]any, dir, target, version string, files map[string]string, full int64, bases []string) error {
	name := installName(version)
	path := filepath.Join(dir, name)
	if info, err := os.Stat(path); err == nil {
		digest, err := sha256File(path)
		if err != nil {
			return err
		}
		sums, err := os.ReadFile(filepath.Join(dir, "sha256.txt"))
		expected := fmt.Sprintf("%s  %s\n%s  %s", findAppAsset(m)["sha256"], filepath.Base(target), digest, name)
		if err != nil || strings.TrimSpace(strings.ReplaceAll(string(sums), "\r\n", "\n")) != expected {
			return fmt.Errorf("新装包与完整包不属于同一批构建，请重新打包")
		}
		m["standalone"] = map[string]any{"name": name, "size": info.Size(), "sha256": digest}
	} else if !os.IsNotExist(err) {
		return err
	}
	auto := len(bases) == 0
	if auto {
		if prior := priorArchive(dir, version); prior != "" {
			bases = []string{prior}
		}
	}
	deltas := map[string]any{}
	for _, source := range bases {
		from, data, err := updatebundle.Build(source, target, version, files)
		if err != nil {
			if !auto {
				return fmt.Errorf("差量来源 %s: %w", source, err)
			}
			fmt.Fprintf(os.Stderr, "[差量] 上一版不可用，保留完整包: %v\n", err)
			continue
		}
		if int64(len(data)) >= full {
			continue
		}
		name := updatebundle.Name(from, version)
		if err := writeTransfer(filepath.Join(dir, name), data); err != nil {
			return err
		}
		deltas[from] = map[string]any{"from": from, "to": version, "format": updatebundle.Format,
			"name": name, "size": int64(len(data)), "sha256": fmt.Sprintf("%x", sha256.Sum256(data))}
		fmt.Printf("[差量] %s → %s （%d 字节）\n", from, version, len(data))
	}
	if len(deltas) != 0 {
		m["deltas"] = deltas
	}
	return nil
}

func transferArtifacts(dir, version string, manifest, app map[string]any) ([]string, error) {
	var paths []string
	add := func(name string, raw any) error {
		meta, ok := raw.(map[string]any)
		if !ok || name == "" || meta["name"] != name {
			return fmt.Errorf("签名清单中的下载名称无效 %q", name)
		}
		path := filepath.Join(dir, name)
		size, valid := jsonInt64(meta["size"])
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || !valid || size <= 0 || info.Size() != size {
			return fmt.Errorf("下载文件缺失或大小不符 %s", name)
		}
		if digest, err := sha256File(path); err != nil || digest != meta["sha256"] {
			return fmt.Errorf("下载文件校验失败 %s", name)
		}
		paths = append(paths, path)
		return nil
	}
	if err := add(appZipName(version), app); err != nil {
		return nil, err
	}
	if asset, ok := manifest["standalone"]; ok {
		if err := add(installName(version), asset); err != nil {
			return nil, err
		}
	}
	if raw, exists := manifest["deltas"]; exists {
		deltas, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("差量清单无效")
		}
		for from, value := range deltas {
			meta, ok := value.(map[string]any)
			if !ok || meta["from"] != from || meta["to"] != version || meta["format"] != updatebundle.Format {
				return nil, fmt.Errorf("差量版本不符 %s", from)
			}
			if err := add(updatebundle.Name(from, version), meta); err != nil {
				return nil, err
			}
		}
	}
	return paths, nil
}
