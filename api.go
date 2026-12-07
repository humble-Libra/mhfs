package main

import (
	"archive/zip"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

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
}

type listResp struct {
	VirtualRoot int         `json:"virtualRoot"`
	CurrentMask string      `json:"currentMask"`
	Files       []fileEntry `json:"files"`
}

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

func currentUser(r *http.Request) string {
	c, err := r.Cookie("JWT")
	if err != nil {
		return ""
	}
	if acc, ok := verifyJWT(c.Value); ok {
		return acc
	}
	return ""
}

func (s *Server) maskOf(r *http.Request, osPath string) PermMask {
	user := currentUser(r)
	acc, ok := s.cfg.findAccount(user)
	if !ok {
		// 具名账户已不存在（被删除或改名）：旧 JWT 立即失去全部权限，
		// 不能因为查不到就退化成匿名全权
		return 0
	}
	return s.cfg.maskFor(acc, osPath)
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

func iconFor(name string, dir bool) string {
	if dir {
		return "asset/icons/folder.svg"
	}
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".txt", ".log", ".md", ".ini", ".conf":
		return "asset/icons/txt.svg"
	case ".pdf":
		return "asset/icons/pdf.svg"
	case ".doc", ".docx":
		return "asset/icons/word.svg"
	case ".xls", ".xlsx", ".csv":
		return "asset/icons/excel.svg"
	case ".ppt", ".pptx":
		return "asset/icons/ppt.svg"
	case ".rar", ".zip", ".7z", ".tar", ".gz":
		return "asset/icons/rar.svg"
	case ".xml", ".json", ".html", ".htm":
		return "asset/icons/xml.svg"
	case ".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp", ".svg":
		return "asset/icons/image.svg"
	case ".mp3", ".wav", ".flac", ".aac", ".m4a":
		return "asset/icons/audio.svg"
	case ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".flv":
		return "asset/icons/video.svg"
	case ".exe":
		return "asset/icons/exe.png"
	case ".dll":
		return "asset/icons/dll.png"
	}
	return "asset/icons/unknown.svg"
}

// isImageName 判断是否可内联预览的图片
func isImageName(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp", ".svg", ".ico":
		return true
	}
	return false
}

// safeFilename 让文件名能安全放进 Content-Disposition 的引号里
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

// allowedMethods 返回某个接口允许的方法集合
func allowedMethods(rest string) string {
	switch {
	case strings.HasPrefix(rest, "shared/"), strings.HasPrefix(rest, "downloaddir/"):
		return "GET"
	}
	switch rest {
	case "files", "exist", "search", "preview":
		return "GET"
	case "session":
		return "POST,DELETE"
	case "rmfiles":
		return "DELETE"
	case "newdir", "rename", "newtext", "updatetext", "upload", "upload2":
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
	case strings.HasPrefix(rest, "shared/"):
		s.apiDownload(w, r, strings.TrimPrefix(rest, "shared/"))
	case strings.HasPrefix(rest, "downloaddir/"):
		s.apiDownloadDir(w, r, strings.TrimPrefix(rest, "downloaddir/"))
	case rest == "preview":
		if !s.cfg.ImagePreview {
			jsonErr(w, http.StatusForbidden, "preview disabled")
			return
		}
		s.apiDownload(w, r, formVal(r, "filepath"))
	default:
		http.NotFound(w, r)
	}
}

