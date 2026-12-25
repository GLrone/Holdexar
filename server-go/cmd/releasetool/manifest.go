package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"holdexar/hostkit"
)

const signatureAlg = "ed25519"

func manifestPublicURL(mirror string) string {
	return fmt.Sprintf("%shttps://github.com/%s/releases/download/%s/%s", mirror, githubRepo, manifestTag, manifestAsset)
}

func assetPublicURL(name, tag string) string {
	return fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", githubRepo, tag, name)
}

func sha256File(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func zipFileHashes(zipPath string) (map[string]string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()

	files := map[string]string{}
	folded := map[string]bool{}
	for _, item := range zr.File {
		if item.FileInfo().IsDir() {
			continue
		}
		name := item.Name
		if strings.HasSuffix(name, "/") || strings.HasSuffix(name, "\\") {
			continue
		}
		if strings.Contains(name, "\\") || strings.HasPrefix(name, "/") {
			return nil, fmt.Errorf("unsafe application archive member: %q", name)
		}
		if item.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("unsafe symlink archive member: %q", name)
		}
		parts := strings.Split(name, "/")
		if len(parts) < 2 || parts[0] != hostkit.AppName {
			return nil, fmt.Errorf("unsafe application archive member: %q", name)
		}
		for _, part := range parts {
			if part == "" || part == "." || part == ".." {
				return nil, fmt.Errorf("unsafe application archive member: %q", name)
			}
		}
		rel := path.Join(parts[1:]...)
		if !hostkit.ValidPayloadRelPath(rel) {
			return nil, fmt.Errorf("unsafe application archive member: %q", name)
		}
		low := strings.ToLower(rel)
		if folded[low] {
			return nil, fmt.Errorf("duplicate application archive member: %q", rel)
		}
		folded[low] = true
		rc, err := item.Open()
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		_, copyErr := io.Copy(h, rc)
		closeErr := rc.Close()
		if copyErr != nil {
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		files[rel] = hex.EncodeToString(h.Sum(nil))
	}
	if len(files) == 0 {
		return nil, errors.New("application archive contains no files")
	}
	return files, nil
}

func generateSigningKeypair(outPath string) (string, error) {
	if _, err := os.Stat(outPath); err == nil {
		return "", fmt.Errorf("私钥已存在，拒绝覆盖：%s", outPath)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", err
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	if err := os.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(outPath, block, 0o600); err != nil {
		return "", err
	}
	return hex.EncodeToString(pub), nil
}

func loadEd25519PrivateKey(pemPath string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(pemPath)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("私钥 PEM 解码失败")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("私钥不是 PKCS8 格式：%w", err)
	}
	priv, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("私钥不是 Ed25519（只支持更新签名密钥）")
	}
	return priv, nil
}

func findTrustedKeyID(pubHex string) string {
	for id, val := range hostkit.TrustedPubkeys {
		if strings.EqualFold(val, pubHex) {
			return id
		}
	}
	return ""
}

func signManifestMap(manifest map[string]any, pemPath string) (map[string]any, error) {
	priv, err := loadEd25519PrivateKey(pemPath)
	if err != nil {
		return nil, err
	}
	pub := priv.Public().(ed25519.PublicKey)
	pubHex := hex.EncodeToString(pub)
	keyID := findTrustedKeyID(pubHex)
	if keyID == "" {
		return nil, errors.New("该私钥的公钥不在 shared/hostkit/trust.go 信任表内")
	}
	payload, err := hostkit.CanonicalManifestBytes(manifest)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(priv, payload)
	signed := make(map[string]any, len(manifest)+1)
	for k, v := range manifest {
		signed[k] = v
	}
	signed[hostkit.SignatureField] = map[string]any{
		"alg":   signatureAlg,
		"keyId": keyID,
		"sig":   base64.StdEncoding.EncodeToString(sig),
	}
	return signed, nil
}

func decodeJSONUseNumber(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func writePrettyJSON(dest string, v any) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	return os.WriteFile(dest, buf.Bytes(), 0o644)
}

func buildScoopManifest(version, zipName, zipSHA string) map[string]any {
	tag := "v" + version
	return map[string]any{
		"$schema":     "https://raw.githubusercontent.com/ScoopInstaller/Scoop/master/schema.json",
		"version":     version,
		"description": appSubtitle,
		"homepage":    "https://github.com/" + githubRepo,
		"license":     "GPL-3.0-only",
		"architecture": map[string]any{
			"64bit": map[string]any{
				"url":         assetPublicURL(zipName, tag),
				"hash":        zipSHA,
				"extract_dir": hostkit.AppName,
			},
		},
		"shortcuts": [][]string{{hostkit.AppName + ".exe", hostkit.AppName}},
		"checkver":  map[string]any{"url": manifestPublicURL(""), "jsonpath": "$.version"},
		"autoupdate": map[string]any{
			"architecture": map[string]any{
				"64bit": map[string]any{"url": assetPublicURL(hostkit.AppName+"-win64-v$version.zip", tag)},
			},
		},
	}
}

