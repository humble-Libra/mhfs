package main

import (
	"os"
	"path/filepath"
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
		// 未配置 [guest] 时，访客拥有全部权限（与 3.1 实测一致）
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

// findAccount 按名字取账户，guest 缺省时返回 nil（代表匿名全权）
func (c *Config) findAccount(name string) *Account {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.findAccountLocked(name)
}

func (c *Config) findAccountLocked(name string) *Account {
	if name == "" || name == "guest" {
		if a, ok := c.Accounts["guest"]; ok {
			return a
		}
		return nil
	}
	return c.Accounts[name]
}

// guestMaskFor 用于列表里 guestMask 字段
func (c *Config) guestMaskFor(osPath string) PermMask {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if a, ok := c.Accounts["guest"]; ok {
		return c.maskForLocked(a, osPath)
	}
	return PermAll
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
