package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------- Hits 统计

// statsStore 记录文件命中次数（下载/预览/直链打开）。
// 写入去抖：第一次命中后 1.5 秒落盘一次，避免高频下载把磁盘写满日志。
type statsStore struct {
	mu    sync.Mutex
	path  string
	hits  map[string]int64
	dirty bool
	timer *time.Timer
}

func newStatsStore(path string) *statsStore {
	st := &statsStore{path: path, hits: map[string]int64{}}
	if path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			var m map[string]int64
			if json.Unmarshal(raw, &m) == nil && m != nil {
				st.hits = m
			}
		}
	}
	return st
}

func statsKey(osPath string) string {
	if abs, err := filepath.Abs(osPath); err == nil {
		osPath = abs
	}
	return strings.ToLower(filepath.Clean(osPath))
}

func (st *statsStore) hit(osPath string) {
	if st == nil {
		return
	}
	k := statsKey(osPath)
	st.mu.Lock()
	st.hits[k]++
	st.dirty = true
	if st.timer == nil {
		st.timer = time.AfterFunc(1500*time.Millisecond, st.flush)
	}
	st.mu.Unlock()
}

func (st *statsStore) get(osPath string) int64 {
	if st == nil {
		return 0
	}
	k := statsKey(osPath)
	st.mu.Lock()
	n := st.hits[k]
	st.mu.Unlock()
	return n
}

// flush 把累计的命中数原子写入磁盘；失败时保留 dirty，等下次命中再试
func (st *statsStore) flush() {
	if st == nil {
		return
	}
	st.mu.Lock()
	if !st.dirty || st.path == "" {
		st.timer = nil
		st.mu.Unlock()
		return
	}
	raw, err := json.Marshal(st.hits)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(st.path), 0o755)
	}
	var tmp string
	if err == nil {
		tmp = st.path + ".tmp"
		err = os.WriteFile(tmp, raw, 0o600)
	}
	if err != nil {
		st.timer = nil
		st.mu.Unlock()
		return
	}
	if err = os.Rename(tmp, st.path); err != nil {
		os.Remove(tmp)
		st.timer = nil
		st.mu.Unlock()
		return
	}
	st.dirty = false
	st.timer = nil
	st.mu.Unlock()
}

// statsFile 统计文件位置：与配置文件同目录（该目录已被内置保护规则屏蔽）
func statsFile(cfg *Config) string {
	if cfg == nil || cfg.ConfFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(cfg.confPath()), "mhfs-stats.json")
}

// ---------------------------------------------------------------- 文件备注

const maxNoteLen = 200

func clampNote(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= maxNoteLen {
		return s
	}
	r := []rune(s)
	return string(r[:maxNoteLen]) + "…"
}

// readDirComments 读取一个目录下的备注元数据，返回 小写文件名 -> 备注。
// 兼容三种 HFS 习惯写法：
//   - hfs.comments.txt  每行 "文件名=备注"
//   - descript.ion      每行 "文件名 备注" 或 "\"文件名\" 备注"
//   - 单文件 <文件名>.comment（内容即备注）
func readDirComments(dir string) map[string]string {
	out := map[string]string{}
	if raw, err := os.ReadFile(filepath.Join(dir, "hfs.comments.txt")); err == nil {
		txt := strings.TrimPrefix(string(raw), "\ufeff")
		for _, line := range strings.Split(txt, "\n") {
			line = strings.TrimRight(line, "\r")
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			i := strings.Index(line, "=")
			if i <= 0 {
				continue
			}
			name := strings.TrimSpace(line[:i])
			note := strings.TrimSpace(line[i+1:])
			if name != "" && note != "" {
				out[strings.ToLower(name)] = clampNote(note)
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "descript.ion")); err == nil {
		txt := strings.TrimPrefix(string(raw), "\ufeff")
		for _, line := range strings.Split(txt, "\n") {
			line = strings.TrimRight(line, "\r")
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			var name, note string
			if strings.HasPrefix(line, "\"") {
				if j := strings.Index(line[1:], "\""); j >= 0 {
					name = line[1 : j+1]
					note = strings.TrimSpace(line[j+2:])
				}
			} else if i := strings.IndexAny(line, " \t"); i > 0 {
				name = line[:i]
				note = strings.TrimSpace(line[i+1:])
			}
			if name != "" && note != "" {
				out[strings.ToLower(name)] = clampNote(note)
			}
		}
	}
	if ents, err := os.ReadDir(dir); err == nil {
		for _, e := range ents {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".comment") {
				continue
			}
			base := e.Name()[:len(e.Name())-len(".comment")]
			if base == "" || len(base) > 255 {
				continue
			}
			if fi, err := e.Info(); err != nil || fi.Size() > 4096 {
				continue
			}
			if raw, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil {
				note := clampNote(strings.TrimPrefix(string(raw), "\ufeff"))
				if note != "" {
					out[strings.ToLower(base)] = note
				}
			}
		}
	}
	return out
}

// 让 strconv 保持被引用（备注里的数字编号等未来扩展用）
var _ = strconv.Itoa
