package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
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

// WebDAV：给 Windows 资源管理器 / macOS Finder / rclone / RaiDrive 等客户端用。
// 鉴权在 Basic 与 JWT cookie 两种方式间自选，权限仍走 account.go 的 R/W/D 规则。

const davPrefix = "/webdav"

// davAuth 解析凭据，返回账户（匿名为 nil）、用于日志的用户名、是否放行
func (s *Server) davAuth(r *http.Request) (*Account, string, bool) {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Basic ") {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(h[len("Basic "):]))
		if err != nil {
			return nil, "", false
		}
		user, pwd, ok := strings.Cut(string(raw), ":")
		if !ok || strings.TrimSpace(user) == "" {
			return nil, "", false
		}
		acc, found := s.cfg.findAccount(strings.TrimSpace(user))
		if !found || acc == nil {
			return nil, "", false
		}
		if acc.Password != "" && !safeEqual(acc.Password, pwd) {
			return nil, "", false
		}
		if acc.Password == "" && pwd != "" {
			return nil, "", false
		}
		return acc, acc.Name, true
	}
	// 浏览器里已登录的情况：直接复用 JWT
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
	p := strings.TrimPrefix(r.URL.Path, davPrefix)
	if p == "" {
		p = "/"
	}
	p = normalizeURLPath(p)
	if hasBadSegment(p) {
		return "", false
	}
	return p, true
}

