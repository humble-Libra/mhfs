package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type PermMask uint8

const (
	PermR   PermMask = 1 << 0
	PermW   PermMask = 1 << 1
	PermD   PermMask = 1 << 2
	PermAll          = PermR | PermW | PermD
)

func (p PermMask) String() string {
	s := ""
	if p&PermR != 0 {
		s += "R"
	}
	if p&PermW != 0 {
		s += "W"
	}
	if p&PermD != 0 {
		s += "D"
	}
	return s
}

// parseMaskName 把 rule 名称转成权限位：r=读, w=读写, d=读写删, none=无
// 注意 w/d 是累加的（与原版一致），因此 rwd / rw 这类组合也要能解析
func parseMaskName(name string) PermMask {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" || s == "none" || s == "n" {
		return 0
	}
	hasR := strings.ContainsRune(s, 'r')
	hasW := strings.ContainsRune(s, 'w')
	hasD := strings.ContainsRune(s, 'd')
	switch {
	case hasD:
		return PermAll
	case hasW:
		return PermR | PermW
	case hasR:
		return PermR
	}
	return 0
}

// maskFor 依据账户规则计算某个 OS 路径上的权限（最长前缀优先）
func (c *Config) maskFor(acc *Account, osPath string) PermMask {
	c.mu.RLock()
	m := c.maskForLocked(acc, osPath)
	c.mu.RUnlock()
	return m
}

