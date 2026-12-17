package main

import (
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// VFS：站点级的虚拟目录 / 真实目录挂载 / 单文件挂载 / 外部链接节点。
// 定义文件默认是配置文件同目录下的 hfs.vfs，也可用 vfs.file 指定。
//
//	[/资料]
//	type=dir
//	note=团队资料
//
//	[/资料/项目A]
//	type=real
//	path=D:\projects\A
//
//	[/官网]
//	type=link
//	url=https://example.com
//
//	[/资料/说明.txt]
//	type=file
//	path=D:\docs\readme.txt
//
// 未写 type 时按内容推断：有 url 即 link，path 指向目录即 real，指向文件即 file，
// 都没有则是纯虚拟目录。只写子节点时，缺失的父级会自动补成虚拟目录。

type vfsNode struct {
	Path   string // 规范 URL 路径，如 /资料/项目A
	Name   string // 最后一段
	Type   string // dir | real | file | link
	Target string // 绝对路径（real/file）或 URL（link）
	Note   string
	Flags  nodeFlags // flags=hidden|nodl|nolog（见 flags.go）
}

type vfsTree struct {
	mu    sync.RWMutex
	nodes map[string]*vfsNode // key = vfsKey(Path)
	kids  map[string][]string // 父节点 key -> 子节点 key，保持定义顺序
	reals []string            // real 挂载目标目录（用于写入边界判定）
	files []string            // file 挂载目标所在目录
	path  string
}

func cleanVFSURL(p string) string {
	p = strings.TrimSpace(filepath.ToSlash(p))
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = path.Clean(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

func vfsKey(p string) string {
	p = cleanVFSURL(p)
	if p == "/" {
		return "/"
	}
	return strings.ToLower(p)
}

// vfsPseudo 虚拟节点在权限规则里的伪路径，如 vfs:/资料；可写 rule.r=vfs:/资料
func vfsPseudo(urlPath string) string { return "vfs:" + vfsKey(urlPath) }

func vfsParentKey(p string) string {
	p = cleanVFSURL(p)
	d := path.Dir(p)
	if d == "." || d == "" {
		return "/"
	}
	return strings.ToLower(d)
}

func validVFSSeg(p string) bool {
	for _, seg := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		if runtime.GOOS == "windows" && strings.ContainsRune(seg, ':') {
			return false
		}
		if strings.TrimRight(seg, ". ") != seg {
			return false
		}
	}
	return strings.HasSuffix(p, "/") == false && strings.HasPrefix(p, "/")
}

func normalizeVFSType(v, pathVal, urlVal string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "dir", "folder", "virtual", "vdir":
		return "dir"
	case "real", "mount", "folder-real":
		return "real"
	case "file":
		return "file"
	case "link", "url":
		return "link"
	case "":
		if urlVal != "" {
			return "link"
		}
		if pathVal != "" {
			if st, err := os.Stat(pathVal); err == nil && !st.IsDir() {
				return "file"
			}
			return "real"
		}
		return "dir"
	}
	return ""
}

func validLinkTarget(u string) bool {
	u = strings.TrimSpace(u)
	if u == "" {
		return false
	}
	if strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") {
		return true
	}
	lower := strings.ToLower(u)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "ftp://") || strings.HasPrefix(lower, "mailto:")
}

