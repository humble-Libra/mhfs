package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// 目录/节点 flags（借鉴 HFS 的节点开关，可按 VFS 节点或 hfs.flags 文件配置）：
//
//	hidden  —— 不出现在列表 / 搜索 / WebDAV 目录中（知道 URL 仍可直连，与 HFS Hidden 一致）
//	nodl    —— 禁止下载/预览/打包（对目录生效时其下所有内容继承）
//	nolog   —— 不写操作日志（下载、上传、改名、删除等）
type nodeFlags struct {
	Hidden bool
	NoDL   bool
	NoLog  bool
}

func (f nodeFlags) any() bool { return f.Hidden || f.NoDL || f.NoLog }

func (f nodeFlags) merge(o nodeFlags) nodeFlags {
	return nodeFlags{Hidden: f.Hidden || o.Hidden, NoDL: f.NoDL || o.NoDL, NoLog: f.NoLog || o.NoLog}
}

// parseFlags 解析 "hidden|nodl|nolog"（也接受逗号/空格分隔与几种常见别名）
func parseFlags(s string) nodeFlags {
	var f nodeFlags
	s = strings.ToLower(strings.TrimSpace(s))
	for _, tok := range strings.FieldsFunc(s, func(r rune) bool {
		return r == '|' || r == ',' || r == ';' || r == ' ' || r == '\t'
	}) {
		switch tok {
		case "h", "hidden", "hide":
			f.Hidden = true
		case "nodl", "no-download", "nodownload", "no_download", "dl-off":
			f.NoDL = true
		case "nolog", "no-log", "nologging", "no_log":
			f.NoLog = true
		}
	}
	return f
}

// readDirFlags 读取目录下的 hfs.flags：每行 "文件名=flags"；"*" 对该目录所有条目生效。
// 返回 小写文件名 -> flags，以及通配 "*" 的 flags。
func readDirFlags(dir string) (map[string]nodeFlags, nodeFlags) {
	per := map[string]nodeFlags{}
	var star nodeFlags
	raw, err := os.ReadFile(filepath.Join(dir, "hfs.flags"))
	if err != nil {
		return per, star
	}
	txt := strings.TrimPrefix(string(raw), "\ufeff")
	for _, line := range strings.Split(txt, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		i := strings.Index(line, "=")
		if i <= 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(line[:i]))
		fl := parseFlags(line[i+1:])
		if !fl.any() {
			continue
		}
		if name == "*" {
			star = star.merge(fl)
		} else {
			per[name] = per[name].merge(fl)
		}
	}
	return per, star
}

// diskFlagsFor 沿路径逐级向上读取 hfs.flags，合并命中该文件/目录及其祖先的 flags
func (s *Server) diskFlagsFor(osPath string) nodeFlags {
	var out nodeFlags
	if osPath == "" {
		return out
	}
	osPath = filepath.Clean(osPath)
	// 由浅入深遍历祖先目录：每级检查该级 hfs.flags 对下一段名字的标记
	var chain []string // chain[i] 是待检查的目录
	cur := osPath
	for {
		parent := filepath.Dir(cur)
		chain = append(chain, cur)
		if parent == cur {
			break
		}
		cur = parent
		if len(chain) > 128 {
			break
		}
	}
	// chain 从 osPath 一直到盘符/根；反向即从根往下
	for i := len(chain) - 1; i >= 0; i-- {
		p := chain[i]
		parent := filepath.Dir(p)
		if parent == p {
			continue
		}
		per, star := readDirFlags(parent)
		fl := star
		if v, ok := per[strings.ToLower(filepath.Base(p))]; ok {
			fl = fl.merge(v)
		}
		out = out.merge(fl)
	}
	return out
}

// vfsFlagsFor 返回 VFS 路径上（含祖先节点）合并的 flags
func (s *Server) vfsFlagsFor(urlPath string) nodeFlags {
	var out nodeFlags
	if s == nil || s.vfs == nil {
		return out
	}
	p := cleanVFSURL(urlPath)
	if p == "/" {
		return out
	}
	segs := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i := 1; i <= len(segs); i++ {
		if vn, ok := s.vfs.exact("/" + strings.Join(segs[:i], "/")); ok {
			out = out.merge(vn.Flags)
		}
	}
	return out
}

// flagsFor 合并 VFS 节点 flags 与磁盘 hfs.flags；urlPath / osPath 可只给其中一个
func (s *Server) flagsFor(urlPath, osPath string) nodeFlags {
	f := s.vfsFlagsFor(urlPath)
	if osPath != "" {
		f = f.merge(s.diskFlagsFor(osPath))
	}
	return f
}

// refererOK 防盗链：referer.allow 为空不检查；空 Referer 与同站请求放行；
// 允许项支持 host、*.example.com、example.com（同时匹配其子域）。
func (s *Server) refererOK(r *http.Request) bool {
	s.cfg.mu.RLock()
	allow := append([]string(nil), s.cfg.RefererAllow...)
	s.cfg.mu.RUnlock()
	if len(allow) == 0 {
		return true
	}
	ref := strings.TrimSpace(r.Header.Get("Referer"))
	if ref == "" {
		return true // 直接访问/下载工具通常不带 Referer
	}
	host := strings.ToLower(r.Host)
	if h, _, ok := strings.Cut(host, ":"); ok && !strings.Contains(h, "]") {
		host = h
	}
	if strings.HasPrefix(ref, "//") {
		ref = "http:" + ref
	}
	u, err := urlParseLoose(ref)
	if err != nil || u == "" {
		return false
	}
	if strings.EqualFold(u, host) || strings.EqualFold(u, r.Host) {
		return true
	}
	for _, a := range allow {
		a = strings.ToLower(strings.TrimSpace(a))
		a = strings.TrimPrefix(a, "*.")
		a = strings.TrimPrefix(a, ".")
		if a == "" {
			continue
		}
		if host == a || strings.HasSuffix(host, "."+a) || u == a || strings.HasSuffix(u, "."+a) {
			return true
		}
	}
	return false
}

// urlParseLoose 提取 URL 的 host（小写），失败返回空串
func urlParseLoose(raw string) (string, error) {
	// 避免在 flags.go 引入 net/url 的完整解析负担：手动裁剪 scheme/path
	s := raw
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, '@'); i >= 0 {
		s = s[i+1:]
	}
	// 去掉端口（保留 IPv6 字面量）
	if strings.HasPrefix(s, "[") {
		if j := strings.IndexByte(s, ']'); j >= 0 {
			s = s[:j+1]
		}
	} else if i := strings.IndexByte(s, ':'); i >= 0 {
		s = s[:i]
	}
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", os.ErrInvalid
	}
	return s, nil
}