func (s *Server) davResolve(urlPath string) (string, bool) {
	osPath, ok := s.resolve(urlPath)
	if !ok {
		return "", false
	}
	if osPath != "" && (s.isDeniedPath(osPath) || !s.insideAnyRoot(osPath)) {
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
	u := &url.URL{Path: davPrefix + urlPath}
	return u.EscapedPath()
}

func davEtag(st os.FileInfo) string {
	return fmt.Sprintf(`"%x-%x"`, st.Size(), st.ModTime().UnixNano())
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

func writeDavPropfind(w http.ResponseWriter, props []davProp) {
	w.Header().Set("Content-Type", `application/xml; charset=utf-8`)
	w.WriteHeader(http.StatusMultiStatus)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString(`<D:multistatus xmlns:D="DAV:">` + "\n")
	for _, p := range props {
		b.WriteString("  <D:response>\n")
		b.WriteString("    <D:href>" + escXML(p.href) + "</D:href>\n")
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
		b.WriteString("        <D:supportedlock>\n")
		b.WriteString("          <D:lockentry><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockentry>\n")
		b.WriteString("        </D:supportedlock>\n")
		b.WriteString("      </D:prop>\n      <D:status>HTTP/1.1 200 OK</D:status>\n    </D:propstat>\n")
		b.WriteString("  </D:response>\n")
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
	osPath, ok := s.davResolve(urlPath)
	if !ok {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	depth := strings.ToLower(strings.TrimSpace(r.Header.Get("Depth")))
	if depth == "" || depth == "infinity" {
		depth = "1"
	}

	var props []davProp
	if osPath == "" {
		// 多根：虚拟机顶层，列出各个共享根
		for _, root := range s.Roots {
			st, err := os.Stat(root)
			if err != nil {
				continue
			}
			if s.davMask(acc, root)&PermR == 0 {
				continue
			}
			name := filepath.Base(root)
			props = append(props, davProp{
				href: davHref("/" + name), name: name, dir: true,
				modTime: st.ModTime(), etag: davEtag(st),
			})
		}
	} else {
		st, err := os.Stat(osPath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if s.davMask(acc, osPath)&PermR == 0 {
			http.Error(w, "permission denied", http.StatusForbidden)
			return
		}
		props = append(props, davProp{
			href: davHref(urlPath), name: st.Name(), dir: st.IsDir(),
			size: st.Size(), modTime: st.ModTime(), etag: davEtag(st),
		})
		if st.IsDir() && depth != "0" {
			ents, err := os.ReadDir(osPath)
			if err == nil {
				sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
				for _, e := range ents {
					child := filepath.Join(osPath, e.Name())
					if s.isDeniedName(e.Name()) || s.isHidden(e.Name()) {
						continue
					}
					fi, err := e.Info()
					if err != nil {
						continue
					}
					if fi.Mode()&os.ModeSymlink != 0 && !s.insideAnyRoot(child) {
						continue
					}
					if s.davMask(acc, child)&PermR == 0 {
						continue
					}
					childURL := path.Join(urlPath, e.Name())
					if urlPath == "/" {
						childURL = "/" + e.Name()
					}
					props = append(props, davProp{
						href: davHref(childURL), name: e.Name(), dir: fi.IsDir(),
						size: fi.Size(), modTime: fi.ModTime(), etag: davEtag(fi),
					})
				}
			}
		}
	}
	writeDavPropfind(w, props)
}

func (s *Server) davGet(w http.ResponseWriter, r *http.Request, acc *Account, urlPath string) {
	osPath, ok := s.davResolve(urlPath)
	if !ok || osPath == "" {
		http.NotFound(w, r)
		return
	}
	if s.hasHiddenSegment(urlPath) {
		http.NotFound(w, r)
		return
	}
	st, err := os.Stat(osPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if st.IsDir() {
		http.Error(w, "is a collection", http.StatusMethodNotAllowed)
		return
	}
	if s.davMask(acc, osPath)&PermR == 0 {
		http.Error(w, "permission denied", http.StatusForbidden)
		return
	}
	f, err := os.Open(osPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	s.opsLog(r, davUserName(acc), "webdav download", urlPath)
	ct := davContentType(st.Name())
	if textTypes[strings.ToLower(path.Ext(st.Name()))] {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", ct)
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
	if urlPath == "/" {
		http.Error(w, "invalid path", http.StatusForbidden)
		return
	}
	if s.hasHiddenSegment(urlPath) {
		http.Error(w, "forbidden name", http.StatusForbidden)
		return
	}
	osPath, ok := s.davResolve(urlPath)
	if !ok || osPath == "" {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	parent := filepath.Dir(osPath)
	pst, err := os.Stat(parent)
	if err != nil || !pst.IsDir() {
		http.Error(w, "conflict: parent collection missing", http.StatusConflict)
		return
	}
	if s.davMask(acc, parent)&PermW == 0 {
		http.Error(w, "permission denied", http.StatusForbidden)
		return
	}
	created := false
	if st, err := os.Stat(osPath); err == nil {
		if st.IsDir() {
			http.Error(w, "is a collection", http.StatusMethodNotAllowed)
			return
		}
		if s.davMask(acc, osPath)&PermW == 0 {
			http.Error(w, "permission denied", http.StatusForbidden)
			return
		}
	} else {
		created = true
	}

	tmp, err := os.CreateTemp(parent, ".mhfs-put-*.tmp")
	if err != nil {
		http.Error(w, "cannot write", http.StatusInternalServerError)
		return
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpName)
	}()

	var src io.Reader = r.Body
	if s.cfg.MaxUpload > 0 {
		limit := int64(s.cfg.MaxUpload) << 20
		src = io.LimitReader(r.Body, limit+1)
		defer r.Body.Close()
		var written int64
		written, err = io.Copy(tmp, src)
		if err == nil && written > limit {
			http.Error(w, "upload too large", http.StatusRequestEntityTooLarge)
			return
		}
	} else {
		_, err = io.Copy(tmp, src)
	}
	if err != nil {
		http.Error(w, "write failed", http.StatusInternalServerError)
		return
	}
	if err := tmp.Close(); err != nil {
		http.Error(w, "write failed", http.StatusInternalServerError)
		return
	}
	if !s.insideAnyRoot(osPath) {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	if err := os.Rename(tmpName, osPath); err != nil {
		// Windows 上目标被占用时 Rename 会失败，退化为覆盖写
		if werr := replaceFile(tmpName, osPath); werr != nil {
			http.Error(w, "cannot rename", http.StatusInternalServerError)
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
		http.Error(w, "invalid path", http.StatusForbidden)
		return
	}
	osPath, ok := s.davResolve(urlPath)
	if !ok || osPath == "" {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	if _, err := os.Stat(osPath); err == nil {
		http.Error(w, "already exists", http.StatusMethodNotAllowed)
		return
	}
	parent := filepath.Dir(osPath)
	if s.davMask(acc, parent)&PermW == 0 {
		http.Error(w, "permission denied", http.StatusForbidden)
		return
	}
	if err := os.Mkdir(osPath, 0o755); err != nil {
		http.Error(w, "cannot create", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusCreated)
	s.opsLog(r, davUserName(acc), "webdav mkcol", urlPath)
}

func (s *Server) davDelete(w http.ResponseWriter, r *http.Request, acc *Account, urlPath string) {
	if urlPath == "/" {
		http.Error(w, "refuse to delete root", http.StatusForbidden)
		return
	}
	osPath, ok := s.davResolve(urlPath)
	if !ok || osPath == "" {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	st, err := os.Stat(osPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s.davMask(acc, osPath)&PermD == 0 {
		http.Error(w, "permission denied", http.StatusForbidden)
		return
	}
	if st.IsDir() {
		if p, found := s.davNoneChild(acc, osPath); found {
			http.Error(w, "denied by rule on "+p, http.StatusForbidden)
			return
		}
	}
	if err := s.davRemoveAll(osPath); err != nil {
		http.Error(w, "delete failed", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
	s.opsLog(r, davUserName(acc), "webdav delete", urlPath)
}

// davNoneChild 目录里有没有被 rule.none 显式保护的子项
func (s *Server) davNoneChild(acc *Account, dir string) (string, bool) {
	var found string
	count := 0
	stop := errors.New("stop")
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || found != "" {
			return nil
		}
		if p == dir {
			return nil
		}
		count++
		if count > 20000 {
			return stop
		}
		if s.cfg.explicitNone(acc, p) {
			found = p
			return stop
		}
		return nil
	})
	return found, found != ""
}

// davRemoveAll 自己走一遍，避免 os.RemoveAll 顺着目录联接删到共享目录外
func (s *Server) davRemoveAll(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return os.Remove(p)
	}
	if !fi.IsDir() {
		return os.Remove(p)
	}
	// 目录联接在 Windows 上也可能是目录形态：真实路径跑出共享根就只删链接
	if !s.insideAnyRoot(p) {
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
	if !strings.HasPrefix(dst, "http://") && !strings.HasPrefix(dst, "https://") && !strings.HasPrefix(dst, "/") {
		return "", false
	}
	var p string
	if strings.HasPrefix(dst, "/") {
		p = dst
	} else {
		u, err := url.Parse(dst)
		if err != nil {
			return "", false
		}
		p = u.Path
	}
	if !strings.HasPrefix(p, davPrefix+"/") {
		return "", false
	}
	p = strings.TrimPrefix(p, davPrefix)
	p = normalizeURLPath(p)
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
		http.Error(w, "invalid source", http.StatusForbidden)
		return
	}
	srcPath, ok := s.davResolve(srcURL)
	if !ok || srcPath == "" {
		http.Error(w, "invalid source", http.StatusBadRequest)
		return
	}
	st, err := os.Stat(srcPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s.davMask(acc, srcPath)&PermR == 0 {
		http.Error(w, "permission denied", http.StatusForbidden)
		return
	}
	dstURL, ok := davDestination(r)
	if !ok || dstURL == "/" || s.hasHiddenSegment(dstURL) {
		http.Error(w, "invalid destination", http.StatusBadRequest)
		return
	}
	dstPath, ok := s.davResolve(dstURL)
	if !ok || dstPath == "" {
		http.Error(w, "invalid destination", http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(strings.ToLower(dstPath), strings.ToLower(srcPath)+string(os.PathSeparator)) {
		http.Error(w, "cannot copy into itself", http.StatusConflict)
		return
	}
	overwrite := strings.EqualFold(strings.TrimSpace(r.Header.Get("Overwrite")), "T")
	if st.IsDir() {
		// 目录里若含 rule.none 保护项，COPY 会把文件复制到规则外变成可读，
		// MOVE 则会连同规则一起搬走，两种都拒绝
		if p, found := s.davNoneChild(acc, srcPath); found {
			http.Error(w, "denied by rule on "+p, http.StatusForbidden)
			return
		}
	}
	if s.davMask(acc, filepath.Dir(dstPath))&PermW == 0 {
		http.Error(w, "permission denied", http.StatusForbidden)
		return
	}
	if _, err := os.Stat(dstPath); err == nil {
		if !overwrite {
			http.Error(w, "destination exists", http.StatusPreconditionFailed)
			return
		}
		if s.davMask(acc, dstPath)&PermD == 0 {
			http.Error(w, "permission denied", http.StatusForbidden)
			return
		}
	}
	created := false
	if _, err := os.Stat(dstPath); err != nil {
		created = true
	}
	if move {
		if err := os.Rename(srcPath, dstPath); err != nil {
			// 跨盘移动：复制后删除
			if err := s.davCopyTree(srcPath, dstPath); err != nil {
				http.Error(w, "move failed", http.StatusInternalServerError)
				return
			}
			if err := s.davRemoveAll(srcPath); err != nil {
				http.Error(w, "move failed", http.StatusInternalServerError)
				return
			}
		}
	} else {
		if err := s.davCopyTree(srcPath, dstPath); err != nil {
			http.Error(w, "copy failed", http.StatusInternalServerError)
			return
		}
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
	if fi.IsDir() {
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return err
		}
		ents, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range ents {
			if err := s.davCopyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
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

func (s *Server) davLock(w http.ResponseWriter, r *http.Request, acc *Account, urlPath string) {
	token := newLockToken()
	w.Header().Set("Lock-Token", "<"+token+">")
	w.Header().Set("Content-Type", `application/xml; charset=utf-8`)
	w.WriteHeader(http.StatusOK)
	io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?>
<D:prop xmlns:D="DAV:">
  <D:lockdiscovery>
    <D:activelock>
      <D:locktype><D:write/></D:locktype>
      <D:lockscope><D:exclusive/></D:lockscope>
      <D:depth>infinity</D:depth>
      <D:timeout>Second-600</D:timeout>
      <D:locktoken><D:href>`+escXML(token)+`</D:href></D:locktoken>
    </D:activelock>
  </D:lockdiscovery>
</D:prop>`)
}

// LOCK/UNLOCK 只做协议应答：单用户场景下不做真正的锁表，避免客户端写操作被卡住
func newLockToken() string {
	b := make([]byte, 16)
	rand.Read(b)
	return "opaquelocktoken:" + hex.EncodeToString(b)
}

// handleWebdav /webdav/ 入口
func (s *Server) handleWebdav(w http.ResponseWriter, r *http.Request) {
	acc, _, ok := s.davAuth(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="Mini File"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	urlPath, ok := davPaths(r)
	if !ok {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	switch r.Method {
	case http.MethodOptions:
		w.Header().Set("DAV", "1, 2")
		w.Header().Set("MS-Author-Via", "DAV")
		w.Header().Set("Allow", "OPTIONS, GET, HEAD, PUT, DELETE, PROPFIND, PROPPATCH, MKCOL, COPY, MOVE, LOCK, UNLOCK")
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
		w.Header().Set("Allow", "OPTIONS, GET, HEAD, PUT, DELETE, PROPFIND, PROPPATCH, MKCOL, COPY, MOVE, LOCK, UNLOCK")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