// longestRule 返回路径命中的最长显式规则键（空串表示只用 rule.default）
func longestRule(acc *Account, osPath string) (string, int) {
	lp := strings.ToLower(osPath)
	key, best := "", 0
	for _, k := range []string{"none", "r", "w", "d"} {
		for _, dir := range acc.Rules[k] {
			d := strings.ToLower(strings.TrimRight(dir, `\/`))
			if d == "" || len(d) <= best {
				continue
			}
			if lp == d || strings.HasPrefix(lp, d+`\`) || strings.HasPrefix(lp, d+`/`) {
				key, best = k, len(d)
			}
		}
	}
	return key, best
}

func (c *Config) maskForLocked(acc *Account, osPath string) PermMask {
	if acc == nil {
		// 匿名访客：一旦建了账户（有管理员），默认零权限，必须由管理员显式开启；
		// 完全没配置账户（直接双击临时分享）才维持全权，否则开箱就用不了
		if c.hasUserAccountsLocked() {
			return 0
		}
		return PermAll
	}
	// 管理员不受 rule.* 约束；共享根与保护名单仍然生效
	if acc.IsAdmin() {
		return PermAll
	}
	var mask PermMask
	if v, ok := acc.Rules["default"]; ok && len(v) > 0 {
		mask = parseMaskName(v[0])
	}
	if k, _ := longestRule(acc, osPath); k != "" {
		mask = parseMaskName(k)
	}
	return mask
}

// findAccount 按名字取账户，大小写不敏感。
// 第二个返回值 ok=false 表示 "具名账户不存在"——账户被删除或改名后，
// 旧 JWT 里的名字就落在这里，调用方必须按无权限处理。
// 注意它不能和 "匿名且未配置 [guest]" 混为一谈，后者要按默认策略处理
// （已配置管理员时只读），否则 [Guest] 这类大小写笔误会把匿名用户的权限从 none 抬上去。
// findNameFold 按大小写不敏感找已存在的段名，返回第一个命中的原名。
// 只在 loadConfig（单线程）里用，不加锁。
func (c *Config) findNameFold(name string) (string, bool) {
	for k := range c.Accounts {
		if strings.EqualFold(k, name) {
			return k, true
		}
	}
	return "", false
}

func (c *Config) findAccount(name string) (*Account, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.findAccountLocked(name)
}

func (c *Config) findAccountLocked(name string) (*Account, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		// 匿名：配了 [guest] 就套用它的规则；
		// 没配时由 maskForLocked 决定——有管理员账户则只读，否则维持全权
		if a, ok := c.lookupAccountLocked("guest"); ok {
			return a, true
		}
		return nil, true
	}
	if a, ok := c.lookupAccountLocked(name); ok {
		return a, true
	}
	// guest 是匿名的别名，大小写写错也应视为那段配置生效
	if strings.EqualFold(name, "guest") {
		return nil, true
	}
	return nil, false
}

// lookupAccountLocked 大小写不敏感查找（调用方需持锁）；同名的精确项优先
func (c *Config) lookupAccountLocked(name string) (*Account, bool) {
	if a, ok := c.Accounts[name]; ok {
		return a, true
	}
	for k, a := range c.Accounts {
		if strings.EqualFold(k, name) {
			return a, true
		}
	}
	return nil, false
}

// guestMaskFor 用于列表里 guestMask 字段：与实际鉴权走同一套判断
func (c *Config) guestMaskFor(osPath string) PermMask {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if a, ok := c.lookupAccountLocked("guest"); ok {
		return c.maskForLocked(a, osPath)
	}
	if c.hasUserAccountsLocked() {
		return 0
	}
	return PermAll
}

// hasUserAccountsLocked 除了 guest 之外是否还存在账户（即是否已配置管理员）
func (c *Config) hasUserAccountsLocked() bool {
	for k := range c.Accounts {
		if !strings.EqualFold(k, "guest") {
			return true
		}
	}
	return false
}

// explicitNoneLocked 该路径当前生效的规则是不是 rule.none（只看显式规则）
// 用于删除目录前判断"里面有没有被单独禁掉的子项"；
// default=none 不算，否则每次删整个共享目录都会被拦
func (c *Config) explicitNoneLocked(acc *Account, osPath string) bool {
	if acc == nil {
		return false
	}
	k, _ := longestRule(acc, osPath)
	return k == "none"
}

func (c *Config) explicitNone(acc *Account, osPath string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.explicitNoneLocked(acc, osPath)
}

// insideRoot 防止符号链接/目录联接把真实路径指到共享目录之外
func insideRoot(root, p string) bool {
	rr, err := filepath.EvalSymlinks(root)
	if err != nil {
		rr = root
	}
	cur := p
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	real, err := filepath.EvalSymlinks(cur)
	if err != nil {
		real = cur
	}
	rel, err := filepath.Rel(rr, real)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// insideAny 真实路径必须落在给定的某个根内。
// 写操作前单独再确认一次：resolve 只校验了父目录，落盘时可能穿过目录联接（junction）
// 或符号链接跳到根目录之外。
func insideAny(roots []string, p string) bool {
	for _, r := range roots {
		if insideRoot(r, p) {
			return true
		}
	}
	return false
}

// insideAnyRoot 全局共享根版本，保留给不依赖请求的调用点与测试
func (s *Server) insideAnyRoot(p string) bool { return insideAny(s.Roots, p) }

// cleanRootPath 统一根路径写法：Windows 盘符根补成 "D:\"，避免 filepath.Clean("D:") 变成相对路径
func cleanRootPath(p string) string {
	p = filepath.Clean(strings.TrimSpace(p))
	if runtime.GOOS == "windows" && len(p) == 2 && p[1] == ':' {
		p += `\`
	}
	return p
}

// rootName 根在 URL 里的展示名：Windows 盘符显示 D:，其余用目录名
func rootName(root string) string {
	clean := filepath.Clean(root)
	if runtime.GOOS == "windows" && len(clean) == 3 && clean[1] == ':' && (clean[2] == '\\' || clean[2] == '/') {
		return clean[:2]
	}
	base := filepath.Base(clean)
	if base == "." || base == string(os.PathSeparator) || base == "" {
		return clean
	}
	return base
}

// rootTag 根在 URL / 分享链接里的名字。
// 同名的根（D:\share 与 E:\share）会撞名，此时追加路径短哈希区分，
// 否则多根用户与分享链接可能解析到另一个同名根。
func rootTag(root string, roots []string) string {
	name := rootName(root)
	n := 0
	for _, r := range roots {
		if strings.EqualFold(rootName(r), name) {
			n++
		}
	}
	if n <= 1 {
		return name
	}
	h := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(root))))
	return name + "-" + hex.EncodeToString(h[:3])
}

// rootsForLocked 调用方已持锁时使用
func (c *Config) rootsForLocked(acc *Account) []string {
	if acc != nil && len(acc.Roots) > 0 {
		return append([]string(nil), acc.Roots...)
	}
	return append([]string(nil), c.RootPaths...)
}

// rootsForAcc 账户的有效浏览根：有自定义根就用它，否则回落到全局 shared path
func (c *Config) rootsForAcc(acc *Account) []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.rootsForLocked(acc)
}

func (s *Server) rootsOf(r *http.Request) []string {
	acc, _ := s.accountOf(r)
	return s.cfg.rootsForAcc(acc)
}

func (s *Server) resolveFor(r *http.Request, urlPath string) (string, bool) {
	// 虚拟目录里的真实挂载/单文件节点优先于磁盘根解析
	if p, _, ok := s.resolveVFS(urlPath); ok {
		return p, true
	}
	return resolveIn(s.rootsOf(r), urlPath)
}

func (s *Server) insideFor(r *http.Request, p string) bool {
	return insideAny(s.rootsOf(r), p) || s.vfsInside(p)
}

// insideRootsOrVFS 供不依赖 http.Request 的调用点（WebDAV）使用
func (s *Server) insideRootsOrVFS(roots []string, p string) bool {
	return insideAny(roots, p) || s.vfsInside(p)
}

// allRoots 全局根与所有账户自定义根的并集。
// 分享链接由签名授权，可能指向用户的私有根，解析时按这个集合做边界校验。
func (s *Server) allRoots() []string {
	out := append([]string(nil), s.Roots...)
	seen := map[string]bool{}
	for _, p := range out {
		seen[strings.ToLower(filepath.Clean(p))] = true
	}
	s.cfg.mu.RLock()
	for _, a := range s.cfg.Accounts {
		if a == nil {
			continue
		}
		for _, p := range a.Roots {
			k := strings.ToLower(filepath.Clean(p))
			if !seen[k] {
				seen[k] = true
				out = append(out, p)
			}
		}
	}
	s.cfg.mu.RUnlock()
	return out
}

func resolveIn(roots []string, urlPath string) (string, bool) {
	urlPath = filepath.ToSlash(urlPath)
	if !strings.HasPrefix(urlPath, "/") {
		urlPath = "/" + urlPath
	}
	// 先逐段检查：拒绝 ".."，以及 Windows 会被规范化掉的结尾点/空格
	// （".git." / "abc " 会被系统当成 ".git" / "abc"，可绕过 hidden 与路径判断）
	for _, seg := range strings.Split(urlPath, "/") {
		if seg == ".." {
			return "", false
		}
		// Windows 文件名不允许冒号，出现冒号只可能是 NTFS 备用数据流
		// （x.ini::$DATA 读的是同一个文件的内容），这里直接拒绝整类写法
		if runtime.GOOS == "windows" && strings.ContainsRune(seg, ':') {
			return "", false
		}
		if seg != "." && seg != "" && strings.TrimRight(seg, ". ") != seg {
			return "", false
		}
	}
	clean := filepath.ToSlash(filepath.Clean(urlPath))
	clean = strings.TrimPrefix(clean, "/")

	if len(roots) == 0 {
		return "", false
	}
	if len(roots) == 1 {
		p := roots[0]
		if clean != "" && clean != "." {
			p = filepath.Join(p, filepath.FromSlash(clean))
		}
		if !insideRoot(roots[0], p) {
			return "", false
		}
		return p, true
	}
	// 多根目录：第一段是虚拟根名
	if clean == "" || clean == "." {
		return "", true
	}
	segs := strings.SplitN(clean, "/", 2)
	for _, r := range roots {
		if strings.EqualFold(rootTag(r, roots), segs[0]) || strings.EqualFold(rootName(r), segs[0]) || strings.EqualFold(filepath.Base(r), segs[0]) {
			p := r
			if len(segs) == 2 {
				p = filepath.Join(r, filepath.FromSlash(segs[1]))
			}
			if !insideRoot(r, p) {
				return "", false
			}
			return p, true
		}
	}
	return "", false
}

// resolve 全局根版本，保留给启动检查、测试等不依赖请求的场景
func (s *Server) resolve(urlPath string) (string, bool) {
	return resolveIn(s.Roots, urlPath)
}

// ruleAt 该路径上是否有"正好落在这里"的显式规则（不含从父目录继承来的）
func ruleAt(acc *Account, osPath string) (string, bool) {
	if acc == nil {
		return "", false
	}
	lp := strings.ToLower(strings.TrimRight(filepath.Clean(osPath), `\/`))
	for _, k := range []string{"none", "r", "w", "d"} {
		for _, d := range acc.Rules[k] {
			dl := strings.ToLower(strings.TrimRight(filepath.Clean(d), `\/`))
			if dl != "" && dl == lp {
				return k, true
			}
		}
	}
	return "", false
}

// ruleUnder 该账户是否有显式规则落在这个目录之下。
// 用于列表"穿透"：用户只被授权深层目录时，上层目录本身不可读，
// 但仍要能在列表里看到通往该目录的那一层，否则登录后是一片空白。
func (c *Config) ruleUnder(acc *Account, osPath string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if acc == nil {
		return false
	}
	lp := strings.ToLower(filepath.Clean(osPath))
	for k, list := range acc.Rules {
		if k == "default" {
			continue
		}
		for _, d := range list {
			dl := strings.ToLower(filepath.Clean(d))
			if strings.HasPrefix(dl, lp+`\`) || strings.HasPrefix(dl, lp+`/`) {
				return true
			}
		}
	}
	return false
}

// adminCountLocked 统计管理员数量（调用方需持锁），用于"最后一个管理员"保护
func (c *Config) adminCountLocked() int {
	n := 0
	for _, a := range c.Accounts {
		if a != nil && !strings.EqualFold(a.Name, "guest") && a.IsAdmin() {
			n++
		}
	}
	return n
}

// managesPath 该账户是否被委派管理这个目录（自身或其子目录）
func (a *Account) managesPath(osPath string) bool {
	if a == nil {
		return false
	}
	lp := strings.ToLower(filepath.Clean(osPath))
	for _, d := range a.Manage {
		d = strings.ToLower(filepath.Clean(d))
		if d == "" {
			continue
		}
		if lp == d || strings.HasPrefix(lp, d+`\`) || strings.HasPrefix(lp, d+`/`) {
			return true
		}
	}
	return false
}

// subsetMask 授出权限是否不超过自身权限（子集原则）
func subsetMask(own, grant PermMask) bool {
	return grant&^own == 0
}

func maskString(m PermMask) string { return m.String() }