// vfsDefaultPath 未显式配置 vfs.file 时，查找配置文件同目录下的 hfs.vfs
func vfsDefaultPath(cfg *Config) string {
	if cfg == nil {
		return ""
	}
	if strings.TrimSpace(cfg.VFSFile) != "" {
		p := trimQuotes(cfg.VFSFile)
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	if cfg.ConfFile != "" {
		return filepath.Join(filepath.Dir(cfg.confPath()), "hfs.vfs")
	}
	return ""
}

// loadVFSTree 解析 hfs.vfs；文件不存在返回 (nil, nil)
func loadVFSTree(file string) (*vfsTree, error) {
	if file == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	type rawDef struct {
		section, typ, pathVal, urlVal, note, flags string
	}
	var defs []rawDef
	var cur *rawDef
	txt := strings.TrimPrefix(string(raw), "\ufeff")
	for _, line := range strings.Split(txt, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			defs = append(defs, rawDef{section: strings.TrimSpace(line[1 : len(line)-1])})
			cur = &defs[len(defs)-1]
			continue
		}
		if cur == nil {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = trimQuotes(v)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "type":
			cur.typ = v
		case "path":
			cur.pathVal = v
		case "url":
			cur.urlVal = v
		case "note", "comment":
			cur.note = v
		case "flags", "flag":
			cur.flags = v
		}
	}

	t := &vfsTree{
		nodes: map[string]*vfsNode{},
		kids:  map[string][]string{},
		path:  file,
	}
	add := func(n *vfsNode) {
		key := vfsKey(n.Path)
		if _, exists := t.nodes[key]; exists {
			return // 先定义的优先（显式优先于隐式补全）
		}
		t.nodes[key] = n
		pk := vfsParentKey(n.Path)
		t.kids[pk] = append(t.kids[pk], key)
	}
	ensureParents := func(p string) bool {
		segs := strings.Split(strings.TrimPrefix(p, "/"), "/")
		for i := 1; i < len(segs); i++ {
			ap := "/" + strings.Join(segs[:i], "/")
			if ap == "/" {
				continue
			}
			key := vfsKey(ap)
			if ex, ok := t.nodes[key]; ok {
				if ex.Type != "dir" {
					return false // 父节点不是目录，子节点无处安放
				}
				continue
			}
			add(&vfsNode{Path: ap, Name: segs[i-1], Type: "dir"})
		}
		return true
	}

	for _, d := range defs {
		if d.section == "" {
			continue
		}
		p := cleanVFSURL(d.section)
		if p == "/" || !validVFSSeg(p) {
			fmt.Printf("[警告] VFS 节点路径无效，已跳过: [%s]\n", d.section)
			continue
		}
		pathVal := strings.TrimSpace(d.pathVal)
		if pathVal != "" {
			if abs, err := filepath.Abs(pathVal); err == nil {
				pathVal = abs
			}
			if runtime.GOOS == "windows" && len(pathVal) == 2 && pathVal[1] == ':' {
				pathVal += `\`
			}
			pathVal = cleanRootPath(pathVal)
		}
		typ := normalizeVFSType(d.typ, pathVal, d.urlVal)
		if typ == "" {
			fmt.Printf("[警告] VFS 节点类型无法识别，已跳过: [%s]\n", d.section)
			continue
		}
		n := &vfsNode{Path: p, Name: path.Base(p), Type: typ, Note: clampNote(d.note), Flags: parseFlags(d.flags)}
		switch typ {
		case "dir":
			// 不需要目标
		case "real", "file":
			if pathVal == "" {
				fmt.Printf("[警告] VFS 节点缺少 path，已跳过: [%s]\n", d.section)
				continue
			}
			n.Target = pathVal
		case "link":
			u := strings.TrimSpace(d.urlVal)
			if u == "" {
				u = strings.TrimSpace(d.pathVal)
			}
			if !validLinkTarget(u) {
				fmt.Printf("[警告] VFS 链接地址无效（仅支持 http/https/ftp/mailto 或站内 / 路径），已跳过: [%s]\n", d.section)
				continue
			}
			n.Target = u
		}
		if !ensureParents(p) {
			fmt.Printf("[警告] VFS 节点父级不是虚拟目录，已跳过: [%s]\n", d.section)
			continue
		}
		key := vfsKey(p)
		if _, dup := t.nodes[key]; dup {
			fmt.Printf("[警告] VFS 节点路径重复，后者被忽略: [%s]\n", d.section)
			continue
		}
		add(n)
		if typ == "real" {
			t.reals = append(t.reals, n.Target)
		} else if typ == "file" {
			t.files = append(t.files, filepath.Dir(n.Target))
		}
	}
	return t, nil
}

func (t *vfsTree) exact(urlPath string) (*vfsNode, bool) {
	if t == nil {
		return nil, false
	}
	t.mu.RLock()
	n, ok := t.nodes[vfsKey(urlPath)]
	t.mu.RUnlock()
	return n, ok
}

func (t *vfsTree) children(urlPath string) []*vfsNode {
	if t == nil {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	keys := t.kids[vfsKey(urlPath)]
	out := make([]*vfsNode, 0, len(keys))
	for _, k := range keys {
		if n := t.nodes[k]; n != nil {
			out = append(out, n)
		}
	}
	return out
}

// matchMount 在 real/file 节点下解析具体磁盘路径：先找最长前缀节点
func (t *vfsTree) matchMount(urlPath string) (*vfsNode, string, bool) {
	if t == nil {
		return nil, "", false
	}
	p := cleanVFSURL(urlPath)
	if p == "/" {
		return nil, "", false
	}
	segs := strings.Split(strings.TrimPrefix(p, "/"), "/")
	t.mu.RLock()
	defer t.mu.RUnlock()
	for i := len(segs); i >= 1; i-- {
		prefix := "/" + strings.Join(segs[:i], "/")
		n := t.nodes[strings.ToLower(prefix)]
		if n == nil {
			continue
		}
		switch n.Type {
		case "real":
			rest := filepath.FromSlash(strings.Join(segs[i:], "/"))
			target := n.Target
			if rest != "" {
				target = filepath.Join(target, rest)
			}
			return n, target, true
		case "file":
			if i == len(segs) {
				return n, n.Target, true
			}
			return nil, "", false
		default:
			// 虚拟目录/链接下没有更深节点时就是不存在
			return nil, "", false
		}
	}
	return nil, "", false
}

// resolveVFS 把 URL 解析到挂载的磁盘路径；纯虚拟节点/链接返回 ok=false
func (s *Server) resolveVFS(urlPath string) (string, *vfsNode, bool) {
	if s == nil || s.vfs == nil {
		return "", nil, false
	}
	p := cleanVFSURL(urlPath)
	if vn, ok := s.vfs.exact(p); ok {
		switch vn.Type {
		case "real":
			if st, err := os.Stat(vn.Target); err == nil && st.IsDir() {
				return vn.Target, vn, true
			}
			return "", vn, false
		case "file":
			return vn.Target, vn, true
		}
		return "", vn, false
	}
	if vn, osPath, ok := s.vfs.matchMount(p); ok {
		root := vn.Target
		if vn.Type == "file" {
			root = filepath.Dir(root)
		}
		if !insideRoot(root, osPath) {
			return "", vn, false
		}
		return osPath, vn, true
	}
	return "", nil, false
}

// vfsRealDirs 返回所有 real/file 挂载目标目录（删除移入回收站时作为额外边界根）
func (s *Server) vfsRealDirs() []string {
	if s == nil || s.vfs == nil {
		return nil
	}
	s.vfs.mu.RLock()
	defer s.vfs.mu.RUnlock()
	return append(append([]string(nil), s.vfs.reals...), s.vfs.files...)
}

// vfsInside 判断磁盘路径是否落在某个 real/file 挂载目标内（供写操作边界校验）
func (s *Server) vfsInside(p string) bool {
	if s == nil || s.vfs == nil || p == "" {
		return false
	}
	s.vfs.mu.RLock()
	dirs := append(append([]string(nil), s.vfs.reals...), s.vfs.files...)
	s.vfs.mu.RUnlock()
	for _, d := range dirs {
		if insideRoot(d, p) {
			return true
		}
	}
	return false
}

// vfsEntryFor 构造虚拟节点的列表项（权限按伪路径 vfs:/... 计算）
func (s *Server) vfsEntryFor(r *http.Request, vn *vfsNode) fileEntry {
	pseudo := vfsPseudo(vn.Path)
	dir := vn.Type == "dir" || vn.Type == "real"
	fe := fileEntry{
		Name: vn.Name, Dir: dir, Icon: iconFor(vn.Name, dir),
		Mask: maskString(s.maskOf(r, pseudo)), GuestMask: maskString(s.cfg.guestMaskFor(pseudo)),
		Note: vn.Note,
	}
	switch vn.Type {
	case "dir":
		fe.Icon = "folder"
		fe.HasSubDir = len(s.vfs.children(vn.Path)) > 0
	case "real":
		fe.Icon = "folder"
		fe.HasSubDir = true
		if st, err := os.Stat(vn.Target); err == nil {
			fe.Modified = st.ModTime().Format(timeFmt)
		}
	case "file":
		if st, err := os.Stat(vn.Target); err == nil {
			fe.Size = st.Size()
			fe.Modified = st.ModTime().Format(timeFmt)
		}
		fe.Hits = s.stats.get(vn.Target)
	case "link":
		fe.Icon = "link"
		fe.Link = true
		fe.URL = vn.Target
	}
	return fe
}

// appendVFSChildren 把当前虚拟路径下的 VFS 子节点追加到目录列表（同名磁盘项让位给 VFS）
func (s *Server) appendVFSChildren(r *http.Request, urlPath string, list []fileEntry) []fileEntry {
	if s.vfs == nil {
		return list
	}
	kids := s.vfs.children(cleanVFSURL(urlPath))
	if len(kids) == 0 {
		return list
	}
	acc, _ := s.accountOf(r)
	existing := map[string]bool{}
	for _, fe := range list {
		existing[strings.ToLower(fe.Name)] = true
	}
	for _, vn := range kids {
		if existing[strings.ToLower(vn.Name)] || vn.Flags.Hidden {
			continue
		}
		pseudo := vfsPseudo(vn.Path)
		cm := s.maskOf(r, pseudo)
		if cm&PermR == 0 {
			if !(vn.Type == "dir" && s.cfg.ruleUnder(acc, pseudo)) {
				continue
			}
		}
		list = append(list, s.vfsEntryFor(r, vn))
	}
	return list
}

// apiFilesVFS 列出纯虚拟目录（或给出链接节点信息）
func (s *Server) apiFilesVFS(w http.ResponseWriter, r *http.Request, vn *vfsNode, urlPath string) {
	pseudo := vfsPseudo(vn.Path)
	mask := s.maskOf(r, pseudo)
	if vn.Type == "link" {
		if mask&PermR == 0 {
			s.deny(w)
			return
		}
		resp := listResp{CurrentMask: maskString(mask), Files: []fileEntry{}}
		jsonOK(w, http.StatusOK, resp)
		return
	}
	if vn.Type != "dir" {
		s.bad(w)
		return
	}
	acc, _ := s.accountOf(r)
	resp := listResp{CurrentMask: maskString(mask), Files: []fileEntry{}}
	var dirs, files []fileEntry
	for _, child := range s.vfs.children(vn.Path) {
		if child.Flags.Hidden {
			continue
		}
		cp := vfsPseudo(child.Path)
		cm := s.maskOf(r, cp)
		if cm&PermR == 0 {
			if !(child.Type == "dir" && s.cfg.ruleUnder(acc, cp)) {
				continue
			}
		}
		fe := s.vfsEntryFor(r, child)
		if fe.Dir {
			dirs = append(dirs, fe)
		} else {
			files = append(files, fe)
		}
	}
	if mask&PermR == 0 && len(dirs)+len(files) == 0 {
		s.deny(w)
		return
	}
	resp.Files = append(append(resp.Files, dirs...), files...)
	jsonOK(w, http.StatusOK, resp)
}

// searchVFSNodes 全局搜索时把有读权限、非 hidden 的 VFS 节点也纳入结果
func (s *Server) searchVFSNodes(r *http.Request, kw string, limit int) []fileEntry {
	if s == nil || s.vfs == nil || limit <= 0 || kw == "" {
		return nil
	}
	acc, _ := s.accountOf(r)
	s.vfs.mu.RLock()
	keys := make([]string, 0, len(s.vfs.nodes))
	for k := range s.vfs.nodes {
		keys = append(keys, k)
	}
	s.vfs.mu.RUnlock()
	sort.Strings(keys)
	var out []fileEntry
	for _, k := range keys {
		if len(out) >= limit {
			break
		}
		vn, ok := s.vfs.exact(k)
		if !ok || vn == nil {
			continue
		}
		if s.vfsFlagsFor(vn.Path).Hidden {
			continue
		}
		if !strings.Contains(strings.ToLower(vn.Name), kw) {
			continue
		}
		pseudo := vfsPseudo(vn.Path)
		cm := s.maskOf(r, pseudo)
		if cm&PermR == 0 {
			if !(vn.Type == "dir" && s.cfg.ruleUnder(acc, pseudo)) {
				continue
			}
		}
		fe := s.vfsEntryFor(r, vn)
		fe.Path = vn.Path
		out = append(out, fe)
	}
	return out
}

// vfsInfo 控制台/启动展示用：返回节点摘要行
func (t *vfsTree) info() []string {
	if t == nil {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	var keys []string
	for k, n := range t.nodes {
		if n != nil {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		n := t.nodes[k]
		line := fmt.Sprintf("%-6s %s", n.Type, n.Path)
		if n.Target != "" {
			line += " -> " + n.Target
		}
		if n.Note != "" {
			line += "  # " + n.Note
		}
		out = append(out, line)
	}
	return out
}

// 当前修改时刻（保留时间引用，后续重载比较 mtime 用）
var _ = time.Now
