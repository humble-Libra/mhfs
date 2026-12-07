package main

import (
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

func (c *Config) maskForLocked(acc *Account, osPath string) PermMask {
	if acc == nil {
		// 匿名访客：已经配置了管理员之后，匿名只保留只读，
		// 不能匿名上传或删除；完全没配置账户（直接双击临时分享）才维持原版全权
		if c.hasUserAccountsLocked() {
			return PermR
		}
		return PermAll
	}
	lp := strings.ToLower(osPath)
	best := 0
	var mask PermMask
	if v, ok := acc.Rules["default"]; ok && len(v) > 0 {
		mask = parseMaskName(v[0])
	}
	for _, key := range []string{"none", "r", "w", "d"} {
		for _, dir := range acc.Rules[key] {
			d := strings.ToLower(strings.TrimRight(dir, `\/`))
			if d == "" {
				continue
			}
			if lp == d || strings.HasPrefix(lp, d+`\`) || strings.HasPrefix(lp, d+`/`) {
				if len(d) > best {
					best = len(d)
					mask = parseMaskName(key)
				}
			}
		}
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
	// 精确命中最优先：同时存在 [Admin] 与 [admin] 时结果不应随 map 遍历顺序变化
	if a, ok := c.Accounts[name]; ok {
		return a, true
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

// lookupAccountLocked 大小写不敏感查找（调用方需持锁）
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
		return PermR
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
	lp := strings.ToLower(osPath)
	best := 0
	key := ""
	for _, k := range []string{"none", "r", "w", "d"} {
		for _, dir := range acc.Rules[k] {
			d := strings.ToLower(strings.TrimRight(dir, `\/`))
			if d == "" {
				continue
			}
			if lp == d || strings.HasPrefix(lp, d+`\`) || strings.HasPrefix(lp, d+`/`) {
				if len(d) > best {
					best = len(d)
					key = k
				}
			}
		}
	}
	return key == "none"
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

// insideAnyRoot 真实路径必须落在某个共享根内。
// 写操作前单独再确认一次：resolve 只校验了父目录，落盘时可能穿过目录联接（junction）
// 或符号链接跳到共享目录之外。
func (s *Server) insideAnyRoot(p string) bool {
	for _, r := range s.Roots {
		if insideRoot(r, p) {
			return true
		}
	}
	return false
}

func (s *Server) resolve(urlPath string) (string, bool) {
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

	if len(s.Roots) == 1 {
		p := s.Roots[0]
		if clean != "" && clean != "." {
			p = filepath.Join(p, filepath.FromSlash(clean))
		}
		if !insideRoot(s.Roots[0], p) {
			return "", false
		}
		return p, true
	}
	// 多根目录：第一段是虚拟根名
	if clean == "" || clean == "." {
		return "", true
	}
	segs := strings.SplitN(clean, "/", 2)
	for _, r := range s.Roots {
		if strings.EqualFold(filepath.Base(r), segs[0]) {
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

func maskString(m PermMask) string { return m.String() }
