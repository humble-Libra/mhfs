package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Web 管理接口：账户、目录权限、匿名策略。
// 权限规则与 CLI 完全共用一套数据结构，改完立即对 Web、WebDAV、分享链接生效。

type userView struct {
	Name     string              `json:"name"`
	Role     string              `json:"role"`
	HasPwd   bool                `json:"hasPassword"`
	Default  string              `json:"default"`
	Rules    map[string][]string `json:"rules"`
	Manage   []string            `json:"manage"`
	Roots    []string            `json:"roots"`
	Builtin  bool                `json:"builtin"`
	Ver      int                 `json:"ver"`
	ManageV  bool                `json:"-"`
	SelfName string              `json:"-"`
}

type treeNode struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	OSPath   string `json:"osPath,omitempty"` // 真实系统路径，仅根节点带，方便核对选的是哪个盘
	Mask     string `json:"mask"`
	Rule     string `json:"rule"` // ""=继承 default 或未设置
	Explicit bool   `json:"explicit"`
	Manage   bool   `json:"manage"`
	Root     bool   `json:"root"` // 该节点就是目标用户的一个根
	Editable bool   `json:"editable"`
	Denied   bool   `json:"denied"`
}

// handleAdminPage 管理后台页面本身不含任何数据，登录态与权限由接口校验
func (s *Server) handleAdminPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	raw, err := webFS.ReadFile("web/admin.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(raw)
}