func resolveSigningKeyPath(explicit string) (string, error) {
	p := strings.TrimSpace(explicit)
	if p == "" {
		p = strings.TrimSpace(os.Getenv(hostkit.EnvPrefix + "UPDATE_SIGNING_KEY"))
	}
	if p != "" && fileExists(p) {
		return p, nil
	}
	return "", errors.New("缺少更新签名私钥（--key 或环境变量 HOLDEXAR_UPDATE_SIGNING_KEY）")
}

func buildAndWriteManifest(root, outDir, explicitZip, version, keyPath string, bases ...string) (map[string]any, error) {
	return buildAndWriteManifestChannel(root, outDir, explicitZip, version, keyPath, false, bases...)
}

func buildAndWriteManifestChannel(root, outDir, explicitZip, version, keyPath string, beta bool, bases ...string) (map[string]any, error) {
	if version == "" {
		var err error
		version, err = readConfigVersion(root)
		if err != nil {
			return nil, err
		}
	}
	if outDir == "" {
		outDir = filepath.Join(root, "release")
	}
	expectedName := appZipName(version)
	zipPath := explicitZip
	if zipPath == "" {
		zipPath = filepath.Join(outDir, expectedName)
	}
	if !fileExists(zipPath) {
		return nil, fmt.Errorf("未找到目标版本 v%s 的应用包（期望 %s）；请先运行 scripts/build_release_go.ps1 出包或通过 --zip 指定", version, zipPath)
	}
	if !strings.EqualFold(filepath.Base(zipPath), expectedName) {
		return nil, fmt.Errorf("指定的应用包文件名 %s 与目标版本 v%s 不一致（期望 %s）", filepath.Base(zipPath), version, expectedName)
	}
	info, err := os.Stat(zipPath)
	if err != nil {
		return nil, err
	}
	zipSHA, err := sha256File(zipPath)
	if err != nil {
		return nil, err
	}
	fileHashes, err := zipFileHashes(zipPath)
	if err != nil {
		return nil, err
	}
	notes := ""
	notesPath := filepath.Join(outDir, "RELEASE_NOTES.md")
	if raw, err := os.ReadFile(notesPath); err == nil {
		notes = strings.TrimSpace(string(raw))
	}

	manifest := map[string]any{
		"schema":      hostkit.ManifestSchema,
		"app":         hostkit.AppName,
		"version":     version,
		"tag":         "v" + version,
		"publishedAt": time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		"notes":       notes,
		"assets": []any{
			map[string]any{
				"role":   "app",
				"name":   filepath.Base(zipPath),
				"size":   info.Size(),
				"sha256": zipSHA,
				"files":  fileHashes,
			},
		},
	}

	resolvedKey, err := resolveSigningKeyPath(keyPath)
	if err != nil {
		return nil, err
	}
	if err := addTransfers(manifest, outDir, zipPath, version, fileHashes, info.Size(), bases); err != nil {
		return nil, err
	}
	signed, err := signManifestMap(manifest, resolvedKey)
	if err != nil {
		return nil, err
	}
	if ok, reason := hostkit.CheckManifestTrusted(signed); !ok {
		return nil, fmt.Errorf("清单签名后自校验失败：%s", reason)
	}

	isBeta := beta || isPrereleaseVersion(version)
	manifestOut := filepath.Join(outDir, manifestAssetFor(isBeta))
	if err := writePrettyJSON(manifestOut, signed); err != nil {
		return nil, err
	}
	scoopOut := filepath.Join(outDir, "scoop", hostkit.AppSlug+".json")
	if !isBeta {
		if err := writePrettyJSON(scoopOut, buildScoopManifest(version, filepath.Base(zipPath), zipSHA)); err != nil {
			return nil, err
		}
	}
	if fileExists(notesPath) {
		if notesErr := validateReleaseNotes(notes, filepath.Base(notesPath)); notesErr != "" {
			fmt.Printf("[清单] 警告：更新说明未就绪（%s），发布前请编辑 %s\n", notesErr, filepath.Base(notesPath))
		}
	}
	fmt.Printf("[清单] v%s 应用包 %s（%.1f MB）\n", version, filepath.Base(zipPath), float64(info.Size())/1048576.0)
	fmt.Printf("[清单] → %s\n", manifestOut)
	if !isBeta {
		fmt.Printf("[清单] → %s\n", scoopOut)
	}
	return signed, nil
}

