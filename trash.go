package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 普通用户删除的文件不直接销毁，而是移入所在共享根下的回收站目录，
// 由管理员在磁盘上决定恢复或清理；只有管理员（role=admin）删除才真正落盘删除。
// 与 Windows 回收站类似的语义：目录隐藏、按时间分条存放、保留原文件名与来源信息。
const trashDirName = ".mhfs-trash"

// trashRootFor 找到 osPath 所属的共享根，回收站固定建在该根目录下
func trashRootFor(roots []string, osPath string) (string, bool) {
	clean := filepath.Clean(osPath)
	for _, root := range roots {
		rc := filepath.Clean(root)
		rel, err := filepath.Rel(rc, clean)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			continue
		}
		if insideRoot(rc, clean) {
			return rc, true
		}
	}
	return "", false
}

// moveToTrash 把 osPath 原样移入所属根的 .mhfs-trash/<时间-随机>/data/ 下。
// 返回回收站里的条目录径，便于写日志。任何一步失败都尽量保持原文件不动。
func (s *Server) moveToTrash(roots []string, osPath, urlPath, user string) (string, error) {
	root, ok := trashRootFor(roots, osPath)
	if !ok {
		return "", errors.New("path not inside shared root")
	}
	if strings.EqualFold(filepath.Clean(root), filepath.Clean(osPath)) {
		return "", errors.New("refuse to trash shared root")
	}
	trash := filepath.Join(root, trashDirName)
	if err := os.MkdirAll(trash, 0o755); err != nil {
		return "", err
	}
	markHiddenDir(trash)

	var entryDir string
	for i := 0; i < 8; i++ {
		rnd := make([]byte, 3)
		rand.Read(rnd)
		dir := filepath.Join(trash, time.Now().Format("20060102-150405")+"-"+hex.EncodeToString(rnd))
		if err := os.Mkdir(dir, 0o755); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return "", err
		}
		entryDir = dir
		break
	}
	if entryDir == "" {
		return "", errors.New("cannot allocate trash entry")
	}
	dataDir := filepath.Join(entryDir, "data")
	if err := os.Mkdir(dataDir, 0o755); err != nil {
		os.RemoveAll(entryDir)
		return "", err
	}

	kind := "file"
	if fi, err := os.Lstat(osPath); err == nil && fi.IsDir() {
		kind = "directory"
	}
	meta := fmt.Sprintf("deleted_at=%s\ndeleted_by=%s\nurl_path=%q\nos_path=%q\ntype=%s\n",
		time.Now().Format(timeFmt), user, urlPath, filepath.Clean(osPath), kind)
	os.WriteFile(filepath.Join(entryDir, "info.txt"), []byte(meta), 0o644)

	dst := filepath.Join(dataDir, filepath.Base(osPath))
	if err := os.Rename(osPath, dst); err != nil {
		// 跨卷（共享根里挂了别的分区）时 Rename 会失败，退化为复制后删除原文件
		if cerr := copyTreeToTrash(osPath, dst); cerr != nil {
			os.RemoveAll(entryDir)
			return "", err
		}
		if rerr := s.davRemoveAll(osPath); rerr != nil {
			// 副本已经在回收站里，不能再删掉条目，保留兜底
			return "", rerr
		}
	}
	return entryDir, nil
}

// copyTreeToTrash 递归复制（供跨卷移入回收站的兜底），不跟随符号链接
func copyTreeToTrash(src, dst string) error {
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	if fi.IsDir() {
		if err := os.MkdirAll(dst, fi.Mode().Perm()|0o700); err != nil {
			return err
		}
		ents, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range ents {
			if err := copyTreeToTrash(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