func (s *Server) handleAdminAPI(w http.ResponseWriter, r *http.Request, rest string) {
	actor, ok := s.accountOf(r)
	if !ok || actor == nil || actor.Name == "" || strings.EqualFold(actor.Name, "guest") {
		jsonErr(w, http.StatusUnauthorized, "login required")
		return
	}
	// 写操作校验来源：跨站表单即使带上 Lax Cookie 也不该能改管理数据。
	// Origin 缺失（命令行/测试/同源 fetch 的旧实现）放行，有值时必须同源。
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if !sameOriginRequest(r) {
			jsonErr(w, http.StatusForbidden, "cross-origin request rejected")
			return
		}
	}
	rest = strings.TrimPrefix(rest, "admin/")
	switch rest {
	case "me":
		s.adminMe(w, actor)
	case "users":
		if r.Method == http.MethodDelete {
			s.adminDeleteUser(w, r, actor)
			return
		}
		if r.Method == http.MethodPost {
			s.adminCreateUser(w, r, actor)
			return
		}
		s.adminListUsers(w, r, actor)
	case "users/update":
		s.adminUpdateUser(w, r, actor)
	case "tree":
		s.adminTree(w, r, actor)
	case "browse":
		s.adminBrowse(w, r, actor)
	case "pickdir":
		s.adminPickDir(w, r, actor)
	case "settings":
		if r.Method == http.MethodPost {
			s.adminSetSettings(w, r, actor)
			return
		}
		s.adminGetSettings(w, r, actor)
	case "restart":
		if r.Method != http.MethodPost {
			jsonErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if !actor.IsAdmin() {
			s.deny(w)
			return
		}
		if err := s.restart(); err != nil {
			jsonErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		jsonOK(w, http.StatusOK, map[string]interface{}{"port": s.cfg.Port})
	case "perm":
		if r.Method == http.MethodPost {
			s.adminSetPerm(w, r, actor)
			return
		}
		jsonErr(w, http.StatusMethodNotAllowed, "method not allowed")
	case "anon":
		if r.Method == http.MethodGet {
			s.adminGetAnon(w, actor)
			return
		}
		s.adminAnon(w, r, actor)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) adminMe(w http.ResponseWriter, actor *Account) {
	jsonOK(w, http.StatusOK, map[string]interface{}{
		"name":   actor.Name,
		"role":   actor.Role,
		"admin":  actor.IsAdmin(),
		"manage": actor.Manage,
		"roots":  s.cfg.rootsForAcc(actor),
		"own":    len(actor.Roots) > 0,
	})
}

func (s *Server) adminListUsers(w http.ResponseWriter, r *http.Request, actor *Account) {
	cfg := s.cfg
	cfg.mu.RLock()
	defer cfg.mu.RUnlock()
	out := make([]userView, 0, len(cfg.Order))
	for _, name := range cfg.Order {
		a := cfg.Accounts[name]
		if a == nil || strings.EqualFold(a.Name, "guest") {
			continue
		}
		if !actor.IsAdmin() && !strings.EqualFold(a.Name, actor.Name) {
			// 普通用户只拿到名字和角色，用于选中授权对象；规则、管理目录、密码状态不外泄
			out = append(out, userView{Name: a.Name, Role: a.Role})
			continue
		}
		uv := userView{
			Name: a.Name, Role: a.Role, HasPwd: a.Password != "",
			Default: strings.Join(a.Rules["default"], "|"),
			Rules:   cloneRules(a.Rules), Manage: append([]string(nil), a.Manage...),
			Roots:   append([]string(nil), a.Roots...),
			Builtin: strings.EqualFold(a.Name, "admin"), Ver: a.Ver,
		}
		if uv.Default == "" {
			uv.Default = "none"
		}
		out = append(out, uv)
	}
	jsonOK(w, http.StatusOK, map[string]interface{}{"users": out, "admin": actor.IsAdmin()})
}

func cloneRules(in map[string][]string) map[string][]string {
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func validUserName(name string) bool {
	if name == "" || len(name) > 32 {
		return false
	}
	if strings.EqualFold(name, "guest") {
		return false // 匿名账号只能由"匿名策略"维护
	}
	if strings.ContainsAny(name, `[]=/\`+"\t\r\n '"+`"#;`) {
		return false
	}
	for _, c := range name {
		if c < 0x20 || c == 0x7f { // 控制字符会污染 ini 与日志
			return false
		}
	}
	return true
}

func (s *Server) adminCreateUser(w http.ResponseWriter, r *http.Request, actor *Account) {
	if !actor.IsAdmin() {
		s.deny(w)
		return
	}
	parseFormAny(r, 1<<20)
	name := strings.TrimSpace(formVal(r, "name"))
	pwd := formVal(r, "password")
	role := strings.ToLower(strings.TrimSpace(formVal(r, "role")))
	rule := canonRule(formVal(r, "default"))
	if !validUserName(name) {
		jsonErr(w, http.StatusBadRequest, "invalid user name")
		return
	}
	if role == "" {
		role = RoleUser
	}
	if role != RoleAdmin && role != RoleUser {
		jsonErr(w, http.StatusBadRequest, "invalid role")
		return
	}
	if role == RoleAdmin && pwd == "" {
		jsonErr(w, http.StatusBadRequest, "admin account requires a password")
		return
	}
	if pwd != "" && len(pwd) < 4 {
		jsonErr(w, http.StatusBadRequest, "password too short")
		return
	}
	if rule == "" {
		rule = "none"
	}

	cfg := s.cfg
	cfg.mu.Lock()
	if _, dup := cfg.findNameFold(name); dup {
		cfg.mu.Unlock()
		jsonErr(w, http.StatusConflict, "user already exists")
		return
	}
	cfg.Accounts[name] = &Account{
		Name: name, Password: hashPassword(pwd), Role: role,
		Rules: map[string][]string{"default": {rule}},
	}
	cfg.Order = append(cfg.Order, name)
	cfg.mu.Unlock()

	s.saveCfg(r)
	s.opsLog(r, actor.Name, "user created", name+" role="+role+" default="+rule)
	jsonOK(w, http.StatusCreated, map[string]string{"name": name, "role": role})
}

func (s *Server) adminUpdateUser(w http.ResponseWriter, r *http.Request, actor *Account) {
	if !actor.IsAdmin() {
		s.deny(w)
		return
	}
	parseFormAny(r, 1<<20)
	name := strings.TrimSpace(formVal(r, "name"))
	cfg := s.cfg
	cfg.mu.RLock()
	target, ok := cfg.lookupAccountLocked(name)
	cfg.mu.RUnlock()
	if !ok || target == nil || strings.EqualFold(target.Name, "guest") {
		s.missing(w)
		return
	}

	// 先把要改的值算出来，全部校验通过后再一次性落库
	cfg.mu.Lock()
	unlocked := false
	defer func() {
		if !unlocked {
			cfg.mu.Unlock()
		}
	}()
	if target.Rules == nil {
		target.Rules = map[string][]string{}
	}

	if hasForm(r, "password") {
		pwd := formVal(r, "password")
		if pwd != "" && len(pwd) < 4 {
			jsonErr(w, http.StatusBadRequest, "password too short")
			return
		}
		target.Password = hashPassword(pwd)
		target.Ver++
		s.opsLog(r, actor.Name, "password reset", target.Name)
	}
	if hasForm(r, "role") {
		role := strings.ToLower(strings.TrimSpace(formVal(r, "role")))
		if role != RoleAdmin && role != RoleUser {
			jsonErr(w, http.StatusBadRequest, "invalid role")
			return
		}
		if strings.EqualFold(target.Name, "admin") && role != RoleAdmin {
			jsonErr(w, http.StatusBadRequest, "builtin admin cannot be demoted")
			return
		}
		if target.IsAdmin() && role == RoleUser && cfg.adminCountLocked() <= 1 {
			jsonErr(w, http.StatusBadRequest, "last admin cannot be demoted")
			return
		}
		if role == RoleAdmin && target.Password == "" {
			jsonErr(w, http.StatusBadRequest, "admin account requires a password")
			return
		}
		target.Role = role
		s.opsLog(r, actor.Name, "role changed", target.Name+" -> "+role)
	}
	if hasForm(r, "default") {
		rule := canonRule(formVal(r, "default"))
		if rule == "" {
			jsonErr(w, http.StatusBadRequest, "invalid rule")
			return
		}
		target.Rules["default"] = []string{rule}
		s.opsLog(r, actor.Name, "default rule changed", target.Name+" -> "+rule)
	}
	if hasForm(r, "manage_add") || hasForm(r, "manage_remove") {
		troots := cfg.rootsForLocked(target)
		if add := strings.TrimSpace(formVal(r, "manage_add")); add != "" {
			if p, ok := absInside(add, troots); ok && !containsFold(target.Manage, p) {
				target.Manage = append(target.Manage, p)
				s.opsLog(r, actor.Name, "manage granted", target.Name+" "+p)
			}
		}
		if del := strings.TrimSpace(formVal(r, "manage_remove")); del != "" {
			if p, ok := absInside(del, troots); ok {
				target.Manage = removeFold(target.Manage, p)
				s.opsLog(r, actor.Name, "manage revoked", target.Name+" "+p)
			}
		}
	}
	if hasForm(r, "root_add") || hasForm(r, "root_remove") {
		if add := strings.TrimSpace(formVal(r, "root_add")); add != "" {
			abs := ""
			if filepath.IsAbs(add) && dirExists(add) {
				abs = cleanRootPath(add)
			} else if p, ok := resolveIn(cfg.rootsForLocked(target), normalizeURLPath(add)); ok && p != "" && dirExists(p) {
				abs = cleanRootPath(p)
			}
			if abs == "" {
				jsonErr(w, http.StatusBadRequest, "root directory does not exist")
				return
			}
			if s.isProtectedAbsPath(abs) {
				jsonErr(w, http.StatusBadRequest, "protected directory cannot be a root")
				return
			}
			if !containsFold(target.Roots, abs) {
				target.Roots = append(target.Roots, abs)
				s.opsLog(r, actor.Name, "root added", target.Name+" "+abs)
			}
		}
		if del := strings.TrimSpace(formVal(r, "root_remove")); del != "" {
			abs := ""
			if filepath.IsAbs(del) {
				abs = cleanRootPath(del)
			} else if p, ok := resolveIn(cfg.rootsForLocked(target), normalizeURLPath(del)); ok && p != "" {
				abs = cleanRootPath(p)
			}
			if abs != "" {
				target.Roots = removeFold(target.Roots, abs)
				s.opsLog(r, actor.Name, "root removed", target.Name+" "+abs)
			}
		}
	}
	// 只有全部校验通过才解锁并保存配置；校验失败提前返回不能把半截配置写盘
	unlocked = true
	cfg.mu.Unlock()
	s.saveCfg(r)
	jsonOK(w, http.StatusOK, map[string]interface{}{"name": target.Name, "role": target.Role})
}

func (s *Server) adminDeleteUser(w http.ResponseWriter, r *http.Request, actor *Account) {
	if !actor.IsAdmin() {
		s.deny(w)
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		parseFormAny(r, 1<<20)
		name = strings.TrimSpace(formVal(r, "name"))
	}
	cfg := s.cfg
	cfg.mu.Lock()
	target, ok := cfg.lookupAccountLocked(name)
	if !ok || target == nil {
		cfg.mu.Unlock()
		s.missing(w)
		return
	}
	switch {
	case strings.EqualFold(target.Name, actor.Name):
		cfg.mu.Unlock()
		jsonErr(w, http.StatusBadRequest, "cannot delete yourself")
		return
	case strings.EqualFold(target.Name, "admin"):
		cfg.mu.Unlock()
		jsonErr(w, http.StatusBadRequest, "builtin admin cannot be deleted")
		return
	case strings.EqualFold(target.Name, "guest"):
		cfg.mu.Unlock()
		jsonErr(w, http.StatusBadRequest, "guest is managed by anonymous policy")
		return
	case target.IsAdmin() && cfg.adminCountLocked() <= 1:
		cfg.mu.Unlock()
		jsonErr(w, http.StatusBadRequest, "last admin cannot be deleted")
		return
	}
	delete(cfg.Accounts, target.Name)
	keep := cfg.Order[:0]
	for _, n := range cfg.Order {
		if !strings.EqualFold(n, target.Name) {
			keep = append(keep, n)
		}
	}
	cfg.Order = keep
	cfg.mu.Unlock()

	s.saveCfg(r)
	s.opsLog(r, actor.Name, "user deleted", target.Name)
	w.WriteHeader(http.StatusNoContent)
}

// adminTree 返回某目录下的子目录（只列目录），附带目标用户的生效权限
func (s *Server) adminTree(w http.ResponseWriter, r *http.Request, actor *Account) {
	urlPath := normalizeURLPath(queryOr(r, "path", "/"))
	targetName := strings.TrimSpace(queryOr(r, "user", ""))
	cfg := s.cfg
	cfg.mu.RLock()
	var target *Account
	var ok bool
	if targetName == "" {
		target = actor
	} else {
		target, ok = cfg.lookupAccountLocked(targetName)
	}
	var roots []string
	if target != nil {
		roots = cfg.rootsForLocked(target)
	}
	cfg.mu.RUnlock()
	if target == nil || (targetName != "" && !ok) {
		s.missing(w)
		return
	}
	// 普通用户只能看自己的树；被委派管理某目录时，只能看那个目录下的树
	crossUser := !strings.EqualFold(target.Name, actor.Name)
	if crossUser && !actor.IsAdmin() {
		if urlPath == "/" {
			s.deny(w)
			return
		}
	}

	nodes := make([]treeNode, 0, 64)
	// 虚拟根：该用户有多个根时，第一层是各根的名字
	if urlPath == "/" && len(roots) > 1 {
		for _, root := range roots {
			nodes = append(nodes, s.treeNodeFor(actor, target, "/"+rootTag(root, roots), rootTag(root, roots), root, true))
		}
		jsonOK(w, http.StatusOK, map[string]interface{}{"path": "/", "nodes": nodes})
		return
	}

	osPath, ok := resolveIn(roots, urlPath)
	if !ok || osPath == "" {
		s.bad(w)
		return
	}
	// 树也不能读进保护目录（.ssh/.git 等），否则会泄露其子目录名
	if s.isDeniedPath(osPath) {
		s.deny(w)
		return
	}
	if crossUser && !actor.IsAdmin() && !actor.managesPath(osPath) {
		s.deny(w)
		return
	}

	// 单根用户：把根本身作为 self 返回，这样根目录也能单独配权限、看真实路径
	var self *treeNode
	if urlPath == "/" {
		n := s.treeNodeFor(actor, target, "/", rootName(osPath), osPath, true)
		self = &n
	}

	ents, err := os.ReadDir(osPath)
	if err != nil {
		s.bad(w)
		return
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		if s.isHidden(e.Name()) {
			continue
		}
		child := filepath.Join(osPath, e.Name())
		if s.isDeniedPath(child) {
			continue
		}
		// 普通用户看不到自己完全无权的目录，避免借树枚举
		if !actor.IsAdmin() && s.cfg.maskFor(actor, child) == 0 {
			continue
		}
		cp := strings.TrimRight(urlPath, "/") + "/" + e.Name()
		nodes = append(nodes, s.treeNodeFor(actor, target, cp, e.Name(), child, false))
	}
	sort.Slice(nodes, func(i, j int) bool { return strings.ToLower(nodes[i].Name) < strings.ToLower(nodes[j].Name) })
	out := map[string]interface{}{"path": urlPath, "nodes": nodes}
	if self != nil {
		out["self"] = self
	}
	jsonOK(w, http.StatusOK, out)
}

func (s *Server) treeNodeFor(actor, target *Account, urlPath, name, osPath string, isRoot bool) treeNode {
	cfg := s.cfg
	cfg.mu.RLock()
	mask := cfg.maskForLocked(target, osPath)
	key, _ := longestRule(target, osPath)
	exactKey, exact := ruleAt(target, osPath)
	def := ""
	if v, ok := target.Rules["default"]; ok && len(v) > 0 {
		def = v[0]
	}
	cfg.mu.RUnlock()

	rule := ""
	switch {
	case target.IsAdmin():
		rule = "admin"
	case exact:
		rule = exactKey
	case key != "":
		rule = key // 从上层目录的显式规则继承
	case def != "":
		rule = "default"
	}
	tn := treeNode{
		Name: name, Path: urlPath, Mask: maskString(mask), Rule: rule, Explicit: exact,
		Manage:   target.managesPath(osPath),
		Root:     isRoot || containsFold(target.Roots, osPath),
		Denied:   s.isDeniedPath(osPath),
		Editable: actor.IsAdmin() && !target.IsAdmin() && !s.isDeniedPath(osPath),
	}
	if isRoot || containsFold(target.Roots, osPath) {
		tn.OSPath = osPath
	}
	if !actor.IsAdmin() {
		// 普通用户：只能在委派目录内操作，且目标不能是管理员
		tn.Editable = !target.IsAdmin() && actor.managesPath(osPath)
	}
	return tn
}

// adminSetPerm 设置或清除某用户在某目录上的显式规则；rule 为空表示回到继承
func (s *Server) adminSetPerm(w http.ResponseWriter, r *http.Request, actor *Account) {
	parseFormAny(r, 1<<20)
	name := strings.TrimSpace(formVal(r, "user"))
	ruleRaw := strings.TrimSpace(formVal(r, "rule"))
	urlPath := normalizeURLPath(formVal(r, "path"))

	cfg := s.cfg
	cfg.mu.RLock()
	target, ok := cfg.lookupAccountLocked(name)
	cfg.mu.RUnlock()
	if !ok || target == nil {
		jsonErr(w, http.StatusNotFound, "user not found")
		return
	}
	if strings.EqualFold(target.Name, "guest") {
		jsonErr(w, http.StatusBadRequest, "use anonymous policy for guest")
		return
	}
	if target.IsAdmin() {
		jsonErr(w, http.StatusBadRequest, "admin always has full permission")
		return
	}
	troots := s.cfg.rootsForAcc(target)
	osPath, ok := resolveIn(troots, urlPath)
	if !ok || osPath == "" || !insideAny(troots, osPath) {
		s.bad(w)
		return
	}
	if s.isDeniedPath(osPath) {
		s.deny(w)
		return
	}

	var mask PermMask
	if ruleRaw != "" {
		rule := canonRule(ruleRaw)
		if rule == "" {
			jsonErr(w, http.StatusBadRequest, "invalid rule")
			return
		}
		mask = parseMaskName(rule)
		ruleRaw = rule
	}

	if !actor.IsAdmin() {
		// 委派目录 + 子集原则：授出权限不得超过自己在该路径的权限
		if !actor.managesPath(osPath) {
			s.deny(w)
			return
		}
		if !subsetMask(s.cfg.maskFor(actor, osPath), mask) {
			jsonErr(w, http.StatusForbidden, "cannot grant more than your own permission")
			return
		}
	}

	cfg.mu.Lock()
	if target.Rules == nil {
		target.Rules = map[string][]string{}
	}
	removeRulePath(target, osPath)
	if ruleRaw != "" {
		target.Rules[ruleRaw] = append(target.Rules[ruleRaw], osPath)
	}
	eff := cfg.maskForLocked(target, osPath)
	cfg.mu.Unlock()

	s.saveCfg(r)
	action := "rule cleared"
	if ruleRaw != "" {
		action = "rule set " + ruleRaw
	}
	s.opsLog(r, actor.Name, action, target.Name+" "+osPath)
	jsonOK(w, http.StatusOK, map[string]interface{}{"mask": maskString(eff), "rule": ruleRaw})
}

func (s *Server) adminGetAnon(w http.ResponseWriter, actor *Account) {
	cfg := s.cfg
	cfg.mu.RLock()
	mode := "none"
	if a, ok := cfg.lookupAccountLocked("guest"); ok && a != nil {
		if v, ok := a.Rules["default"]; ok && len(v) > 0 {
			mode = v[0]
		}
	}
	cfg.mu.RUnlock()
	jsonOK(w, http.StatusOK, map[string]interface{}{"mode": mode, "admin": actor.IsAdmin()})
}

// adminAnon 匿名策略：rwd=免密全权 r=只读 none=禁止
func (s *Server) adminAnon(w http.ResponseWriter, r *http.Request, actor *Account) {
	if !actor.IsAdmin() {
		s.deny(w)
		return
	}
	parseFormAny(r, 1<<20)
	mode := strings.ToLower(strings.TrimSpace(formVal(r, "mode")))
	switch mode {
	case "rwd", "r":
	case "none":
	default:
		jsonErr(w, http.StatusBadRequest, "invalid mode")
		return
	}
	cfg := s.cfg
	cfg.mu.Lock()
	key := "guest"
	var acc *Account
	if a, ok := cfg.lookupAccountLocked("guest"); ok {
		acc = a
	}
	if acc == nil {
		acc = &Account{Name: "guest", Role: RoleUser, Rules: map[string][]string{}}
		cfg.Accounts[key] = acc
		cfg.Order = append(cfg.Order, key)
	}
	if acc.Rules == nil {
		acc.Rules = map[string][]string{}
	}
	acc.Rules["default"] = []string{mode}
	cfg.mu.Unlock()

	s.saveCfg(r)
	s.opsLog(r, actor.Name, "anonymous policy", mode)
	jsonOK(w, http.StatusOK, map[string]string{"mode": mode})
}

// ---------------------------------------------------------------- 目录选择

// adminBrowse 服务端列目录：跨平台可用，作为系统对话框不可用时的兜底
func (s *Server) adminBrowse(w http.ResponseWriter, r *http.Request, actor *Account) {
	if !actor.IsAdmin() {
		s.deny(w)
		return
	}
	p := strings.TrimSpace(r.URL.Query().Get("path"))
	type entry struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	out := map[string]interface{}{"path": p, "dirs": []entry{}, "parent": ""}
	if p == "" {
		if runtime.GOOS == "windows" {
			// 先给盘符，逐层往下点
			for c := 'A'; c <= 'Z'; c++ {
				d := string(c) + ":\\"
				if dirExists(d) {
					out["dirs"] = append(out["dirs"].([]entry), entry{Name: string(c) + ":", Path: d})
				}
			}
			out["path"] = ""
			jsonOK(w, http.StatusOK, out)
			return
		}
		p = "/"
	}
	abs, err := filepath.Abs(p)
	if err != nil || !dirExists(abs) {
		s.bad(w)
		return
	}
	// 保护名单内的目录（.ssh/.git/密钥目录等）连名字都不给列
	if s.isDeniedPath(abs) {
		s.deny(w)
		return
	}
	ents, err := os.ReadDir(abs)
	if err != nil {
		s.bad(w)
		return
	}
	dirs := make([]entry, 0, len(ents))
	for _, e := range ents {
		child := filepath.Join(abs, e.Name())
		if !e.IsDir() || s.isHidden(e.Name()) || s.isDeniedPath(child) {
			continue
		}
		dirs = append(dirs, entry{Name: e.Name(), Path: child})
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name) })
	out["dirs"] = dirs
	out["path"] = abs
	if parent := filepath.Dir(abs); parent != abs {
		out["parent"] = parent
	}
	jsonOK(w, http.StatusOK, out)
}

// adminPickDir 调系统文件夹选择框（Windows/macOS/Linux 桌面），无 GUI 时返回 501 由前端回退到浏览
func (s *Server) adminPickDir(w http.ResponseWriter, r *http.Request, actor *Account) {
	if !actor.IsAdmin() {
		s.deny(w)
		return
	}
	// 只允许 POST：GET 会被跨站顶层跳转利用来在服务器桌面上弹框
	if r.Method != http.MethodPost {
		jsonErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		script := `Add-Type -AssemblyName System.Windows.Forms | Out-Null;` +
			`$d = New-Object System.Windows.Forms.FolderBrowserDialog;` +
			`$d.Description = '选择根目录';$d.ShowNewFolderButton = $true;` +
			`if ($d.ShowDialog() -eq 'OK') { [Console]::Out.Write($d.SelectedPath) }`
		cmd = exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-STA", "-Command", script)
	case "darwin":
		cmd = exec.CommandContext(ctx, "osascript", "-e", `POSIX path of (choose folder with prompt "选择根目录")`)
	default:
		// Linux：zenity 优先，其次 kdialog；都没有就是无 GUI 环境
		if _, err := exec.LookPath("zenity"); err == nil {
			cmd = exec.CommandContext(ctx, "zenity", "--file-selection", "--directory", "--title=选择根目录")
		} else if _, err := exec.LookPath("kdialog"); err == nil {
			cmd = exec.CommandContext(ctx, "kdialog", "--getexistingdirectory", "/")
		} else {
			jsonErr(w, http.StatusNotImplemented, "当前环境没有可用的图形目录选择器，请手动输入或使用浏览")
			return
		}
	}
	out, err := cmd.Output()
	if err != nil {
		jsonErr(w, http.StatusNotImplemented, "未选择目录或无法弹出系统对话框")
		return
	}
	p := cleanRootPath(strings.TrimSpace(strings.TrimRight(string(out), "\r\n")))
	if p == "" || !dirExists(p) {
		jsonErr(w, http.StatusBadRequest, "返回的目录不存在")
		return
	}
	jsonOK(w, http.StatusOK, map[string]string{"path": p})
}

// ---------------------------------------------------------------- 服务器设置（覆盖 CLI 的 show / set / save / port / restart）

type settingView struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Kind    int    `json:"kind"` // 0 文本 1 数字 2 开关 3 列表 4 开关(enable/disable)
	Restart bool   `json:"restart"`
	Usage   string `json:"usage"`
	Value   string `json:"value"`
}

