package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// WebDAV：给 Windows 资源管理器 / Finder / rclone 等客户端用。
// 鉴权可选 Basic 或已登录的 JWT cookie，权限仍走 account.go 的 R/W/D 规则。

const davPrefix = "/webdav"

func davErr(w http.ResponseWriter, msg string, code int) { http.Error(w, msg, code) }

// davAuth 解析凭据，返回账户（匿名为空账户或 nil）、用于日志的用户名、是否放行
func (s *Server) davAuth(r *http.Request) (*Account, string, bool) {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Basic ") {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(h[len("Basic "):]))
		if err != nil {
			return nil, "", false
		}
		user, pwd, ok := strings.Cut(string(raw), ":")
		user = strings.TrimSpace(user)
		if !ok || user == "" {
			return nil, "", false
		}
		acc, found := s.cfg.findAccount(user)
		if !found || acc == nil {
			return nil, "", false
		}
		if !verifyPassword(acc.Password, pwd) {
			return nil, "", false
		}
		return acc, acc.Name, true
	}
	user, ver := currentUser(r)
	if user == "" {
		acc, _ := s.cfg.findAccount("")
		return acc, "", true
	}
	acc, found := s.cfg.findAccount(user)
	if !found || acc == nil || acc.Ver != ver {
		return nil, user, false
	}
	return acc, acc.Name, true
}

// davPaths 把 /webdav/xxx 还原成共享内的 URL 路径
func davPaths(r *http.Request) (string, bool) {
	p := normalizeURLPath(strings.TrimPrefix(r.URL.Path, davPrefix))
	if hasBadSegment(p) {
		return "", false
	}
	return p, true
}

func (s *Server) davResolve(acc *Account, urlPath string) (string, bool) {
	// VFS 挂载节点（real/file）优先；挂载目标本身已做 insideRoot 校验
	if p, _, ok := s.resolveVFS(urlPath); ok && p != "" {
		if s.isDeniedPath(p) {
			return "", false
		}
		return p, true
	}
	roots := s.cfg.rootsForAcc(acc)
	osPath, ok := resolveIn(roots, urlPath)
	if !ok {
		return "", false
	}
	if osPath != "" && (s.isDeniedPath(osPath) || !insideAny(roots, osPath)) {
		return "", false
	}
	return osPath, true
}

// davMask 兼容多根虚拟目录：空路径按第一个根判断
func (s *Server) davMask(acc *Account, osPath string) PermMask {
	if osPath == "" {
		return PermR
	}
	return s.cfg.maskFor(acc, osPath)
}

func davHref(urlPath string) string {
	if urlPath == "/" {
		return davPrefix + "/"
	}
	return (&url.URL{Path: davPrefix + urlPath}).EscapedPath()
}

func davEtag(st os.FileInfo) string {
	return `"` + strconv.FormatInt(st.Size(), 16) + "-" + strconv.FormatInt(st.ModTime().UnixNano(), 16) + `"`
}

func davContentType(name string) string {
	if t := mime.TypeByExtension(strings.ToLower(path.Ext(name))); t != "" {
		return t
	}
	return "application/octet-stream"
}

type davProp struct {
	href    string
	name    string
	dir     bool
	size    int64
	modTime time.Time
	etag    string
}

func davPropOf(href string, st os.FileInfo) davProp {
	return davProp{href: href, name: st.Name(), dir: st.IsDir(), size: st.Size(),
		modTime: st.ModTime(), etag: davEtag(st)}
}

