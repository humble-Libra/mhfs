package main

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const timeFmt = "2006-01-02 15:04:05"

type fileEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path,omitempty"`
	Dir       bool   `json:"dir"`
	Size      int64  `json:"size"`
	Modified  string `json:"modified"`
	Icon      string `json:"icon"`
	Mask      string `json:"mask"`
	GuestMask string `json:"guestMask"`
	HasSubDir bool   `json:"hasSubDir"`
	Note      string `json:"note,omitempty"` // 文件备注（hfs.comments.txt / descript.ion / *.comment）
	Hits      int64  `json:"hits,omitempty"` // 下载/预览次数
	Link      bool   `json:"link,omitempty"` // VFS 链接节点
	URL       string `json:"url,omitempty"`  // 链接目标
}

type listResp struct {
	VirtualRoot int         `json:"virtualRoot"`
	CurrentMask string      `json:"currentMask"`
	Files       []fileEntry `json:"files"`
}

// ---------------------------------------------------------------- 响应与参数

func jsonErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func jsonOK(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (s *Server) bad(w http.ResponseWriter)  { jsonErr(w, http.StatusBadRequest, "invalid parameter") }
func (s *Server) deny(w http.ResponseWriter) { jsonErr(w, http.StatusForbidden, "permission denied") }
func (s *Server) oops(w http.ResponseWriter) {
	jsonErr(w, http.StatusInternalServerError, "internal server error")
}
func (s *Server) missing(w http.ResponseWriter) { jsonErr(w, http.StatusNotFound, "not found") }

// pathFor 取表单里的路径参数，并做完 hidden / resolve / 保护名单校验
func (s *Server) pathFor(r *http.Request, key string) (string, string, bool) {
	urlPath := normalizeURLPath(formVal(r, key))
	if s.hasHiddenSegment(urlPath) {
		return "", "", false
	}
	osPath, ok := s.resolveFor(r, urlPath)
	if !ok || s.isDeniedPath(osPath) {
		return "", "", false
	}
	return urlPath, osPath, true
}

func (s *Server) can(r *http.Request, osPath string, p PermMask) bool {
	return s.maskOf(r, osPath)&p != 0
}

func currentUser(r *http.Request) (string, int) {
	c, err := r.Cookie("JWT")
	if err != nil {
		return "", 0
	}
	if acc, ver, ok := verifyJWT(c.Value); ok {
		return acc, ver
	}
	return "", 0
}

func userName(r *http.Request) string {
	n, _ := currentUser(r)
	return n
}

func (s *Server) maskOf(r *http.Request, osPath string) PermMask {
	user, ver := currentUser(r)
	if user == "" {
		acc, _ := s.cfg.findAccount("")
		return s.cfg.maskFor(acc, osPath)
	}
	acc, ok := s.cfg.findAccount(user)
	if !ok || acc == nil || acc.Ver != ver {
		// 账户被删/改名/改密码后，旧 JWT 立即失去全部权限
		return 0
	}
	return s.cfg.maskFor(acc, osPath)
}

func (s *Server) accountOf(r *http.Request) (*Account, bool) {
	user, ver := currentUser(r)
	acc, ok := s.cfg.findAccount(user)
	if !ok || acc == nil {
		return nil, false
	}
	if user != "" && acc.Ver != ver {
		return nil, false
	}
	return acc, true
}

// formVal 同时兼容 multipart 与 urlencoded
func formVal(r *http.Request, key string) string {
	if v := r.FormValue(key); v != "" {
		return v
	}
	if r.MultipartForm != nil && len(r.MultipartForm.Value[key]) > 0 {
		return r.MultipartForm.Value[key][0]
	}
	return ""
}

func normalizeURLPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

// parseFormAny 解析表单参数。net/http 只为 POST/PUT/PATCH 读请求体，
// DELETE 带 multipart 体（前端删文件就是这么发的）时要自己读一遍。
func parseFormAny(r *http.Request, maxMemory int64) {
	if r.MultipartForm != nil {
		return
	}
	if r.Method == http.MethodDelete {
		if mr, err := r.MultipartReader(); err == nil {
			if f, err := mr.ReadForm(maxMemory); err == nil {
				r.MultipartForm = f
				return
			}
		}
	}
	r.ParseMultipartForm(maxMemory)
}

func badName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return true
	}
	return runtime.GOOS == "windows" && strings.ContainsRune(name, ':')
}

func hasBadSegment(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		// 空段与 "." 是路径写法，不是文件名，放过
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." || badName(seg) {
			return true
		}
	}
	return false
}