// GET /mini-file/files?filepath=/
func (s *Server) apiFiles(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(32 << 20); err != nil && err != http.ErrNotMultipart {
		// urlencoded 已在 FormValue 中解析
	}
	urlPath := normalizeURLPath(formVal(r, "filepath"))
	if s.hasHiddenSegment(urlPath) {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	osPath, ok := s.resolve(urlPath)
	if !ok || s.isDeniedPath(osPath) {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	if osPath == "" { // 多根目录的虚拟顶层
		resp := listResp{VirtualRoot: len(s.Roots), CurrentMask: maskString(s.maskOf(r, s.Roots[0])), Files: []fileEntry{}}
		for _, root := range s.Roots {
			st, err := os.Stat(root)
			if err != nil {
				continue
			}
			resp.Files = append(resp.Files, fileEntry{
				Name: filepath.Base(root), Dir: true, Modified: st.ModTime().Format("2006-01-02 15:04:05"),
				Icon: iconFor(root, true), Mask: maskString(s.maskOf(r, root)),
				GuestMask: maskString(s.cfg.guestMaskFor(root)),
			})
		}
		jsonOK(w, http.StatusOK, resp)
		return
	}

	mask := s.maskOf(r, osPath)
	if mask&PermR == 0 {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	st, err := os.Stat(osPath)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	resp := listResp{CurrentMask: maskString(mask), Files: []fileEntry{}}
	if len(s.Roots) > 1 {
		resp.VirtualRoot = len(s.Roots)
	}
	if st.IsDir() {
		ents, err := os.ReadDir(osPath)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "internal server error")
			return
		}
		var dirs, files []fileEntry
		for _, e := range ents {
			info, err := e.Info()
			if err != nil {
				continue
			}
			// 名称命中外，还要按文件身份再比一次：配置改成别的名字也躲不掉
			if s.isProtectedEntry(e.Name(), info) {
				continue
			}
			full := filepath.Join(osPath, e.Name())
			fe := fileEntry{
				Name: e.Name(), Dir: info.IsDir(), Size: info.Size(),
				Modified:  info.ModTime().Format("2006-01-02 15:04:05"),
				Icon:      iconFor(e.Name(), info.IsDir()),
				Mask:      maskString(s.maskOf(r, full)),
				GuestMask: maskString(s.cfg.guestMaskFor(full)),
			}
			if info.IsDir() {
				if sub, err := os.ReadDir(full); err == nil && len(sub) > 0 {
					fe.HasSubDir = true
				}
				dirs = append(dirs, fe)
			} else {
				files = append(files, fe)
			}
		}
		sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name) })
		sort.Slice(files, func(i, j int) bool { return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name) })
		resp.Files = append(resp.Files, dirs...)
		resp.Files = append(resp.Files, files...)
	}
	jsonOK(w, http.StatusOK, resp)
}

