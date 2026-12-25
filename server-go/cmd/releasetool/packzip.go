package main

import (
	"archive/zip"
	"compress/flate"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// cmdPackZip 将 staging 目录打包为发行 zip：条目名一律前向斜杠、只写文件条目，
// 与 build-manifest 的安全 walker 同口径（应用根目录名作包内前缀）。
func cmdPackZip(args []string) int {
	fset := flag.NewFlagSet("pack-zip", flag.ContinueOnError)
	dir := fset.String("dir", "", "staging 目录（基名作为包内应用根目录名）")
	out := fset.String("out", "", "输出 zip 路径")
	if err := fset.Parse(args); err != nil {
		return 2
	}
	if *dir == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "[打包] 必须提供 --dir 与 --out")
		return 2
	}
	info, err := os.Stat(*dir)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(os.Stderr, "[打包] staging 目录不可用：%v\n", err)
		return 1
	}
	root := filepath.Base(filepath.Clean(*dir))

	outPath, err := filepath.Abs(*out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[打包] 输出路径无效：%v\n", err)
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "[打包] 输出目录创建失败：%v\n", err)
		return 1
	}
	zipFile, err := os.Create(outPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[打包] zip 创建失败：%v\n", err)
		return 1
	}
	defer zipFile.Close()
	zw := zip.NewWriter(zipFile)
	zw.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(w, flate.BestCompression)
	})

	var count int
	var total int64
	err = filepath.WalkDir(*dir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(*dir, p)
		if err != nil {
			return err
		}
		name := root + "/" + filepath.ToSlash(rel)
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("拒绝符号链接条目：%s", name)
		}
		src, err := os.Open(p)
		if err != nil {
			return err
		}
		defer src.Close()
		srcInfo, err := d.Info()
		if err != nil {
			return err
		}
		header := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: srcInfo.ModTime()}
		if srcInfo.Mode().IsRegular() && srcInfo.Mode()&0o111 != 0 {
			header.SetMode(0o755)
		}
		writer, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		n, err := io.Copy(writer, src)
		if err != nil {
			return err
		}
		count++
		total += n
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "[打包] 失败：%v\n", err)
		return 1
	}
	if err := zw.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "[打包] zip 收尾失败：%v\n", err)
		return 1
	}
	fmt.Printf("[打包] 完成：%s（%d 个文件，%d 字节）\n", outPath, count, total)
	return 0
}
