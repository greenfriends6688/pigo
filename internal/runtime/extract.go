package runtime

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// archiveBase 由归档文件名推出解包后的顶层目录名。
func archiveBase(filename string) (string, error) {
	base := strings.TrimSuffix(strings.TrimSuffix(filename, ".tar.gz"), ".zip")
	if base == filename || base == "" {
		return "", fmt.Errorf("runtime: 不支持的归档 %q", filename)
	}
	return base, nil
}

// extractTarGz 把 gzip 压缩的 tar 流解到 dst。
//
// 只落盘普通文件与目录：node 二进制用不到符号链接、硬链接和设备节点。
// 每个条目名都会先经过 safeJoin 校验，绝对路径和 ".."（Zip-Slip）在写盘前拒绝。
func extractTarGz(dst string, r io.Reader) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return fmt.Errorf("runtime: 创建解包目录: %w", err)
	}
	root, err := filepath.Abs(dst)
	if err != nil {
		return fmt.Errorf("runtime: 解析解包目录: %w", err)
	}

	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("runtime: 打开 gzip 流: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("runtime: 读取 tar 条目: %w", err)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			target, err := safeJoin(root, hdr.Name)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(target, 0o755); err != nil {
				return fmt.Errorf("runtime: 创建目录 %q: %w", hdr.Name, err)
			}
		case tar.TypeReg:
			target, err := safeJoin(root, hdr.Name)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return fmt.Errorf("runtime: 为 %q 创建目录: %w", hdr.Name, err)
			}
			perm := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				perm = 0o755
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
			if err != nil {
				return fmt.Errorf("runtime: 创建文件 %q: %w", hdr.Name, err)
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				return fmt.Errorf("runtime: 写入文件 %q: %w", hdr.Name, err)
			}
			if err := f.Close(); err != nil {
				return fmt.Errorf("runtime: 关闭文件 %q: %w", hdr.Name, err)
			}
			if base := filepath.Base(target); base == "node" || base == "node.exe" {
				if err := os.Chmod(target, 0o755); err != nil {
					return fmt.Errorf("runtime: 设置 %q 可执行位: %w", hdr.Name, err)
				}
			}
		default:
			// 链接与特殊文件用不到，忽略。
		}
	}
}

// safeJoin 把 name 解析到 root 内，越界时返回错误。
func safeJoin(root, name string) (string, error) {
	unsafe := func(reason string) error {
		return fmt.Errorf("runtime: 不安全的归档条目 %q: %s", name, reason)
	}
	if name == "" {
		return "", unsafe("名称为空")
	}
	if strings.ContainsRune(name, '\x00') {
		return "", unsafe("包含 NUL 字节")
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if filepath.IsAbs(clean) {
		return "", unsafe("绝对路径")
	}
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", unsafe("路径越界")
	}
	target := filepath.Join(root, clean)
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", unsafe("无法解析路径")
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", unsafe("路径越界")
	}
	return target, nil
}
