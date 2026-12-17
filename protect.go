package main

import (
	"os"
	"path/filepath"
	"strings"
)

// 内置保护名单：命中即不对外暴露，也不允许通过接口写入、改名、删除。
// 这些名称要么存着本机凭据，要么存着本服务自身的口令。
// 与 ini 的 hidden 不同，这一层不可配置关闭，避免"默认共享当前目录"时把密码送出去。
var protectedPatterns = []string{
	// 版本库与凭据目录（.git/config 里就有远端 token）
	".git", ".hg", ".svn", ".ssh", ".aws", ".gnupg", ".docker", ".kube",
	// 环境变量与凭据文件
	".env", ".env.*", ".netrc", ".npmrc", ".pgpass", ".htpasswd", ".my.cnf", ".git-credentials",
	".gitconfig", ".bash_history", ".zsh_history",
	"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "*.ppk",
	// 私钥与证书
	"*.pem", "*.key", "*.pfx", "*.p12", "*.jks", "*.keystore", "*.kdbx", "*.ovpn",
	// 本服务自身的配置（口令明文存放）与运行日志
	"mhfs.ini", "mini-file.ini", "chfs.ini", "ops.log",
	// 普通用户删除文件的回收站目录，只允许在磁盘上查看/清理，不能通过接口读写
	".mhfs-trash",
	// 上传中的临时文件与 HFS 兼容的备注/元数据文件（备注由服务端读取展示，不直接暴露）
	".mhfs-upload-*.tmp",
	"hfs.comments.txt", "descript.ion", "*.comment",
	// 虚拟目录/事件/目录 flags 定义文件，避免被通过网页改写
	"hfs.vfs", "hfs.events", "hfs.tpl", "hfs.flags",
}

func matchAnyPattern(patterns []string, lower string) bool {
	for _, p := range patterns {
		if ok, _ := filepath.Match(p, lower); ok {
			return true
		}
	}
	return false
}

// stripADS 去掉 NTFS 备用数据流后缀：copy2.ini::$DATA 读到的就是 copy2.ini 的内容，
// 只按名字判断的话这一层保护会被一个后缀绕过去。
// 只切真正像"数据流"的写法（:: 形式，或冒号后面跟 $DATA 这类系统流名），
// 免得把 Linux 上合法的 a:b.pem 误判成 a。
func stripADS(name string) string {
	if i := strings.Index(name, "::"); i >= 0 {
		return name[:i]
	}
	if i := strings.IndexByte(name, ':'); i >= 0 && strings.Contains(strings.ToUpper(name[i+1:]), "$") {
		return name[:i]
	}
	return name
}

// isProtectedName 仅按文件名判断是否属于内置保护
func (s *Server) isProtectedName(name string) bool {
	lower := strings.ToLower(strings.TrimRight(stripADS(name), " "))
	if matchAnyPattern(protectedPatterns, lower) {
		return true
	}
	// .ini 默认整体屏蔽：共享目录里随手放的 ini 同样可能带口令。
	// 确实要共享第三方 ini 时，在配置里写 expose.ini = true。
	if !s.allowIniEnabled() && strings.HasSuffix(lower, ".ini") {
		return true
	}
	return false
}

func (s *Server) allowIniEnabled() bool {
	s.protMu.RLock()
	v := s.allowINI
	s.protMu.RUnlock()
	return v
}

func (s *Server) setAllowINI(v bool) {
	s.protMu.Lock()
	s.allowINI = v
	s.protMu.Unlock()
}

// isDeniedName 内置保护 + ini 里的 hidden 规则
func (s *Server) isDeniedName(name string) bool {
	return s.isProtectedName(name) || s.isHidden(name)
}

// isProtectedFile 按文件身份判断，不依赖文件名：能识别自定义配置名、
// 硬链接与 Windows 8.3 短名（mhfs~1.ini 这类绕不过去）
func (s *Server) isProtectedFile(fi os.FileInfo) bool {
	if fi == nil {
		return false
	}
	s.protMu.RLock()
	conf, logf := s.confInfo, s.logInfo
	s.protMu.RUnlock()
	if conf != nil && os.SameFile(fi, conf) {
		return true
	}
	if logf != nil && os.SameFile(fi, logf) {
		return true
	}
	return false
}

// isProtectedEntry 名称或文件身份任一命中保护
func (s *Server) isProtectedEntry(name string, fi os.FileInfo) bool {
	return s.isDeniedName(name) || s.isProtectedFile(fi)
}

// relToRoot 返回 osPath 相对其所属根目录的路径。
// 用全量根（全局 + 每个用户的自定义根），否则用户根里的保护名单会失效。
func (s *Server) relToRoot(osPath string) (string, bool) {
	clean := filepath.Clean(osPath)
	lower := strings.ToLower(clean)
	for _, r := range s.allRoots() {
		rc := filepath.Clean(r)
		if strings.EqualFold(clean, rc) {
			return "", true
		}
		if strings.HasPrefix(lower, strings.ToLower(rc)+string(os.PathSeparator)) {
			if rel, err := filepath.Rel(rc, clean); err == nil {
				return rel, true
			}
		}
	}
	return "", false
}

// isDeniedPath 判断某个 OS 路径是否落在保护范围内：
// 命中配置文件/日志文件本体，或路径中任一段命中保护名单。
// Windows 上还会用 GetLongPathName 还原 8.3 短名再判一次，
// 防止 .env / .ssh 被写成 ENV~1 / SSH~1 绕过名单。
func (s *Server) isDeniedPath(osPath string) bool {
	if osPath == "" {
		return false
	}
	clean := filepath.Clean(osPath)
	if s.isDeniedPathClean(clean) {
		return true
	}
	if lp := longFormPath(clean); lp != "" && !strings.EqualFold(lp, clean) {
		return s.isDeniedPathClean(lp)
	}
	return false
}

func (s *Server) isDeniedPathClean(clean string) bool {
	// 绝对路径里任何一段命中内置保护都拒绝。
	// 否则把根目录直接设为 ~/.ssh 这种，relToRoot 算出来是空串，逐段检查就漏了。
	if s.isProtectedAbsPath(clean) {
		return true
	}
	rel, ok := s.relToRoot(clean)
	if !ok {
		return false
	}
	for _, seg := range strings.Split(rel, string(os.PathSeparator)) {
		if seg == "" || seg == "." {
			continue
		}
		if s.isDeniedName(seg) {
			return true
		}
	}
	return false
}

// isProtectedAbsPath 只看绝对路径段与文件身份，不读根列表，
// 因此可以在持有 cfg.mu 写锁时安全调用（isDeniedPath 会读锁，写锁下会死锁）。
func (s *Server) isProtectedAbsPath(osPath string) bool {
	if osPath == "" {
		return false
	}
	clean := filepath.Clean(osPath)
	names := []string{clean}
	// Windows 8.3 短名按长名同样检查一遍（管理端设根目录等直接调本函数的地方也要挡住）
	if lp := longFormPath(clean); lp != "" && !strings.EqualFold(lp, clean) {
		names = append(names, lp)
	}
	for _, p := range names {
		for _, seg := range strings.Split(p, string(os.PathSeparator)) {
			if seg == "" || seg == "." {
				continue
			}
			if s.isProtectedName(seg) {
				return true
			}
		}
	}
	s.protMu.RLock()
	hasInfo := s.confInfo != nil || s.logInfo != nil
	s.protMu.RUnlock()
	if hasInfo {
		if fi, err := os.Stat(clean); err == nil && s.isProtectedFile(fi) {
			return true
		}
	}
	return false
}