func safeFilename(name string) string {
	return strings.NewReplacer(`"`, "", `\`, "", "\r", "", "\n", "").Replace(name)
}

func (s *Server) isHidden(name string) bool {
	lower := strings.ToLower(stripADS(name))
	for _, h := range s.cfg.Hidden {
		if ok, _ := filepath.Match(strings.ToLower(h), lower); ok {
			return true
		}
	}
	return false
}

// hasHiddenSegment 检查路径中任一段是否命中 hidden 或内置保护名单
func (s *Server) hasHiddenSegment(urlPath string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(urlPath), "/") {
		if seg != "" && seg != "." && s.isDeniedName(seg) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- 图标与文本类型

func iconFor(name string, dir bool) string {
	if dir {
		return "folder"
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".txt", ".log", ".md", ".markdown", ".ini", ".conf", ".cfg", ".nfo", ".tex":
		return "text"
	case ".pdf":
		return "pdf"
	case ".doc", ".docx", ".rtf", ".odt", ".pages":
		return "doc"
	case ".xls", ".xlsx", ".csv", ".tsv", ".ods", ".numbers":
		return "sheet"
	case ".ppt", ".pptx", ".odp", ".keynote":
		return "slide"
	case ".rar", ".zip", ".7z", ".tar", ".gz", ".bz2", ".xz", ".zst":
		return "archive"
	case ".xml", ".json", ".html", ".htm", ".js", ".css", ".go", ".py", ".c", ".h",
		".cpp", ".java", ".sh", ".bat", ".ps1", ".sql", ".yml", ".yaml", ".toml":
		return "code"
	case ".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp", ".svg", ".ico", ".heic", ".raw":
		return "image"
	case ".mp3", ".wav", ".flac", ".aac", ".m4a", ".ogg", ".opus", ".wma":
		return "audio"
	case ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".flv", ".webm", ".m4v", ".ts":
		return "video"
	case ".db", ".sqlite", ".sqlite3", ".mdb", ".accdb":
		return "database"
	case ".ttf", ".otf", ".woff", ".woff2", ".eot":
		return "font"
	case ".iso", ".img", ".vhd", ".vhdx":
		return "disk"
	case ".exe", ".msi", ".apk", ".ipa", ".dmg", ".deb", ".rpm", ".appx":
		return "app"
	case ".dll", ".so", ".dylib", ".bin", ".dat":
		return "binary"
	}
	return "file"
}

func isImageName(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp", ".svg", ".ico":
		return true
	}
	return false
}

// textTypes 这些扩展名一律按纯文本返回，web 编辑器靠 Content-Type 判断能否编辑
var textTypes = map[string]bool{
	".txt": true, ".csv": true, ".tsv": true, ".md": true, ".markdown": true,
	".log": true, ".ini": true, ".conf": true, ".inf": true, ".nfo": true,
	".c": true, ".h": true, ".cpp": true, ".hpp": true, ".go": true, ".rs": true,
	".py": true, ".rb": true, ".pl": true, ".pm": true, ".lua": true, ".java": true,
	".cs": true, ".pas": true, ".sh": true, ".bash": true, ".bat": true, ".cmd": true,
	".ps1": true, ".sql": true, ".tex": true, ".json": true, ".xml": true,
	".yaml": true, ".yml": true, ".toml": true, ".html": true, ".htm": true,
	".css": true, ".js": true,
}

// ---------------------------------------------------------------- 路由

func allowedMethods(rest string) string {
	switch {
	case strings.HasPrefix(rest, "shared/"), strings.HasPrefix(rest, "downloaddir/"):
		return "GET"
	}
	// 管理接口按动作收紧方法，避免以后新增分支时把写操作暴露成任意方法
	if strings.HasPrefix(rest, "admin/") {
		switch rest {
		case "admin/me", "admin/tree", "admin/browse":
			return "GET"
		case "admin/users":
			return "GET,POST,DELETE"
		case "admin/settings", "admin/anon":
			return "GET,POST"
		case "admin/users/update", "admin/perm", "admin/pickdir", "admin/restart":
			return "POST"
		}
		return ""
	}
	switch rest {
	case "files", "exist", "search", "preview", "stat":
		return "GET"
	case "session":
		return "POST,DELETE"
	case "rmfiles":
		return "DELETE"
	case "newdir", "rename", "newtext", "updatetext", "upload", "upload2",
		"password", "downloadzip", "share":
		return "POST"
	}
	return "*"
}

func methodAllowed(allowed, method string) bool {
	if allowed == "*" {
		return true
	}
	for _, m := range strings.Split(allowed, ",") {
		if m == method {
			return true
		}
	}
	return false
}

func (s *Server) handleAPI(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/mini-file/")
	if !methodAllowed(allowedMethods(rest), r.Method) {
		w.Header().Set("Allow", allowedMethods(rest))
		jsonErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	switch {
	case strings.HasPrefix(rest, "admin/"):
		s.handleAdminAPI(w, r, rest)
	case rest == "files":
		s.apiFiles(w, r)
	case rest == "exist":
		s.apiExist(w, r)
	case rest == "search":
		s.apiSearch(w, r)
	case rest == "session":
		s.apiSession(w, r)
	case rest == "newdir":
		s.apiNewDir(w, r)
	case rest == "rename":
		s.apiRename(w, r)
	case rest == "rmfiles":
		s.apiRemove(w, r)
	case rest == "newtext":
		s.apiNewText(w, r)
	case rest == "updatetext":
		s.apiUpdateText(w, r)
	case rest == "upload":
		s.apiUpload(w, r, false)
	case rest == "upload2":
		s.apiUpload(w, r, true)
	case rest == "password":
		s.apiPassword(w, r)
	case rest == "stat":
		s.apiStat(w, r)
	case rest == "downloadzip":
		s.apiDownloadZip(w, r)
	case rest == "share":
		s.apiShare(w, r)
	case strings.HasPrefix(rest, "shared/"):
		s.apiDownload(w, r, strings.TrimPrefix(rest, "shared/"))
	case strings.HasPrefix(rest, "downloaddir/"):
		s.apiDownloadDir(w, r, strings.TrimPrefix(rest, "downloaddir/"))
	case rest == "preview":
		// image.preview 只管图片；视频/音频/PDF 的预览不受它影响
		p := normalizeURLPath(formVal(r, "filepath"))
		if !s.cfg.ImagePreview && isImageName(p) {
			jsonErr(w, http.StatusForbidden, "preview disabled")
			return
		}
		s.apiDownload(w, r, p)
	default:
		http.NotFound(w, r)
	}
}

// ---------------------------------------------------------------- 列表

func (s *Server) entryFor(r *http.Request, name, urlPath, osPath string, fi os.FileInfo, sub bool) fileEntry {
	fe := fileEntry{
		Name: name, Path: urlPath, Dir: fi.IsDir(), Size: fi.Size(),
		Modified: fi.ModTime().Format(timeFmt), Icon: iconFor(name, fi.IsDir()),
		Mask: maskString(s.maskOf(r, osPath)), GuestMask: maskString(s.cfg.guestMaskFor(osPath)),
	}
	if fe.Dir && sub {
		if ents, err := os.ReadDir(osPath); err == nil && len(ents) > 0 {
			fe.HasSubDir = true
		}
	}
	return fe
}

func (s *Server) apiFiles(w http.ResponseWriter, r *http.Request) {
	r.ParseMultipartForm(32 << 20)
	urlPath := normalizeURLPath(formVal(r, "filepath"))
	if s.hasHiddenSegment(urlPath) {
		s.bad(w)
		return
	}
	// 纯虚拟目录 / 外部链接节点没有磁盘路径，单独列出
	if s.vfs != nil {
		if vn, exact := s.vfs.exact(urlPath); exact && (vn.Type == "dir" || vn.Type == "link") {
			s.apiFilesVFS(w, r, vn, urlPath)
			return
		}
	}
	urlPath, osPath, ok := s.pathFor(r, "filepath")
	if !ok {
		s.bad(w)
		return
	}
	roots := s.rootsOf(r)
	if osPath == "" { // 多根目录的虚拟顶层
		firstMask := ""
		if len(roots) > 0 {
			firstMask = maskString(s.maskOf(r, roots[0]))
		}
		resp := listResp{VirtualRoot: len(roots), CurrentMask: firstMask, Files: []fileEntry{}}
		for _, root := range roots {
			if st, err := os.Stat(root); err == nil {
				resp.Files = append(resp.Files, s.entryFor(r, rootTag(root, roots), "", root, st, false))
			}
		}
		resp.Files = s.appendVFSChildren(r, urlPath, resp.Files)
		jsonOK(w, http.StatusOK, resp)
		return
	}
	mask := s.maskOf(r, osPath)
	st, err := os.Stat(osPath)
	if err != nil {
		s.bad(w)
		return
	}
	if mask&PermR == 0 && !st.IsDir() {
		s.deny(w)
		return
	}
	// 目录本身不可读时仍允许列目录：只显示有读权限的子项，
	// 以及"下面有显式授权"的目录（穿透），否则深层授权无法到达
	acc, _ := s.accountOf(r)
	resp := listResp{CurrentMask: maskString(mask), Files: []fileEntry{}}
	if len(roots) > 1 {
		resp.VirtualRoot = len(roots)
	}
	if st.IsDir() {
		ents, err := os.ReadDir(osPath)
		if err != nil {
			s.oops(w)
			return
		}
		var dirs, files []fileEntry
		comments := readDirComments(osPath)
		dflags, starFlags := readDirFlags(osPath)
		for _, e := range ents {
			info, err := e.Info()
			if err != nil || s.isProtectedEntry(e.Name(), info) {
				continue
			}
			if starFlags.merge(dflags[strings.ToLower(e.Name())]).Hidden {
				continue // hfs.flags: hidden
			}
			full := filepath.Join(osPath, e.Name())
			cm := s.maskOf(r, full)
			if cm&PermR == 0 {
				if !info.IsDir() || !s.cfg.ruleUnder(acc, full) {
					continue
				}
			}
			fe := s.entryFor(r, e.Name(), "", full, info, true)
			if !info.IsDir() {
				fe.Note = comments[strings.ToLower(e.Name())]
				fe.Hits = s.stats.get(full)
			}
			if info.IsDir() {
				dirs = append(dirs, fe)
			} else {
				files = append(files, fe)
			}
		}
		byName := func(a, b fileEntry) bool { return strings.ToLower(a.Name) < strings.ToLower(b.Name) }
		sort.Slice(dirs, func(i, j int) bool { return byName(dirs[i], dirs[j]) })
		sort.Slice(files, func(i, j int) bool { return byName(files[i], files[j]) })
		resp.Files = append(append(resp.Files, dirs...), files...)
		// 同名时 VFS 节点优先（appendVFSChildren 会跳过已存在的名字）
		resp.Files = s.appendVFSChildren(r, urlPath, resp.Files)
		// 目录完全不可读且没有任何可见子项：按无权限处理，避免"空目录"泄露存在性
		if mask&PermR == 0 && len(resp.Files) == 0 {
			s.deny(w)
			return
		}
	} else {
		resp.Files = s.appendVFSChildren(r, urlPath, resp.Files)
	}
	jsonOK(w, http.StatusOK, resp)
}

func (s *Server) apiExist(w http.ResponseWriter, r *http.Request) {
	osPath, ok := s.resolveFor(r, normalizeURLPath(formVal(r, "file")))
	// 保护对象与无读权限的路径一律按"不存在"处理，避免被用来探测文件名
	if !ok || s.isDeniedPath(osPath) || s.maskOf(r, osPath)&PermR == 0 {
		s.missing(w)
		return
	}
	if _, err := os.Stat(osPath); err != nil {
		s.missing(w)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	roots := s.rootsOf(r)
	readable := false
	for _, root := range roots {
		if s.can(r, root, PermR) {
			readable = true
			break
		}
	}
	if !readable {
		s.deny(w)
		return
	}
	kw := strings.ToLower(strings.TrimSpace(formVal(r, "str")))
	offset, _ := strconv.Atoi(formVal(r, "offset"))
	if offset < 0 {
		offset = 0
	}
	firstMask := ""
	if len(roots) > 0 {
		firstMask = maskString(s.maskOf(r, roots[0]))
	}
	resp := listResp{CurrentMask: firstMask, Files: []fileEntry{}}
	if kw == "" {
		jsonOK(w, http.StatusOK, resp)
		return
	}
	const pageSize = 200
	seen := 0
	for _, root := range roots {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || len(resp.Files) >= pageSize {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			if s.isProtectedEntry(d.Name(), info) { // 命中保护：目录整支跳过
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.Contains(strings.ToLower(d.Name()), kw) {
				return nil
			}
			mask := s.maskOf(r, p)
			if mask&PermR == 0 {
				return nil
			}
			if s.diskFlagsFor(p).Hidden {
				return nil
			}
			// offset 之前的命中只计数，不返回，实现"加载更多"
			if seen < offset {
				seen++
				return nil
			}
			seen++
			rel, _ := filepath.Rel(root, p)
			urlPath := "/" + filepath.ToSlash(rel)
			if len(roots) > 1 {
				urlPath = "/" + rootTag(root, roots) + urlPath
			}
			fe := s.entryFor(r, d.Name(), urlPath, p, info, false)
			fe.Mask = maskString(mask)
			resp.Files = append(resp.Files, fe)
			return nil
		})
	}
	// VFS 节点（有读权限且未 hidden）也参与搜索
	resp.Files = append(resp.Files, s.searchVFSNodes(r, kw, pageSize-len(resp.Files))...)
	jsonOK(w, http.StatusOK, resp)
}

// ---------------------------------------------------------------- 登录

func (s *Server) apiSession(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		for _, name := range []string{"JWT", "user"} {
			http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, SameSite: http.SameSiteLaxMode})
		}
		s.opsLog(r, userName(r), "logout", "")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	fail := func() {
		s.guard.fail(host)
		s.opsLog(r, strings.TrimSpace(formVal(r, "user")), "login failed", "")
		s.missing(w)
	}
	if s.guard.blocked(host) {
		jsonErr(w, http.StatusTooManyRequests, "too many failed attempts, try later")
		return
	}
	r.ParseMultipartForm(4 << 20)
	// 登录也校验来源，防止跨站表单把访客顶成攻击者的账户（login CSRF）
	if r.Method == http.MethodPost && !sameOriginRequest(r) {
		jsonErr(w, http.StatusForbidden, "cross-origin request rejected")
		return
	}
	user := strings.TrimSpace(formVal(r, "user"))
	pwd := formVal(r, "pwd")
	acc, found := s.cfg.findAccount(user)
	// 匿名与"账户已不存在"都不允许登录；免密账户只接受空密码
	if user == "" || !found || acc == nil || strings.EqualFold(acc.Name, "guest") {
		fail()
		return
	}
	if !verifyPassword(acc.Password, pwd) {
		fail()
		return
	}
	s.guard.reset(host)
	// 旧配置里的明文口令，登录成功后顺手改写成哈希并落盘
	if passwordNeedsUpgrade(acc.Password) {
		s.cfg.mu.Lock()
		acc.Password = hashPassword(pwd)
		s.cfg.mu.Unlock()
		if err := s.persistConfig(); err != nil {
			s.opsLog(r, acc.Name, "password hash upgrade failed", err.Error())
		}
	}
	exp := time.Now().Add(time.Duration(s.cfg.SessionTimeout) * time.Minute)
	secure := s.cfg.SSLCert != "" && s.cfg.SSLKey != ""
	http.SetCookie(w, &http.Cookie{Name: "JWT", Value: signJWTExp(acc.Name, acc.Ver, exp),
		Path: "/", Expires: exp, HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "user", Value: acc.Name,
		Path: "/", Expires: exp, Secure: secure, SameSite: http.SameSiteLaxMode})
	s.opsLog(r, acc.Name, "login", "")
	w.WriteHeader(http.StatusCreated)
}

// ---------------------------------------------------------------- 目录与改名

func (s *Server) apiNewDir(w http.ResponseWriter, r *http.Request) {
	r.ParseMultipartForm(4 << 20)
	urlPath, osPath, ok := s.pathFor(r, "filepath")
	if !ok || urlPath == "/" || !s.insideFor(r, osPath) {
		s.bad(w)
		return
	}
	if !s.can(r, filepath.Dir(osPath), PermW) {
		s.deny(w)
		return
	}
	if err := os.MkdirAll(osPath, 0o755); err != nil {
		s.oops(w)
		return
	}
	if !s.flagsFor(urlPath, osPath).NoLog {
		s.opsLog(r, userName(r), "created directory", urlPath)
	}
	s.fireEvent(r, "mkdir", urlPath, osPath, filepath.Base(osPath))
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) apiRename(w http.ResponseWriter, r *http.Request) {
	r.ParseMultipartForm(4 << 20)
	oldURL := normalizeURLPath(formVal(r, "old"))
	newURL := normalizeURLPath(formVal(r, "new"))
	oldPath, ok1 := s.resolveFor(r, oldURL)
	newPath, ok2 := s.resolveFor(r, newURL)
	// 保护对象既不能被移走（搬出保护范围），也不能被覆盖（把 ini 换成自己的）
	if !ok1 || !ok2 || oldURL == "/" || newURL == "/" ||
		s.hasHiddenSegment(oldURL) || s.hasHiddenSegment(newURL) ||
		s.isDeniedPath(oldPath) || s.isDeniedPath(newPath) || !s.insideFor(r, newPath) {
		s.deny(w)
		return
	}
	if !s.can(r, oldPath, PermD) || !s.can(r, filepath.Dir(newPath), PermW) {
		s.deny(w)
		return
	}
	// 目标已存在时，覆盖它还要能写它——否则可以把别人只读的文件顶掉
	if _, err := os.Stat(newPath); err == nil && !s.can(r, newPath, PermW) {
		s.deny(w)
		return
	}
	// 目录改名：不能挪进自己内部，也不能把带 rule.none 的子项整体换个路径绕过限制
	if st, err := os.Stat(oldPath); err == nil && st.IsDir() {
		if rel, err := filepath.Rel(oldPath, newPath); err == nil &&
			rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			s.bad(w)
			return
		}
		acc, _ := s.accountOf(r)
		if p, blocked := s.noneChild(acc, oldPath); blocked {
			jsonErr(w, http.StatusForbidden, "permission denied: "+p)
			return
		}
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		s.oops(w)
		return
	}
	if !s.flagsFor(oldURL, oldPath).NoLog {
		s.opsLog(r, userName(r), "renamed", oldURL+" -> "+newURL)
	}
	s.fireEvent(r, "rename", oldURL, newPath, filepath.Base(newPath))
	w.WriteHeader(http.StatusOK)
}

func (s *Server) apiRemove(w http.ResponseWriter, r *http.Request) {
	parseFormAny(r, 4<<20)
	if s.cfg.FileRemove == 0 {
		jsonErr(w, http.StatusForbidden, "remove disabled")
		return
	}
	urlPath, osPath, ok := s.pathFor(r, "filepath")
	if !ok || urlPath == "/" || osPath == "" {
		s.bad(w)
		return
	}
	for _, root := range s.rootsOf(r) {
		if strings.EqualFold(filepath.Clean(osPath), filepath.Clean(root)) {
			s.bad(w)
			return
		}
	}
	st, err := os.Stat(osPath)
	if err != nil {
		s.bad(w)
		return
	}
	if !s.can(r, osPath, PermD) {
		s.deny(w)
		return
	}
	acc, _ := s.accountOf(r)
	// 目录里如果有被 rule.none 单独禁掉的子项，整目录删会连带删掉它们
	if st.IsDir() {
		if p, blocked := s.noneChild(acc, osPath); blocked {
			jsonErr(w, http.StatusForbidden, "permission denied: "+p)
			return
		}
	}
	user := userName(r)
	if user == "" && acc != nil {
		user = acc.Name
	}
	nolog := s.flagsFor(urlPath, osPath).NoLog
	if acc != nil && acc.IsAdmin() {
		// 管理组删除才是真正删除
		if err := os.RemoveAll(osPath); err != nil {
			s.oops(w)
			return
		}
		if !nolog {
			s.opsLog(r, user, "removed permanently", urlPath)
		}
	} else {
		// 普通用户/匿名删除与 Windows 删除一致：先移入回收站，不再直接销毁
		if _, err := s.moveToTrash(append(s.rootsOf(r), s.vfsRealDirs()...), osPath, urlPath, user); err != nil {
			s.oops(w)
			return
		}
		if !nolog {
			s.opsLog(r, user, "removed to recycle bin", urlPath)
		}
	}
	s.fireEvent(r, "delete", urlPath, osPath, filepath.Base(osPath))
	w.WriteHeader(http.StatusNoContent)
}

// noneChild 找出目录里第一个被 rule.none 显式保护的子项；匿名走空账户的规则
func (s *Server) noneChild(acc *Account, dir string) (string, bool) {
	if acc == nil {
		acc, _ = s.cfg.findAccount("")
	}
	var found string
	count := 0
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found != "" || p == dir {
			return nil
		}
		count++
		if count > 20000 { // 超大树不逐个判，避免删目录先扫几十万文件
			return io.EOF
		}
		if s.cfg.explicitNone(acc, p) {
			found = p
			return io.EOF
		}
		return nil
	})
	return found, found != ""
}

// ---------------------------------------------------------------- 在线文本

func (s *Server) apiNewText(w http.ResponseWriter, r *http.Request)    { s.apiText(w, r, true) }
func (s *Server) apiUpdateText(w http.ResponseWriter, r *http.Request) { s.apiText(w, r, false) }

func (s *Server) apiText(w http.ResponseWriter, r *http.Request, create bool) {
	r.ParseMultipartForm(16 << 20)
	dirURL := normalizeURLPath(formVal(r, "filepath"))
	key := "filename"
	if create {
		key = "title"
	}
	name := strings.TrimSpace(formVal(r, key))
	text := formVal(r, "text")
	dirPath, ok := s.resolveFor(r, dirURL)
	if !ok || badName(name) || s.hasHiddenSegment(dirURL) {
		s.bad(w)
		return
	}
	if create && !s.can(r, dirPath, PermW) {
		s.deny(w)
		return
	}
	target := filepath.Join(dirPath, name)
	// 目录可写不等于这个文件名可写：目标自身的规则同样要满足
	if s.isDeniedPath(target) || !s.insideFor(r, target) || !s.can(r, target, PermW) {
		s.deny(w)
		return
	}
	if err := os.WriteFile(target, []byte(text), 0o644); err != nil {
		s.oops(w)
		return
	}
	nolog := s.flagsFor(dirURL, target).NoLog
	if create {
		if !nolog {
			s.opsLog(r, userName(r), "create a text file:'"+name+"'", dirURL)
		}
		s.fireEvent(r, "text", dirURL+"/"+name, target, name)
		w.WriteHeader(http.StatusCreated)
		return
	}
	if !nolog {
		s.opsLog(r, userName(r), "updated a text file:'"+name+"'", dirURL)
	}
	s.fireEvent(r, "text", dirURL+"/"+name, target, name)
	w.WriteHeader(http.StatusOK)
}

// ---------------------------------------------------------------- 上传

func (s *Server) apiUpload(w http.ResponseWriter, r *http.Request, multi bool) {
	if s.cfg.MaxUpload > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, int64(s.cfg.MaxUpload)<<20)
	}
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		if strings.Contains(err.Error(), "request body too large") {
			jsonErr(w, http.StatusRequestEntityTooLarge, "file too large")
			return
		}
		s.bad(w)
		return
	}
	folder := normalizeURLPath(formVal(r, "folder"))
	dirPath, ok := s.resolveFor(r, folder)
	if !ok || s.isDeniedPath(dirPath) || s.hasHiddenSegment(folder) {
		s.deny(w)
		return
	}
	if !s.can(r, dirPath, PermW) {
		s.deny(w)
		return
	}
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		s.oops(w)
		return
	}
	// 最小磁盘余量：可用空间不够就不收（低于阈值直接拒绝整个请求）
	if min := s.cfg.MinFreeSpace; min > 0 {
		if free, err := diskFreeBytes(dirPath); err == nil && free < uint64(min)<<20 {
			jsonErr(w, http.StatusInsufficientStorage, "disk space too low")
			return
		}
	}
	// store 原子落盘：先写同目录隐藏临时文件，成功后再 rename 覆盖目标；
	// 中途断开/磁盘满不会留下半个文件，也不会破坏已有同名文件。
	store := func(dst string, src io.Reader) bool {
		dir := filepath.Dir(dst)
		tmp := filepath.Join(dir, fmt.Sprintf(".mhfs-upload-%d-%d.tmp", time.Now().UnixNano(), atomic.AddUint64(&uploadSeq, 1)))
		out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return false
		}
		_, err = io.Copy(out, src)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(tmp)
			return false
		}
		if err := os.Rename(tmp, dst); err != nil {
			os.Remove(tmp)
			return false
		}
		return true
	}
	writable := func(dst string) bool {
		return !s.isDeniedPath(dst) && s.insideFor(r, dst) && s.can(r, dst, PermW)
	}

	if !multi {
		f, hdr, err := r.FormFile("file")
		if err != nil {
			s.bad(w)
			return
		}
		defer f.Close()
		base := filepath.Base(hdr.Filename)
		if badName(base) {
			s.bad(w)
			return
		}
		if s.uploadBlocked(base) {
			jsonErr(w, http.StatusForbidden, "file type not allowed")
			return
		}
		// upload.autonumber=true 时同名文件自动编号为 "name (1).ext"，不覆盖
		base = s.uniqueUploadName(dirPath, base)
		dst := filepath.Join(dirPath, base)
		// 覆盖配置文件、目录联接逃逸、目标本身 none 都在这里挡掉
		if !writable(dst) {
			s.deny(w)
			return
		}
		if !store(dst, f) {
			s.bad(w)
			return
		}
		if !s.flagsFor(folder+"/"+base, dst).NoLog {
			s.opsLog(r, userName(r), "uploaded", base)
		}
		s.fireEvent(r, "upload", strings.TrimRight(folder, "/")+"/"+base, dst, base)
		w.WriteHeader(http.StatusCreated)
		return
	}

	// upload2: paths[] 与文件顺序一一对应，支持子目录
	paths := r.MultipartForm.Value["paths[]"]
	for i, fh := range r.MultipartForm.File["file"] {
		rel := fh.Filename
		if i < len(paths) && paths[i] != "" {
			rel = paths[i]
		}
		rel = strings.TrimPrefix(filepath.ToSlash(rel), "/")
		if hasBadSegment(rel) || s.uploadBlocked(filepath.Base(rel)) {
			continue
		}
		dst := filepath.Join(dirPath, filepath.FromSlash(rel))
		if !writable(dst) {
			continue
		}
		in, err := fh.Open()
		if err != nil {
			continue
		}
		// 子目录里同名也按配置自动编号
		dst = filepath.Join(filepath.Dir(dst), s.uniqueUploadName(filepath.Dir(dst), filepath.Base(dst)))
		os.MkdirAll(filepath.Dir(dst), 0o755)
		if store(dst, in) {
			upURL := strings.TrimRight(folder, "/") + "/" + filepath.ToSlash(rel)
			s.fireEvent(r, "upload", upURL, dst, filepath.Base(dst))
		}
		in.Close()
	}
	s.opsLog(r, userName(r), "uploaded", folder)
	w.WriteHeader(http.StatusCreated)
}

var uploadSeq uint64

// uploadBlocked 上传过滤：*.lnk 永远拒绝，其余按 upload.filter 通配符匹配
func (s *Server) uploadBlocked(name string) bool {
	lower := strings.ToLower(stripADS(strings.TrimSpace(name)))
	if strings.HasSuffix(lower, ".lnk") {
		return true
	}
	s.cfg.mu.RLock()
	pats := append([]string(nil), s.cfg.UploadFilter...)
	s.cfg.mu.RUnlock()
	for _, p := range pats {
		if ok, _ := filepath.Match(strings.ToLower(strings.TrimSpace(p)), lower); ok && strings.TrimSpace(p) != "" {
			return true
		}
	}
	return false
}

// uniqueUploadName 按 upload.autonumber 决定是否给同名文件编号：name (1).ext、name (2).ext ...
func (s *Server) uniqueUploadName(dir, name string) string {
	s.cfg.mu.RLock()
	on := s.cfg.UploadAutoNum
	s.cfg.mu.RUnlock()
	if !on {
		return name
	}
	if _, err := os.Lstat(filepath.Join(dir, name)); os.IsNotExist(err) {
		return name
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; i < 10000; i++ {
		cand := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if _, err := os.Lstat(filepath.Join(dir, cand)); os.IsNotExist(err) {
			return cand
		}
	}
	return name
}

// ---------------------------------------------------------------- 下载

// openRead 校验一个可读对象：hidden → resolve → 保护名单 → R 权限 → 存在性。
// 失败时已写好响应，调用方直接 return。
func (s *Server) openRead(w http.ResponseWriter, r *http.Request, urlPath string) (string, os.FileInfo, bool) {
	if s.hasHiddenSegment(urlPath) {
		http.NotFound(w, r)
		return "", nil, false
	}
	osPath, ok := s.resolveFor(r, urlPath)
	if !ok || s.isDeniedPath(osPath) {
		s.bad(w)
		return "", nil, false
	}
	if !s.can(r, osPath, PermR) {
		s.deny(w)
		return "", nil, false
	}
	st, err := os.Stat(osPath)
	if err != nil {
		http.NotFound(w, r)
		return "", nil, false
	}
	return osPath, st, true
}

func (s *Server) apiDownload(w http.ResponseWriter, r *http.Request, urlPath string) {
	s.servePath(w, r, urlPath, true)
}

// servePath 输出单个文件；checkPerm=false 仅供已签名的分享链接复用
func (s *Server) servePath(w http.ResponseWriter, r *http.Request, urlPath string, checkPerm bool) {
	s.servePathIn(w, r, urlPath, checkPerm, s.rootsOf(r))
}

// servePathIn 按给定根解析并输出；分享链接用全量根，登录用户用自己的根
func (s *Server) servePathIn(w http.ResponseWriter, r *http.Request, urlPath string, checkPerm bool, roots []string) {
	s.servePathInCT(w, r, urlPath, checkPerm, roots, "")
}

// servePathInCT 同 servePathIn，forceCT 非空时用它作为 Content-Type（目录默认文档按 HTML 渲染）
func (s *Server) servePathInCT(w http.ResponseWriter, r *http.Request, urlPath string, checkPerm bool, roots []string, forceCT string) {
	urlPath = normalizeURLPath(urlPath)
	if s.hasHiddenSegment(urlPath) {
		http.NotFound(w, r)
		return
	}
	if !s.refererOK(r) {
		http.Error(w, "Forbidden: referer not allowed", http.StatusForbidden)
		return
	}
	// VFS：链接节点直接跳转；纯虚拟目录不能下载；real/file 节点走挂载解析
	if s.vfs != nil {
		if vn, exact := s.vfs.exact(urlPath); exact {
			switch vn.Type {
			case "link":
				if checkPerm && !s.can(r, vfsPseudo(vn.Path), PermR) {
					s.deny(w)
					return
				}
				if checkPerm {
					s.opsLog(r, userName(r), "open link", urlPath)
				}
				http.Redirect(w, r, vn.Target, http.StatusFound)
				return
			case "dir":
				http.NotFound(w, r)
				return
			}
		}
	}
	osPath, ok := resolveIn(roots, urlPath)
	if vp, _, vok := s.resolveVFS(urlPath); vok {
		osPath, ok = vp, true
	}
	if !ok || s.isDeniedPath(osPath) {
		s.bad(w)
		return
	}
	if checkPerm && !s.can(r, osPath, PermR) {
		s.deny(w)
		return
	}
	flags := s.flagsFor(urlPath, osPath)
	if flags.NoDL {
		jsonErr(w, http.StatusForbidden, "download disabled")
		return
	}
	st, err := os.Stat(osPath)
	if err != nil || st.IsDir() || s.isDeniedName(st.Name()) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(osPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if checkPerm && !flags.NoLog {
		s.opsLog(r, userName(r), "download", urlPath)
	}
	// max.speed：文件下载/预览按 KB/s 节流
	s.cfg.mu.RLock()
	maxSpeed := s.cfg.MaxSpeed
	s.cfg.mu.RUnlock()
	if r.Method == http.MethodGet && maxSpeed > 0 {
		w = newRateWriter(w, maxSpeed)
	}
	if r.Method == http.MethodGet {
		s.stats.hit(osPath) // Hits 统计（下载/预览/直链打开都算一次命中）
	}
	// image.preview=false 时图片不再内联打开，改为直接下载
	disp := "inline"
	if !s.cfg.ImagePreview && isImageName(st.Name()) {
		disp = "attachment"
	}
	if forceCT != "" {
		w.Header().Set("Content-Type", forceCT)
	} else if textTypes[strings.ToLower(path.Ext(st.Name()))] {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	w.Header().Set("Content-Disposition", disp+"; filename=\""+safeFilename(st.Name())+"\"")
	// ETag + Last-Modified：浏览器带 If-None-Match / If-Modified-Since 时由 ServeContent 返回 304
	w.Header().Set("ETag", fmt.Sprintf(`W/"%x-%x"`, st.Size(), st.ModTime().UnixNano()))
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}

func (s *Server) apiDownloadDir(w http.ResponseWriter, r *http.Request, urlPath string) {
	if !strings.EqualFold(s.cfg.FolderDownload, "enable") {
		jsonErr(w, http.StatusForbidden, "folder download disabled")
		return
	}
	if !s.refererOK(r) {
		http.Error(w, "Forbidden: referer not allowed", http.StatusForbidden)
		return
	}
	urlPath = strings.TrimSuffix(normalizeURLPath(urlPath), ".zip")
	osPath, st, ok := s.openRead(w, r, urlPath)
	if !ok {
		return
	}
	if !st.IsDir() {
		http.NotFound(w, r)
		return
	}
	if s.flagsFor(urlPath, osPath).NoDL {
		jsonErr(w, http.StatusForbidden, "download disabled")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+safeFilename(filepath.Base(osPath))+".zip\"")
	zw := zip.NewWriter(w)
	defer zw.Close()
	filepath.WalkDir(osPath, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		// 打包同样跳过保护对象与不可读项，否则 zip 会成为绕过屏蔽的通道
		if fi, e := d.Info(); e == nil && s.isProtectedEntry(d.Name(), fi) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !s.can(r, p, PermR) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !s.insideFor(r, p) { // 指向根目录之外的链接不打包
			return nil
		}
		rel, _ := filepath.Rel(osPath, p)
		childURL := strings.TrimRight(urlPath, "/") + "/" + filepath.ToSlash(rel)
		if s.flagsFor(childURL, p).NoDL {
			return nil // hfs.flags: nodl
		}
		fw, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		io.Copy(fw, f)
		f.Close()
		return nil
	})
	if dirFlags := s.flagsFor(urlPath, osPath); !dirFlags.NoLog {
		s.opsLog(r, userName(r), "downloaded", urlPath)
	}
}

// statSem 限制同时进行的目录统计：一次扫描可能几秒，放任并发会把磁盘打满
var statSem = make(chan struct{}, 2)

// apiStat 目录体积/文件数：按需触发，限制条数与耗时，避免误点大目录卡死
func (s *Server) apiStat(w http.ResponseWriter, r *http.Request) {
	urlPath, osPath, ok := s.pathFor(r, "filepath")
	if !ok {
		s.bad(w)
		return
	}
	if !s.can(r, osPath, PermR) {
		s.deny(w)
		return
	}
	select {
	case statSem <- struct{}{}:
		defer func() { <-statSem }()
	default:
		jsonErr(w, http.StatusTooManyRequests, "busy, retry later")
		return
	}
	st, err := os.Stat(osPath)
	if err != nil {
		s.missing(w)
		return
	}
	res := map[string]interface{}{"size": st.Size(), "files": 1, "dirs": 0, "truncated": false}
	if st.IsDir() {
		var size int64
		files, dirs, n := 0, 0, 0
		deadline := time.Now().Add(3 * time.Second)
		truncated := false
		filepath.WalkDir(osPath, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if p != osPath {
				// 隐藏名、保护名单、以及当前用户无读权限的子目录都不计入，
				// 否则"统计大小"会绕过列表权限，把别人的私有目录体量透出来
				rel, relErr := filepath.Rel(osPath, p)
				if relErr == nil {
					childURL := urlPath + "/" + filepath.ToSlash(rel)
					if s.hasHiddenSegment(childURL) || s.isDeniedPath(p) {
						if d.IsDir() {
							return filepath.SkipDir
						}
						return nil
					}
					if d.IsDir() && s.maskOf(r, p) == 0 {
						return filepath.SkipDir
					}
				}
			}
			n++
			if n > 200000 || time.Now().After(deadline) {
				truncated = true
				return io.EOF
			}
			if d.IsDir() {
				if p != osPath {
					dirs++
				}
				return nil
			}
			if fi, e := d.Info(); e == nil {
				size += fi.Size()
				files++
			} else {
				truncated = true // 读不到元信息的项会让总量偏小，明确标出来
			}
			return nil
		})
		res = map[string]interface{}{"size": size, "files": files, "dirs": dirs, "truncated": truncated}
	}
	jsonOK(w, http.StatusOK, res)
}

// apiDownloadZip 把勾选的多个文件/目录打成一个 zip
func (s *Server) apiDownloadZip(w http.ResponseWriter, r *http.Request) {
	if !s.refererOK(r) {
		http.Error(w, "Forbidden: referer not allowed", http.StatusForbidden)
		return
	}
	parseFormAny(r, 4<<20)
	var paths []string
	if r.MultipartForm != nil {
		paths = append(paths, r.MultipartForm.Value["paths"]...)
		paths = append(paths, r.MultipartForm.Value["paths[]"]...)
	}
	if len(paths) == 0 {
		s.bad(w)
		return
	}
	// 先全部校验，任何一个不可读就整体拒绝，避免下到半个包
	type item struct {
		url  string
		os   string
		info os.FileInfo
	}
	var items []item
	for _, p := range paths {
		u := normalizeURLPath(p)
		osPath, ok := s.resolveFor(r, u)
		if !ok || s.hasHiddenSegment(u) || s.isDeniedPath(osPath) || !s.can(r, osPath, PermR) {
			s.deny(w)
			return
		}
		if s.flagsFor(u, osPath).NoDL {
			jsonErr(w, http.StatusForbidden, "download disabled")
			return
		}
		st, err := os.Stat(osPath)
		if err != nil {
			s.missing(w)
			return
		}
		items = append(items, item{u, osPath, st})
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename=\"mini-file.zip\"")
	zw := zip.NewWriter(w)
	defer zw.Close()
	count := 0
	for _, it := range items {
		base := filepath.Dir(it.os)
		prefix := ""
		if it.info.IsDir() {
			base, prefix = it.os, filepath.Base(it.os)+"/"
		}
		filepath.WalkDir(it.os, func(p string, d fs.DirEntry, err error) error {
			if err != nil || count > 5000 {
				return nil
			}
			if fi, e := d.Info(); e == nil && s.isProtectedEntry(d.Name(), fi) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || !s.can(r, p, PermR) || !s.insideFor(r, p) {
				return nil
			}
			rel, _ := filepath.Rel(base, p)
			childURL := strings.TrimRight(it.url, "/") + "/" + filepath.ToSlash(rel)
			if s.flagsFor(childURL, p).NoDL {
				return nil
			}
			f, err := os.Open(p)
			if err != nil {
				return nil
			}
			defer f.Close()
			fw, err := zw.Create(filepath.ToSlash(prefix + rel))
			if err == nil {
				io.Copy(fw, f)
				count++
			}
			return nil
		})
	}
	s.opsLog(r, userName(r), "downloaded selection", fmt.Sprintf("%d items", len(items)))
}

// apiPassword 自助改密码；改完旧 JWT 立即失效，这里顺手签发一张新的
func (s *Server) apiPassword(w http.ResponseWriter, r *http.Request) {
	parseFormAny(r, 4<<20)
	acc, ok := s.accountOf(r)
	if !ok || acc == nil {
		s.deny(w)
		return
	}
	oldPwd, newPwd := formVal(r, "old"), formVal(r, "new")
	if acc.Password != "" && !verifyPassword(acc.Password, oldPwd) {
		jsonErr(w, http.StatusForbidden, "old password incorrect")
		return
	}
	if len(newPwd) < 4 {
		jsonErr(w, http.StatusBadRequest, "password too short")
		return
	}
	s.cfg.mu.Lock()
	acc.Password = hashPassword(newPwd)
	acc.Ver++
	ver := acc.Ver
	name := acc.Name
	s.cfg.mu.Unlock()

	exp := time.Now().Add(time.Duration(s.cfg.SessionTimeout) * time.Minute)
	secure := s.cfg.SSLCert != "" && s.cfg.SSLKey != ""
	http.SetCookie(w, &http.Cookie{Name: "JWT", Value: signJWTExp(name, ver, exp),
		Path: "/", Expires: exp, HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "user", Value: name,
		Path: "/", Expires: exp, Secure: secure, SameSite: http.SameSiteLaxMode})
	// 密码不落盘的话重启就丢，能写就写；写失败不影响本次生效
	if err := s.persistConfig(); err != nil {
		s.opsLog(r, name, "password changed (save failed)", err.Error())
	} else {
		s.opsLog(r, name, "password changed", "")
	}
	w.WriteHeader(http.StatusNoContent)
}