func writeDavPropfind(w http.ResponseWriter, props []davProp) {
	w.Header().Set("Content-Type", `application/xml; charset=utf-8`)
	w.WriteHeader(http.StatusMultiStatus)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n<D:multistatus xmlns:D=\"DAV:\">\n")
	for _, p := range props {
		b.WriteString("  <D:response>\n    <D:href>" + escXML(p.href) + "</D:href>\n")
		b.WriteString("    <D:propstat>\n      <D:prop>\n")
		b.WriteString("        <D:displayname>" + escXML(p.name) + "</D:displayname>\n")
		if p.dir {
			b.WriteString("        <D:resourcetype><D:collection/></D:resourcetype>\n")
		} else {
			b.WriteString("        <D:resourcetype/>\n")
			b.WriteString("        <D:getcontentlength>" + strconv.FormatInt(p.size, 10) + "</D:getcontentlength>\n")
			b.WriteString("        <D:getcontenttype>" + escXML(davContentType(p.name)) + "</D:getcontenttype>\n")
		}
		b.WriteString("        <D:getlastmodified>" + p.modTime.UTC().Format(http.TimeFormat) + "</D:getlastmodified>\n")
		b.WriteString("        <D:getetag>" + escXML(p.etag) + "</D:getetag>\n")
		b.WriteString("        <D:supportedlock><D:lockentry><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockentry></D:supportedlock>\n")
		b.WriteString("      </D:prop>\n      <D:status>HTTP/1.1 200 OK</D:status>\n    </D:propstat>\n  </D:response>\n")
	}
	b.WriteString("</D:multistatus>\n")
	io.WriteString(w, b.String())
}