func (s *Server) adminGetSettings(w http.ResponseWriter, r *http.Request, actor *Account) {
	if !actor.IsAdmin() {
		s.deny(w)
		return
	}
	cfg := s.cfg
	cfg.mu.RLock()
	defer cfg.mu.RUnlock()
	out := make([]settingView, 0, len(confKeySpecs))
	for _, spec := range confKeySpecs {
		out = append(out, settingView{Key: spec.Key, Label: spec.Label, Kind: int(spec.Kind),
			Restart: spec.Restart, Usage: spec.Usage, Value: spec.get(cfg)})
	}
	jsonOK(w, http.StatusOK, map[string]interface{}{"settings": out, "port": cfg.Port})
}

func (s *Server) adminSetSettings(w http.ResponseWriter, r *http.Request, actor *Account) {
	if !actor.IsAdmin() {
		s.deny(w)
		return
	}
	type kv struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	var items []kv
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		var in struct {
			Items []kv `json:"items"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			jsonErr(w, http.StatusBadRequest, "请求格式错误")
			return
		}
		items = in.Items
	} else {
		parseFormAny(r, 1<<20)
		items = append(items, kv{formVal(r, "key"), formVal(r, "value")})
	}
	needRestart := false
	for _, it := range items {
		key := strings.TrimSpace(it.Key)
		if key == "" {
			continue
		}
		// 共享目录必须存在且不能是保护目录，避免把 ~/.ssh 之类设成根绕过屏蔽
		if key == "path" {
			for _, one := range strings.Split(it.Value, "|") {
				one = strings.TrimSpace(one)
				if one == "" {
					continue
				}
				if !filepath.IsAbs(one) || !dirExists(one) {
					jsonErr(w, http.StatusBadRequest, "共享目录必须是已存在的绝对路径: "+one)
					return
				}
				if s.isDeniedPath(cleanRootPath(one)) {
					jsonErr(w, http.StatusBadRequest, "受保护目录不能作为共享目录: "+one)
					return
				}
			}
		}
		restart, err := s.cfg.confSet(key, it.Value)
		if err != nil {
			jsonErr(w, http.StatusBadRequest, key+": "+err.Error())
			return
		}
		needRestart = needRestart || restart
	}
	s.saveCfg(r)
	s.opsLog(r, actor.Name, "settings changed", "web")
	jsonOK(w, http.StatusOK, map[string]interface{}{"ok": true, "needsRestart": needRestart})
}

// ---------------------------------------------------------------- 小工具

func (s *Server) saveCfg(r *http.Request) {
	if err := s.persistConfig(); err != nil {
		s.opsLog(r, "", "config save failed", err.Error())
	}
}

func hasForm(r *http.Request, key string) bool {
	if r.Form != nil {
		if _, ok := r.Form[key]; ok {
			return true
		}
	}
	if r.MultipartForm != nil {
		if _, ok := r.MultipartForm.Value[key]; ok {
			return true
		}
	}
	return false
}

func queryOr(r *http.Request, key, def string) string {
	if v := r.URL.Query().Get(key); v != "" {
		return v
	}
	return def
}

// canonRule 把各种写法归一成 ini 里认的四档，非法写法返回 ""
func canonRule(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "none", "n":
		return "none"
	case "r":
		return "r"
	case "rw", "w":
		return "w"
	case "rwd", "d":
		return "d"
	}
	return ""
}

// absInside 绝对化并校验落在给定根内；用于委派目录、根目录设置
func absInside(p string, roots []string) (string, bool) {
	abs, err := filepath.Abs(strings.TrimSpace(p))
	if err != nil {
		return "", false
	}
	if !insideAny(roots, abs) {
		return "", false
	}
	return cleanRootPath(abs), true
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// sameOrigin 判断 Origin/Referer 是否与当前 Host 同源（只比较主机与端口，兼容 http/https 反代）
func sameOrigin(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

// sameOriginRequest 写请求的来源校验：优先 Origin，没有就退回 Referer；
// 两者都没有（命令行、测试、老客户端）才放行。
func sameOriginRequest(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" {
		return sameOrigin(o, r.Host)
	}
	if ref := r.Header.Get("Referer"); ref != "" {
		return sameOrigin(ref, r.Host)
	}
	return true
}

func containsFold(list []string, p string) bool {
	for _, x := range list {
		if strings.EqualFold(filepath.Clean(x), filepath.Clean(p)) {
			return true
		}
	}
	return false
}

func removeFold(list []string, p string) []string {
	out := list[:0]
	for _, x := range list {
		if !strings.EqualFold(filepath.Clean(x), filepath.Clean(p)) {
			out = append(out, x)
		}
	}
	return out
}