// GET /mini-file/exist?file=/a/b.txt
func (s *Server) apiExist(w http.ResponseWriter, r *http.Request) {
	osPath, ok := s.resolve(normalizeURLPath(formVal(r, "file")))
	// 保护对象对外一律"不存在"，避免被用来探测配置文件位置
	if !ok || s.isDeniedPath(osPath) {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	// 没有读权限的路径同样按"不存在"处理，否则就成了文件名探测接口
	if s.maskOf(r, osPath)&PermR == 0 {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	if _, err := os.Stat(osPath); err != nil {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	w.WriteHeader(http.StatusOK)
}

// GET /mini-file/search?str=xx
func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	// 没有任何可读根目录时直接拒绝，避免未授权用户探测到"接口存在且能搜索"
	readable := false
	for _, root := range s.Roots {
		if s.maskOf(r, root)&PermR != 0 {
			readable = true
			break
		}
	}
	if !readable {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	kw := strings.ToLower(strings.TrimSpace(formVal(r, "str")))
	resp := listResp{CurrentMask: maskString(s.maskOf(r, s.Roots[0])), Files: []fileEntry{}}
	if kw == "" {
		jsonOK(w, http.StatusOK, resp)
		return
	}
	limit := 500
	for _, root := range s.Roots {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || len(resp.Files) >= limit {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			// 名称或文件身份命中保护：目录直接跳过，不再往下递归
			if s.isProtectedEntry(d.Name(), info) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.Contains(strings.ToLower(d.Name()), kw) {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			urlPath := "/" + filepath.ToSlash(rel)
			if len(s.Roots) > 1 {
				urlPath = "/" + filepath.Base(root) + urlPath
			}
			mask := s.maskOf(r, p)
			if mask&PermR == 0 {
				return nil
			}
			resp.Files = append(resp.Files, fileEntry{
				Name: d.Name(), Path: urlPath, Dir: info.IsDir(), Size: info.Size(),
				Modified: info.ModTime().Format("2006-01-02 15:04:05"),
				Icon:     iconFor(d.Name(), info.IsDir()),
				Mask:     maskString(mask), GuestMask: maskString(s.cfg.guestMaskFor(p)),
			})
			return nil
		})
	}
	jsonOK(w, http.StatusOK, resp)
}

// POST/DELETE /mini-file/session
func (s *Server) apiSession(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		http.SetCookie(w, &http.Cookie{Name: "JWT", Value: "", Path: "/", MaxAge: -1, SameSite: http.SameSiteLaxMode})
		http.SetCookie(w, &http.Cookie{Name: "user", Value: "", Path: "/", MaxAge: -1, SameSite: http.SameSiteLaxMode})
		s.opsLog(r, currentUser(r), "logout", "")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if s.guard.blocked(host) {
		jsonErr(w, http.StatusTooManyRequests, "too many failed attempts, try later")
		return
	}
	if err := r.ParseMultipartForm(4 << 20); err != nil && err != http.ErrNotMultipart {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	user := formVal(r, "user")
	pwd := formVal(r, "pwd")
	acc, ok := s.cfg.Accounts[user]
	if !ok || acc.Password == "" || !safeEqual(acc.Password, pwd) {
		s.guard.fail(host)
		s.opsLog(r, user, "login failed", "")
		jsonErr(w, http.StatusNotFound, "user or password invalid")
		return
	}
	s.guard.reset(host)
	exp := time.Now().Add(time.Duration(s.cfg.SessionTimeout) * time.Minute)
	tok := signJWTExp(user, exp)
	http.SetCookie(w, &http.Cookie{Name: "JWT", Value: tok, Path: "/", Expires: exp, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "user", Value: user, Path: "/", Expires: exp, SameSite: http.SameSiteLaxMode})
	s.opsLog(r, user, "login", "")
	w.WriteHeader(http.StatusCreated)
}

// POST /mini-file/newdir  参数 filepath
func (s *Server) apiNewDir(w http.ResponseWriter, r *http.Request) {
	r.ParseMultipartForm(4 << 20)
	urlPath := normalizeURLPath(formVal(r, "filepath"))
	osPath, ok := s.resolve(urlPath)
	if !ok || urlPath == "/" || s.isDeniedPath(osPath) || !s.insideAnyRoot(osPath) {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	parent := filepath.Dir(osPath)
	if s.maskOf(r, parent)&PermW == 0 {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	if err := os.MkdirAll(osPath, 0o755); err != nil {
		jsonErr(w, http.StatusInternalServerError, "internal server error")
		return
	}
	s.opsLog(r, currentUser(r), "created directory", urlPath)
	w.WriteHeader(http.StatusCreated)
}

// POST /mini-file/rename  参数 old, new
func (s *Server) apiRename(w http.ResponseWriter, r *http.Request) {
	r.ParseMultipartForm(4 << 20)
	oldURL := normalizeURLPath(formVal(r, "old"))
	newURL := normalizeURLPath(formVal(r, "new"))
	oldPath, ok1 := s.resolve(oldURL)
	newPath, ok2 := s.resolve(newURL)
	if !ok1 || !ok2 || oldURL == "/" || newURL == "/" {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	// 保护对象既不能被移走（搬出保护范围），也不能被覆盖（把 ini 换成自己的）
	if s.isDeniedPath(oldPath) || s.isDeniedPath(newPath) || !s.insideAnyRoot(newPath) {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	if s.maskOf(r, oldPath)&PermD == 0 || s.maskOf(r, filepath.Dir(newPath))&PermW == 0 {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		jsonErr(w, http.StatusInternalServerError, "internal server error")
		return
	}
	s.opsLog(r, currentUser(r), "renamed", oldURL+" -> "+newURL)
	w.WriteHeader(http.StatusOK)
}

// DELETE /mini-file/rmfiles  参数 filepath
func (s *Server) apiRemove(w http.ResponseWriter, r *http.Request) {
	r.ParseMultipartForm(4 << 20)
	if s.cfg.FileRemove == 0 {
		jsonErr(w, http.StatusForbidden, "remove disabled")
		return
	}
	urlPath := normalizeURLPath(formVal(r, "filepath"))
	osPath, ok := s.resolve(urlPath)
	// 关键修复：空路径/根目录一律拒绝，避免把共享根删掉
	if !ok || urlPath == "/" || osPath == "" {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	if s.isDeniedPath(osPath) {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	for _, root := range s.Roots {
		if strings.EqualFold(filepath.Clean(osPath), filepath.Clean(root)) {
			jsonErr(w, http.StatusBadRequest, "invalid parameter")
			return
		}
	}
	if _, err := os.Stat(osPath); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	if s.maskOf(r, osPath)&PermD == 0 {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	if err := os.RemoveAll(osPath); err != nil {
		jsonErr(w, http.StatusInternalServerError, "internal server error")
		return
	}
	s.opsLog(r, currentUser(r), "removed", urlPath)
	w.WriteHeader(http.StatusNoContent)
}

// POST /mini-file/newtext  参数 filepath(目录), title, text
func (s *Server) apiNewText(w http.ResponseWriter, r *http.Request) {
	r.ParseMultipartForm(8 << 20)
	dirURL := normalizeURLPath(formVal(r, "filepath"))
	title := strings.TrimSpace(formVal(r, "title"))
	text := formVal(r, "text")
	dirPath, ok := s.resolve(dirURL)
	if !ok || title == "" || strings.ContainsAny(title, `/\`) {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	if s.maskOf(r, dirPath)&PermW == 0 {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	target := filepath.Join(dirPath, title)
	if s.isDeniedPath(target) || !s.insideAnyRoot(target) {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	if err := os.WriteFile(target, []byte(text), 0o644); err != nil {
		jsonErr(w, http.StatusInternalServerError, "internal server error")
		return
	}
	s.opsLog(r, currentUser(r), "create a text file:'"+title+"'", dirURL)
	w.WriteHeader(http.StatusCreated)
}

// POST /mini-file/updatetext  参数 filepath(目录), filename, text
func (s *Server) apiUpdateText(w http.ResponseWriter, r *http.Request) {
	r.ParseMultipartForm(16 << 20)
	dirURL := normalizeURLPath(formVal(r, "filepath"))
	name := strings.TrimSpace(formVal(r, "filename"))
	text := formVal(r, "text")
	dirPath, ok := s.resolve(dirURL)
	if !ok || name == "" || strings.ContainsAny(name, `/\`) {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	target := filepath.Join(dirPath, name)
	if s.isDeniedPath(target) || !s.insideAnyRoot(target) {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	if s.maskOf(r, target)&PermW == 0 {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	if err := os.WriteFile(target, []byte(text), 0o644); err != nil {
		jsonErr(w, http.StatusInternalServerError, "internal server error")
		return
	}
	s.opsLog(r, currentUser(r), "updated a text file:'"+name+"'", dirURL)
	w.WriteHeader(http.StatusOK)
}

// POST /mini-file/upload (folder,file) 与 /mini-file/upload2 (folder,paths[],file...)
func (s *Server) apiUpload(w http.ResponseWriter, r *http.Request, multi bool) {
	if s.cfg.MaxUpload > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, int64(s.cfg.MaxUpload)<<20)
	}
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		if strings.Contains(err.Error(), "request body too large") {
			jsonErr(w, http.StatusRequestEntityTooLarge, "file too large")
			return
		}
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	folder := normalizeURLPath(formVal(r, "folder"))
	dirPath, ok := s.resolve(folder)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	if s.isDeniedPath(dirPath) {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	if s.maskOf(r, dirPath)&PermW == 0 {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		jsonErr(w, http.StatusInternalServerError, "internal server error")
		return
	}

	if !multi {
		f, hdr, err := r.FormFile("file")
		if err != nil {
			jsonErr(w, http.StatusBadRequest, "invalid parameter")
			return
		}
		defer f.Close()
		name := filepath.Base(hdr.Filename)
		dst := filepath.Join(dirPath, name)
		// 禁止用上传覆盖配置文件/保护名单，否则等于把管理员口令改掉；
		// insideAnyRoot 兜住"共享目录里放个目录联接、往上写"的逃逸
		if s.isDeniedPath(dst) || !s.insideAnyRoot(dst) {
			jsonErr(w, http.StatusForbidden, "permission denied")
			return
		}
		out, err := os.Create(dst)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "internal server error")
			return
		}
		io.Copy(out, f)
		out.Close()
		s.opsLog(r, currentUser(r), "uploaded", name)
		w.WriteHeader(http.StatusCreated)
		return
	}

	// upload2: paths[] 与文件顺序一一对应，支持子目录
	paths := r.MultipartForm.Value["paths[]"]
	files := r.MultipartForm.File["file"]
	for i, fh := range files {
		rel := ""
		if i < len(paths) && paths[i] != "" {
			rel = paths[i]
		} else {
			rel = fh.Filename
		}
		rel = strings.TrimPrefix(filepath.ToSlash(rel), "/")
		if strings.Contains(rel, "..") {
			continue
		}
		dst := filepath.Join(dirPath, filepath.FromSlash(rel))
		if s.isDeniedPath(dst) || !s.insideAnyRoot(dst) {
			continue
		}
		os.MkdirAll(filepath.Dir(dst), 0o755)
		in, err := fh.Open()
		if err != nil {
			continue
		}
		out, err := os.Create(dst)
		if err == nil {
			io.Copy(out, in)
			out.Close()
		}
		in.Close()
	}
	s.opsLog(r, currentUser(r), "uploaded", folder)
	w.WriteHeader(http.StatusCreated)
}

// GET /mini-file/shared/<path>  文件下载（支持 Range）
func (s *Server) apiDownload(w http.ResponseWriter, r *http.Request, urlPath string) {
	urlPath = normalizeURLPath(urlPath)
	if s.hasHiddenSegment(urlPath) {
		http.NotFound(w, r)
		return
	}
	osPath, ok := s.resolve(urlPath)
	if !ok || s.isDeniedPath(osPath) {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	mask := s.maskOf(r, osPath)
	if mask&PermR == 0 {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	st, err := os.Stat(osPath)
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	if s.isDeniedName(st.Name()) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(osPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	s.opsLog(r, currentUser(r), "download", urlPath)
	// image.preview=false 时图片不再内联打开，改为直接下载
	disp := "inline"
	if !s.cfg.ImagePreview && isImageName(st.Name()) {
		disp = "attachment"
	}
	w.Header().Set("Content-Disposition", disp+"; filename=\""+safeFilename(st.Name())+"\"")
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}

// GET /mini-file/downloaddir/<path>.zip  目录打包下载
func (s *Server) apiDownloadDir(w http.ResponseWriter, r *http.Request, urlPath string) {
	if !strings.EqualFold(s.cfg.FolderDownload, "enable") {
		jsonErr(w, http.StatusForbidden, "folder download disabled")
		return
	}
	urlPath = strings.TrimSuffix(normalizeURLPath(urlPath), ".zip")
	if s.hasHiddenSegment(urlPath) {
		http.NotFound(w, r)
		return
	}
	osPath, ok := s.resolve(urlPath)
	if !ok || s.isDeniedPath(osPath) {
		jsonErr(w, http.StatusBadRequest, "invalid parameter")
		return
	}
	mask := s.maskOf(r, osPath)
	if mask&PermR == 0 {
		jsonErr(w, http.StatusForbidden, "permission denied")
		return
	}
	st, err := os.Stat(osPath)
	if err != nil || !st.IsDir() {
		http.NotFound(w, r)
		return
	}
	name := filepath.Base(osPath) + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+safeFilename(name)+"\"")
	zw := zip.NewWriter(w)
	defer zw.Close()
	base := osPath
	filepath.WalkDir(osPath, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		// 打包时同样跳过保护对象，否则 zip 会成为绕过屏蔽的通道
		if fi, e := d.Info(); e == nil && s.isProtectedEntry(d.Name(), fi) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// 权限逐条校验：父目录可读不代表子目录里的东西可读
		if s.maskOf(r, p)&PermR == 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		// 指向共享目录之外的符号链接不打包，否则 zip 会把外部文件带出来
		if !s.insideAnyRoot(p) {
			return nil
		}
		rel, _ := filepath.Rel(base, p)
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
	s.opsLog(r, currentUser(r), "downloaded", urlPath)
}