func escXML(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (s *Server) davPropfind(w http.ResponseWriter, r *http.Request, acc *Account, urlPath string) {
	roots := s.cfg.rootsForAcc(acc)
	depth := strings.ToLower(strings.TrimSpace(r.Header.Get("Depth")))
	if depth == "" || depth == "infinity" {
		depth = "1"
	}
	// VFS 纯虚拟目录 / 链接节点：没有磁盘路径，直接按节点树生成 PROPFIND
	if s.vfs != nil {
		if vn, exact := s.vfs.exact(urlPath); exact && (vn.Type == "dir" || vn.Type == "link") {
			if s.cfg.maskFor(acc, vfsPseudo(vn.Path))&PermR == 0 {
				davErr(w, "permission denied", http.StatusForbidden)
				return
			}
			now := time.Now()
			props := []davProp{{href: davHref(urlPath), name: vn.Name, dir: true, modTime: now, etag: `"vfs"`}}
			if vn.Type == "dir" && depth != "0" {
				for _, ch := range s.vfs.children(vn.Path) {
					if ch.Flags.Hidden || s.vfsFlagsFor(ch.Path).Hidden {
						continue
					}
					if s.cfg.maskFor(acc, vfsPseudo(ch.Path))&PermR == 0 {
						continue
					}
					dir := ch.Type == "dir" || ch.Type == "real"
					props = append(props, davProp{href: davHref(ch.Path), name: ch.Name, dir: dir, modTime: now, etag: `"vfs"`})
				}
			}
			writeDavPropfind(w, props)
			return
		}
	}
	osPath, ok := s.davResolve(acc, urlPath)
	if !ok {
		davErr(w, "invalid path", http.StatusBadRequest)
		return
	}

	var props []davProp
	if osPath == "" {
		// 多根：虚拟顶层，列出各个根与顶层 VFS 节点
		for _, root := range roots {
			st, err := os.Stat(root)
			if err != nil || s.davMask(acc, root)&PermR == 0 {
				continue
			}
			props = append(props, davPropOf(davHref("/"+rootName(root)), st))
		}
		if s.vfs != nil {
			now := time.Now()
			for _, vn := range s.vfs.children("/") {
				if vn.Flags.Hidden || s.vfsFlagsFor(vn.Path).Hidden {
					continue
				}
				if s.cfg.maskFor(acc, vfsPseudo(vn.Path))&PermR == 0 {
					continue
				}
				dir := vn.Type == "dir" || vn.Type == "real"
				props = append(props, davProp{href: davHref(vn.Path), name: vn.Name, dir: dir, modTime: now, etag: `"vfs"`})
			}
		}
		writeDavPropfind(w, props)
		return
	}
	st, err := os.Stat(osPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s.davMask(acc, osPath)&PermR == 0 {
		davErr(w, "permission denied", http.StatusForbidden)
		return
	}
	props = append(props, davPropOf(davHref(urlPath), st))
	if st.IsDir() && depth != "0" {
		if ents, err := os.ReadDir(osPath); err == nil {
			sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
			for _, e := range ents {
				child := filepath.Join(osPath, e.Name())
				fi, err := e.Info()
				// 保护名单、hidden、身份保护的配置文件（含自定义配置名）、指向共享外的链接、无读权限的项都不列
				if err != nil || s.isProtectedEntry(e.Name(), fi) {
					continue
				}
				if fi.Mode()&os.ModeSymlink != 0 && !s.insideRootsOrVFS(roots, child) {
					continue
				}
				if s.davMask(acc, child)&PermR == 0 {
					continue
				}
				if s.flagsFor(path.Join(urlPath, e.Name()), child).Hidden {
					continue // hfs.flags: hidden
				}
				props = append(props, davPropOf(davHref(path.Join(urlPath, e.Name())), fi))
			}
		}
		// 当前目录下的 VFS 虚拟节点也列出来（WebDAV 客户端可见虚拟目录/链接）
		if s.vfs != nil {
			now := time.Now()
			for _, vn := range s.vfs.children(urlPath) {
				if vn.Flags.Hidden || s.vfsFlagsFor(vn.Path).Hidden {
					continue
				}
				if s.cfg.maskFor(acc, vfsPseudo(vn.Path))&PermR == 0 {
					continue
				}
				dir := vn.Type == "dir" || vn.Type == "real"
				props = append(props, davProp{href: davHref(vn.Path), name: vn.Name, dir: dir, modTime: now, etag: `"vfs"`})
			}
		}
	}
	writeDavPropfind(w, props)
}

func (s *Server) davGet(w http.ResponseWriter, r *http.Request, acc *Account, urlPath string) {
	osPath, ok := s.davResolve(acc, urlPath)
	if !ok || osPath == "" || s.hasHiddenSegment(urlPath) {
		http.NotFound(w, r)
		return
	}
	st, err := os.Stat(osPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if st.IsDir() {
		davErr(w, "is a collection", http.StatusMethodNotAllowed)
		return
	}
	if s.davMask(acc, osPath)&PermR == 0 {
		davErr(w, "permission denied", http.StatusForbidden)
		return
	}
	fl := s.flagsFor(urlPath, osPath)
	if fl.NoDL {
		davErr(w, "download disabled", http.StatusForbidden)
		return
	}
	f, err := os.Open(osPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if !fl.NoLog {
		s.opsLog(r, davUserName(acc), "webdav download", urlPath)
	}
	if textTypes[strings.ToLower(path.Ext(st.Name()))] {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", davContentType(st.Name()))
	}
	w.Header().Set("Content-Disposition", "inline; filename=\""+safeFilename(st.Name())+"\"")
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}

func davUserName(acc *Account) string {
	if acc == nil {
		return ""
	}
	return acc.Name
}

func (s *Server) davPut(w http.ResponseWriter, r *http.Request, acc *Account, urlPath string) {
	if urlPath == "/" || s.hasHiddenSegment(urlPath) {
		davErr(w, "invalid path", http.StatusForbidden)
		return
	}
	osPath, ok := s.davResolve(acc, urlPath)
	if !ok || osPath == "" {
		davErr(w, "invalid path", http.StatusBadRequest)
		return
	}
	parent := filepath.Dir(osPath)
	pst, err := os.Stat(parent)
	if err != nil || !pst.IsDir() {
		davErr(w, "conflict: parent collection missing", http.StatusConflict)
		return
	}
	if s.davMask(acc, parent)&PermW == 0 {
		davErr(w, "permission denied", http.StatusForbidden)
		return
	}
	created := false
	if st, err := os.Stat(osPath); err == nil {
		if st.IsDir() {
			davErr(w, "is a collection", http.StatusMethodNotAllowed)
			return
		}
		if s.davMask(acc, osPath)&PermW == 0 {
			davErr(w, "permission denied", http.StatusForbidden)
			return
		}
	} else {
		created = true
	}

	// 先写临时文件再改名：中途失败不会毁掉原文件
	tmp, err := os.CreateTemp(parent, ".mhfs-put-*.tmp")
	if err != nil {
		davErr(w, "cannot write", http.StatusInternalServerError)
		return
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpName)
	}()

	var n int64
	if s.cfg.MaxUpload > 0 {
		limit := int64(s.cfg.MaxUpload) << 20
		n, err = io.Copy(tmp, io.LimitReader(r.Body, limit+1))
		r.Body.Close()
		if err == nil && n > limit {
			davErr(w, "upload too large", http.StatusRequestEntityTooLarge)
			return
		}
	} else {
		n, err = io.Copy(tmp, r.Body)
	}
	_ = n
	if err != nil || tmp.Close() != nil || !s.insideRootsOrVFS(s.cfg.rootsForAcc(acc), osPath) {
		davErr(w, "write failed", http.StatusInternalServerError)
		return
	}
	if err := os.Rename(tmpName, osPath); err != nil {
		// Windows 上目标被占用时 Rename 会失败，退化为覆盖写
		if werr := replaceFile(tmpName, osPath); werr != nil {
			davErr(w, "cannot rename", http.StatusInternalServerError)
			return
		}
	}
	if created {
		w.WriteHeader(http.StatusCreated)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
	s.opsLog(r, davUserName(acc), "webdav upload", urlPath)
}

// replaceFile 尽量原地覆盖（Windows 下 os.Rename 不能覆盖已存在文件）
func replaceFile(src, dst string) error {
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(src, dst)
}

func (s *Server) davMkcol(w http.ResponseWriter, r *http.Request, acc *Account, urlPath string) {
	if urlPath == "/" || s.hasHiddenSegment(urlPath) {
		davErr(w, "invalid path", http.StatusForbidden)
		return
	}
	osPath, ok := s.davResolve(acc, urlPath)
	if !ok || osPath == "" {
		davErr(w, "invalid path", http.StatusBadRequest)
		return
	}
	if _, err := os.Stat(osPath); err == nil {
		davErr(w, "already exists", http.StatusMethodNotAllowed)
		return
	}
	if s.davMask(acc, filepath.Dir(osPath))&PermW == 0 {
		davErr(w, "permission denied", http.StatusForbidden)
		return
	}
	if err := os.Mkdir(osPath, 0o755); err != nil {
		davErr(w, "cannot create", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusCreated)
	s.opsLog(r, davUserName(acc), "webdav mkcol", urlPath)
}

func (s *Server) davDelete(w http.ResponseWriter, r *http.Request, acc *Account, urlPath string) {
	if urlPath == "/" {
		davErr(w, "refuse to delete root", http.StatusForbidden)
		return
	}
	osPath, ok := s.davResolve(acc, urlPath)
	if !ok || osPath == "" {
		davErr(w, "invalid path", http.StatusBadRequest)
		return
	}
	st, err := os.Stat(osPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s.davMask(acc, osPath)&PermD == 0 {
		davErr(w, "permission denied", http.StatusForbidden)
		return
	}
	if st.IsDir() {
		if p, found := s.noneChild(acc, osPath); found {
			davErr(w, "denied by rule on "+p, http.StatusForbidden)
			return
		}
	}
	if acc != nil && acc.IsAdmin() {
		// 管理组删除才是真正删除
		if err := s.davRemoveAll(osPath); err != nil {
			davErr(w, "delete failed", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		s.opsLog(r, davUserName(acc), "webdav delete", urlPath)
		return
	}
	// 普通用户/匿名删除：与 Windows 删除一致，先移入回收站
	if _, err := s.moveToTrash(append(s.cfg.rootsForAcc(acc), s.vfsRealDirs()...), osPath, urlPath, davUserName(acc)); err != nil {
		davErr(w, "delete failed", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
	s.opsLog(r, davUserName(acc), "webdav delete (recycle bin)", urlPath)
}

// davRemoveAll 自己走一遍，避免 os.RemoveAll 顺着目录联接删到共享目录外
func (s *Server) davRemoveAll(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return os.Remove(p)
	}
	// 目录联接在 Windows 上也可能是目录形态：真实路径跑出所有根就只删链接
	if !s.insideRootsOrVFS(s.allRoots(), p) {
		return os.Remove(p)
	}
	ents, err := os.ReadDir(p)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if err := s.davRemoveAll(filepath.Join(p, e.Name())); err != nil {
			return err
		}
	}
	return os.Remove(p)
}

// davDestination 解析 COPY/MOVE 的 Destination 头
func davDestination(r *http.Request) (string, bool) {
	dst := r.Header.Get("Destination")
	if dst == "" {
		return "", false
	}
	var p string
	if strings.HasPrefix(dst, "/") {
		p = dst
	} else if strings.HasPrefix(dst, "http://") || strings.HasPrefix(dst, "https://") {
		u, err := url.Parse(dst)
		if err != nil {
			return "", false
		}
		p = u.Path
	} else {
		return "", false
	}
	if !strings.HasPrefix(p, davPrefix+"/") {
		return "", false
	}
	p = normalizeURLPath(strings.TrimPrefix(p, davPrefix))
	if hasBadSegment(p) {
		return "", false
	}
	u, err := url.PathUnescape(p)
	if err != nil {
		return "", false
	}
	return normalizeURLPath(u), true
}

func (s *Server) davCopyMove(w http.ResponseWriter, r *http.Request, acc *Account, srcURL string, move bool) {
	if srcURL == "/" {
		davErr(w, "invalid source", http.StatusForbidden)
		return
	}
	srcPath, ok := s.davResolve(acc, srcURL)
	if !ok || srcPath == "" {
		davErr(w, "invalid source", http.StatusBadRequest)
		return
	}
	st, err := os.Stat(srcPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s.davMask(acc, srcPath)&PermR == 0 {
		davErr(w, "permission denied", http.StatusForbidden)
		return
	}
	dstURL, ok := davDestination(r)
	if !ok || dstURL == "/" || s.hasHiddenSegment(dstURL) {
		davErr(w, "invalid destination", http.StatusBadRequest)
		return
	}
	dstPath, ok := s.davResolve(acc, dstURL)
	if !ok || dstPath == "" {
		davErr(w, "invalid destination", http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(strings.ToLower(dstPath), strings.ToLower(srcPath)+string(os.PathSeparator)) {
		davErr(w, "cannot copy into itself", http.StatusConflict)
		return
	}
	// 目录里若含 rule.none 保护项，COPY 会把文件复制到规则外变成可读，
	// MOVE 则会连同规则一起搬走，两种都拒绝
	if st.IsDir() {
		if p, found := s.noneChild(acc, srcPath); found {
			davErr(w, "denied by rule on "+p, http.StatusForbidden)
			return
		}
	}
	if s.davMask(acc, filepath.Dir(dstPath))&PermW == 0 {
		davErr(w, "permission denied", http.StatusForbidden)
		return
	}
	overwrite := strings.EqualFold(strings.TrimSpace(r.Header.Get("Overwrite")), "T")
	_, statErr := os.Stat(dstPath)
	if statErr == nil {
		if !overwrite {
			davErr(w, "destination exists", http.StatusPreconditionFailed)
			return
		}
		if s.davMask(acc, dstPath)&PermD == 0 {
			davErr(w, "permission denied", http.StatusForbidden)
			return
		}
	}
	created := statErr != nil
	if move {
		if err := os.Rename(srcPath, dstPath); err != nil {
			// 跨盘移动：复制后删除
			if err := s.davCopyTree(srcPath, dstPath); err != nil {
				davErr(w, "move failed", http.StatusInternalServerError)
				return
			}
			if err := s.davRemoveAll(srcPath); err != nil {
				davErr(w, "move failed", http.StatusInternalServerError)
				return
			}
		}
	} else if err := s.davCopyTree(srcPath, dstPath); err != nil {
		davErr(w, "copy failed", http.StatusInternalServerError)
		return
	}
	if created {
		w.WriteHeader(http.StatusCreated)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
	action := "webdav copy"
	if move {
		action = "webdav move"
	}
	s.opsLog(r, davUserName(acc), action, srcURL+" -> "+dstURL)
}

func (s *Server) davCopyTree(src, dst string) error {
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil // 符号链接不复制，避免把共享外的内容带进来
	}
	// 源本身就是受保护对象（自定义配置名的配置文件等）时不复制，避免复制出来的新文件脱离身份保护
	if s.isProtectedEntry(filepath.Base(src), fi) {
		return nil
	}
	if fi.IsDir() {
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return err
		}
		ents, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range ents {
			child := filepath.Join(src, e.Name())
			info, ierr := e.Info()
			// 目录里的保护对象同样跳过（配置文件/日志/hidden/.ini 等不能借 COPY 洗白成普通文件）
			if ierr == nil && s.isProtectedEntry(e.Name(), info) {
				continue
			}
			if err := s.davCopyTree(child, filepath.Join(dst, e.Name())); err != nil {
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
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, fi.Mode().Perm())
}

// LOCK/UNLOCK 只做协议应答：单用户场景不做真正的锁表，避免客户端写操作被卡住
func (s *Server) davLock(w http.ResponseWriter, r *http.Request, acc *Account, urlPath string) {
	b := make([]byte, 16)
	rand.Read(b)
	token := "opaquelocktoken:" + hex.EncodeToString(b)
	w.Header().Set("Lock-Token", "<"+token+">")
	w.Header().Set("Content-Type", `application/xml; charset=utf-8`)
	w.WriteHeader(http.StatusOK)
	io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?>
<D:prop xmlns:D="DAV:"><D:lockdiscovery><D:activelock>
<D:locktype><D:write/></D:locktype><D:lockscope><D:exclusive/></D:lockscope>
<D:depth>infinity</D:depth><D:timeout>Second-600</D:timeout>
<D:locktoken><D:href>`+escXML(token)+`</D:href></D:locktoken>
</D:activelock></D:lockdiscovery></D:prop>`)
}

// handleWebdav /webdav/ 入口
func (s *Server) handleWebdav(w http.ResponseWriter, r *http.Request) {
	acc, _, ok := s.davAuth(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="Mini File"`)
		davErr(w, "authentication required", http.StatusUnauthorized)
		return
	}
	urlPath, ok := davPaths(r)
	if !ok {
		davErr(w, "invalid path", http.StatusBadRequest)
		return
	}
	const allow = "OPTIONS, GET, HEAD, PUT, DELETE, PROPFIND, PROPPATCH, MKCOL, COPY, MOVE, LOCK, UNLOCK"
	switch r.Method {
	case http.MethodOptions:
		w.Header().Set("DAV", "1, 2")
		w.Header().Set("MS-Author-Via", "DAV")
		w.Header().Set("Allow", allow)
		w.WriteHeader(http.StatusOK)
	case "PROPFIND":
		s.davPropfind(w, r, acc, urlPath)
	case http.MethodGet, http.MethodHead:
		s.davGet(w, r, acc, urlPath)
	case http.MethodPut:
		s.davPut(w, r, acc, urlPath)
	case "MKCOL":
		s.davMkcol(w, r, acc, urlPath)
	case http.MethodDelete:
		s.davDelete(w, r, acc, urlPath)
	case "COPY":
		s.davCopyMove(w, r, acc, urlPath, false)
	case "MOVE":
		s.davCopyMove(w, r, acc, urlPath, true)
	case "LOCK":
		s.davLock(w, r, acc, urlPath)
	case "UNLOCK":
		w.WriteHeader(http.StatusNoContent)
	case "PROPPATCH":
		// 属性修改不落盘，直接回 207 表示"已接受"，客户端不会因此报错
		w.Header().Set("Content-Type", `application/xml; charset=utf-8`)
		w.WriteHeader(http.StatusMultiStatus)
		io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:"><D:response><D:href>`+escXML(davHref(urlPath))+`</D:href>
<D:propstat><D:prop/><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`)
	default:
		w.Header().Set("Allow", allow)
		davErr(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