func dirFileHashes(appDir, skipRel string) (map[string]string, error) {
	files := map[string]string{}
	folded := map[string]bool{}
	walkErr := filepath.WalkDir(appDir, func(entryPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entryPath == appDir {
			return nil
		}
		info, lerr := os.Lstat(entryPath)
		if lerr != nil {
			return lerr
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("unsafe symlink payload member: %q", entryPath)
		}
		if info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("non-regular payload member: %q", entryPath)
		}
		rel, rerr := filepath.Rel(appDir, entryPath)
		if rerr != nil {
			return rerr
		}
		relSlash := filepath.ToSlash(rel)
		if skipRel != "" && strings.EqualFold(relSlash, skipRel) {
			return nil
		}
		if !hostkit.ValidPayloadRelPath(relSlash) {
			return fmt.Errorf("unsafe payload path: %q", relSlash)
		}
		low := strings.ToLower(relSlash)
		if folded[low] {
			return fmt.Errorf("duplicate payload member: %q", relSlash)
		}
		folded[low] = true
		digest, herr := sha256File(entryPath)
		if herr != nil {
			return herr
		}
		files[relSlash] = digest
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	if len(files) == 0 {
		return nil, errors.New("payload directory contains no files")
	}
	return files, nil
}

// signPayloadDir 在应用目录写入覆盖全部载荷文件哈希的 Ed25519 随包签名清单，支持旧下载器在无 release_manifest 时仍执行严格验签换装。
func signPayloadDir(appDir, version, keyPath string) error {
	if strings.TrimSpace(appDir) == "" {
		return errors.New("缺少 --dir 参数")
	}
	if strings.TrimSpace(version) == "" {
		return errors.New("缺少 --version 参数")
	}
	resolvedKey, err := resolveSigningKeyPath(keyPath)
	if err != nil {
		return err
	}
	files, err := dirFileHashes(appDir, hostkit.EmbeddedPayloadManifestRel)
	if err != nil {
		return err
	}
	payloadManifest := map[string]any{
		"schema":      hostkit.ManifestSchema,
		"app":         hostkit.AppName,
		"kind":        hostkit.PayloadManifestKind,
		"version":     version,
		"tag":         "v" + version,
		"publishedAt": time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		"files":       files,
	}
	signed, err := signManifestMap(payloadManifest, resolvedKey)
	if err != nil {
		return err
	}
	if ok, reason := hostkit.CheckManifestTrusted(signed); !ok {
		return fmt.Errorf("随包签名清单自校验失败：%s", reason)
	}
	dest := filepath.Join(appDir, filepath.FromSlash(hostkit.EmbeddedPayloadManifestRel))
	if err := writePrettyJSON(dest, signed); err != nil {
		return err
	}
	fmt.Printf("[载荷签名] v%s 已写入 %s（%d 个文件）\n", version, dest, len(files))
	return nil
}

func cmdSignPayload(args []string) int {
	fs := flag.NewFlagSet("sign-payload", flag.ContinueOnError)
	dir := fs.String("dir", "", "待签名的应用目录（如 release/build/Holdexar）")
	version := fs.String("version", "", "版本号")
	keyPath := fs.String("key", "", "Ed25519 私钥 PEM 路径（或设 HOLDEXAR_UPDATE_SIGNING_KEY）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := signPayloadDir(*dir, *version, *keyPath); err != nil {
		fmt.Fprintf(os.Stderr, "[载荷签名] %v\n", err)
		return 1
	}
	return 0
}

func cmdBuildManifest(args []string) int {
	fs := flag.NewFlagSet("build-manifest", flag.ContinueOnError)
	zipPath := fs.String("zip", "", "应用包路径")
	var bases []string
	fs.Func("delta-from", "差量来源完整包路径（可重复，默认同目录上一版）", func(path string) error {
		bases = append(bases, path)
		return nil
	})
	version := fs.String("version", "", "版本号（默认读取 server-go/internal/config/config.go）")
	beta := fs.Bool("beta", false, "写入测试版清单 beta.json（跳过 Scoop）")
	keyPath := fs.String("key", "", "Ed25519 私钥 PEM 路径（或设 HOLDEXAR_UPDATE_SIGNING_KEY）")
	outDir := fs.String("out-dir", "", "输出目录（默认 release）")
	genKey := fs.String("generate-key", "", "生成新的 Ed25519 私钥并打印公钥 hex")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *genKey != "" {
		pubHex, err := generateSigningKeypair(*genKey)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[签名] %v\n", err)
			return 1
		}
		fmt.Printf("[签名] 私钥已写入：%s\n", *genKey)
		fmt.Printf("[签名] 公钥 hex：%s\n", pubHex)
		fmt.Println("[签名] 下一步：把公钥登记进 shared/hostkit/trust.go 的 TrustedPubkeys")
		return 0
	}
	root, err := findRepoRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[清单] %v\n", err)
		return 1
	}
	if _, err := buildAndWriteManifestChannel(root, *outDir, *zipPath, *version, *keyPath, *beta, bases...); err != nil {
		fmt.Fprintf(os.Stderr, "[清单] %v\n", err)
		return 1
	}
	return 0
}
