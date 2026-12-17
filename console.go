package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 终端相关的平台实现见 console_windows.go / console_other.go

type console struct {
	s       *Server
	r       *bufio.Reader
	stop    func()
	running bool // HTTP 监听是否在跑（stop / start 切换）
}

// cmdDoc 控制台命令说明：help 概览、help <命令> 详情、拼错时给建议，都从这张表来
type cmdDoc struct {
	name    string
	aliases []string
	group   string // "server" / "user" / "config"
	usage   string
	zh      string
	en      string
	example string
}

var cmdDocs = []cmdDoc{
	{"status", []string{"st"}, "server", "status", "查看服务状态：是否在跑、端口、地址、共享目录、账户数", "show status: running, port, URLs, shared paths, accounts", "status"},
	{"start", nil, "server", "start", "启动或重新启动 HTTP 监听（端口被改后用它）", "start the HTTP listener", "start"},
	{"stop", nil, "server", "stop", "停止 HTTP 监听但保留控制台，之后可用 start 恢复", "stop the HTTP listener but keep the console", "stop"},
	{"restart", []string{"rs"}, "server", "restart", "重启 HTTP 监听（端口/证书改动生效）", "restart the HTTP listener", "restart"},
	{"open", []string{"browse", "web"}, "server", "open", "用系统默认浏览器打开本机地址", "open the local URL in the default browser", "open"},
	{"port", nil, "server", "port <端口>", "修改监听端口（等价于 set port，之后 restart/start 生效）", "change the listening port (needs restart)", "port 8080"},
	{"quit", []string{"exit", "q"}, "server", "quit", "停止服务并退出", "stop the server and exit", "quit"},

	{"users", []string{"ls"}, "user", "users", "列出所有账户、角色、默认权限和逐路径规则", "list accounts and permissions", "users"},
	{"adduser", []string{"add"}, "user", "adduser", "新增用户（交互输入名字/密码/权限）", "add a user (interactive)", "adduser"},
	{"passwd", []string{"pwd"}, "user", "passwd [用户名]", "修改密码；留空改为免密，改完旧会话立即失效", "change a password; empty makes it passwordless", "passwd bob"},
	{"userset", []string{"chmod"}, "user", "userset <用户> <权限> [路径] | userset <用户> unset <路径>", "修改默认权限，或给某个绝对路径单独设权限/清除规则", "change default permission or per-path rule", "userset bob rw D:\\pub"},
	{"deluser", []string{"del"}, "user", "deluser <用户名>", "删除用户", "delete a user", "deluser bob"},
	{"anon", []string{"guest"}, "user", "anon", "设置匿名访问：免密全权 / 只读 / 禁止（只改默认权限）", "anonymous access: full / read-only / forbidden", "anon"},

	{"set", nil, "config", "set [键] [值]", "不带参数列出全部配置项；只给键看说明与当前值；给键和值则修改并保存", "list, inspect or change config keys", "set html.title 我的网盘"},
	{"show", []string{"conf"}, "config", "show", "查看当前完整配置（全局项 + 配置文件路径 + 账户）", "show the full config", "show"},
	{"save", nil, "config", "save", "把当前配置写回 ini 文件（set/port/用户命令会自动保存）", "write the config back to the ini file", "save"},
	{"help", []string{"h", "?"}, "config", "help [命令]", "显示命令概览；help <命令> 查看单条命令用法", "show this help, or help <command>", "help userset"},
}

func ask(r *bufio.Reader, prompt, def string) string {
	if def != "" {
		sayf("%s [%s]: ", tr(prompt), def)
	} else {
		sayf("%s: ", tr(prompt))
	}
	line, _ := r.ReadString('\n')
	if line = strings.TrimSpace(line); line == "" {
		return def
	}
	return line
}

func askYes(r *bufio.Reader, prompt string, def bool) bool {
	d := "y/N"
	if def {
		d = "Y/n"
	}
	for {
		switch strings.ToLower(ask(r, prompt+" ("+d+")", "")) {
		case "":
			return def
		case "y", "yes", "是":
			return true
		case "n", "no", "否":
			return false
		}
		say(T("  请输入 y 或 n", "  please answer y or n"))
	}
}

// askPassword 读两次密码；空密码表示免密。返回的第二个值表示是否通过校验
func askPassword(r *bufio.Reader, prompt string) (string, bool) {
	pwd := readPassword(r, prompt)
	if pwd == "" {
		return "", true
	}
	if len(pwd) < 4 {
		say(T("  密码太短，至少 4 位", "  password too short, need at least 4 characters"))
		return "", false
	}
	if again := readPassword(r, T("  再输一次确认: ", "  repeat to confirm: ")); again != pwd {
		say(T("  两次输入不一致，请重来", "  passwords do not match, try again"))
		return "", false
	}
	return pwd, true
}

func (c *console) user(name string) *Account {
	c.s.cfg.mu.RLock()
	defer c.s.cfg.mu.RUnlock()
	return c.s.cfg.Accounts[name]
}

func (c *console) prompt() string {
	if !c.running {
		return T("mini-file [已停止]> ", "mini-file [stopped]> ")
	}
	c.s.cfg.mu.RLock()
	port := c.s.cfg.Port
	c.s.cfg.mu.RUnlock()
	return fmt.Sprintf("mini-file :%d> ", port)
}

// runConsole 常驻交互控制台：服务在后台跑，这里随时改配置。
// onReady 在首次引导（创建管理员那一问）结束后调用一次，供上层决定何时开浏览器。
func runConsole(s *Server, stop func(), onReady func()) {
	c := &console{s: s, r: bufio.NewReader(os.Stdin), stop: stop, running: true}
	say("------------------------------------------------------------------")
	sayf(T("  MINI FILE %s 管理控制台，服务正在后台运行。\n", "  MINI FILE %s console, server is running in the background.\n"), version)
	say(T("  输入 help 查看命令，status 看运行状态，quit 停止服务并退出。\n",
		"  Type help for commands, status for runtime info, quit to stop and exit.\n"))
	say("------------------------------------------------------------------")

	if len(s.cfg.Accounts) == 0 {
		say(T("\n  [提示] 当前没有任何账户，任何人都能匿名读写删除。", "\n  [note] no account yet: anyone can read, write and delete anonymously."))
		if askYes(c.r, T("  现在就创建管理员账户吗？", "  create an admin account now?"), true) {
			c.cmdAddUser(true)
		}
	}
	if onReady != nil {
		onReady()
	}

	for {
		sayraw("\n" + c.prompt())
		line, err := c.r.ReadString('\n')
		if err != nil {
			say()
			return
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !c.exec(line) {
			return
		}
	}
}

// exec 执行一行控制台输入；返回 false 表示退出控制台
func (c *console) exec(line string) bool {
	f := strings.Fields(line)
	if len(f) == 0 {
		return true
	}
	cmd := strings.ToLower(f[0])
	switch cmd {
	case "help", "h", "?":
		if len(f) > 1 {
			c.helpCmd(f[1])
		} else {
			c.help()
		}
	case "status", "st":
		c.cmdStatus()
	case "start":
		c.cmdStart()
	case "stop":
		c.cmdStop()
	case "restart", "rs":
		c.cmdRestart()
	case "open", "browse", "web":
		c.cmdOpen()
	case "users", "ls":
		c.cmdUsers()
	case "adduser", "add":
		c.cmdAddUser(false)
	case "passwd", "pwd":
		c.cmdPasswd(f)
	case "deluser", "del":
		c.cmdDelUser(f)
	case "userset", "chmod":
		c.cmdUserSet(f)
	case "anon", "guest":
		c.cmdAnon()
	case "show", "conf":
		c.cmdShow()
	case "set":
		c.cmdSet(f)
	case "save":
		c.cmdSave()
	case "port":
		c.cmdPort(f)
	case "quit", "exit", "q":
		say(T("  正在停止服务并退出...", "  stopping server and exiting..."))
		if c.running {
			c.stop()
		}
		return false
	default:
		if sug := suggestCmd(cmd); sug != "" {
			sayf(T("  未知命令: %s，是不是想输入 %s？（help 查看全部命令）\n",
				"  unknown command: %s, did you mean %s? (type help for all commands)\n"), f[0], sug)
		} else {
			sayf(T("  未知命令: %s（输入 help 查看全部命令）\n", "  unknown command: %s (type help for all commands)\n"), f[0])
		}
	}
	return true
}

// suggestCmd 在命令名/别名里找编辑距离最近的，拼错时给一句提示
func suggestCmd(in string) string {
	best, bestD := "", 3 // 距离 >=3 不提示
	for _, d := range cmdDocs {
		names := append([]string{d.name}, d.aliases...)
		for _, n := range names {
			dist := editDistance(in, n)
			if dist < bestD || (dist == bestD && dist > 0 && len(n) < len(best)) {
				best, bestD = d.name, dist
			}
		}
	}
	return best
}

func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			m := prev[j] + 1
			if cur[j-1]+1 < m {
				m = cur[j-1] + 1
			}
			if prev[j-1]+cost < m {
				m = prev[j-1] + cost
			}
			cur[j] = m
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

func (c *console) help() {
	if isEN() {
		sayraw(`
  ── server ──
`)
		for _, d := range cmdDocs {
			if d.group == "server" {
				sayf("  %s\n", padRight(d.usage, 34)+d.en)
			}
		}
		sayraw(`
  ── accounts ──
`)
		for _, d := range cmdDocs {
			if d.group == "user" {
				sayf("  %s\n", padRight(d.usage, 34)+d.en)
			}
		}
		sayraw(`
  ── config ──
`)
		for _, d := range cmdDocs {
			if d.group == "config" {
				sayf("  %s\n", padRight(d.usage, 34)+d.en)
			}
		}
		sayraw(`
  help <command> shows details and an example for one command.
  ── config keys ──
`)
	} else {
		sayraw(`
  ── 服务 ──
`)
		for _, d := range cmdDocs {
			if d.group == "server" {
				sayf("  %s\n", padRight(d.usage, 40)+d.zh)
			}
		}
		sayraw(`
  ── 账户 ──
`)
		for _, d := range cmdDocs {
			if d.group == "user" {
				sayf("  %s\n", padRight(d.usage, 40)+d.zh)
			}
		}
		sayraw(`
  ── 配置 ──
`)
		for _, d := range cmdDocs {
			if d.group == "config" {
				sayf("  %s\n", padRight(d.usage, 40)+d.zh)
			}
		}
		sayraw(`
  小技巧：输入命令前缀不区分大小写；拼错会给出最接近的命令；help <命令> 看详情和示例。
  ── 配置项 ──
`)
	}
	for _, spec := range confKeySpecs {
		tail := spec.Usage
		if isEN() {
			if v, ok := confUsageEN[spec.Key]; ok {
				tail = v
			}
		}
		if spec.Restart {
			tail += T("（需 restart）", " (needs restart)")
		}
		sayf("  %s%s\n", padRight(spec.Key, 16), tail)
	}
	sayraw(T("\n  ── 权限位 ──\n  r=只读  w=可写  d=可删除，可组合 rw / rwd；none=无权限\n",
		"\n  ── permission bits ──\n  r=read  w=write  d=delete, combine as rw / rwd; none=no access\n"))
}

// helpCmd 打印单条命令的详细用法
func (c *console) helpCmd(name string) {
	name = strings.ToLower(strings.TrimPrefix(name, "--"))
	for _, d := range cmdDocs {
		hit := d.name == name
		for _, a := range d.aliases {
			if a == name {
				hit = true
			}
		}
		if !hit {
			continue
		}
		group := map[string]string{"server": "服务", "user": "账户", "config": "配置"}[d.group]
		if isEN() {
			group = d.group
		}
		sayf("  %s  [%s]\n", d.name, group)
		sayf("  用法: %s\n", d.usage)
		if isEN() {
			sayf("  说明: %s\n", d.en)
		} else {
			sayf("  说明: %s\n", d.zh)
		}
		if len(d.aliases) > 0 {
			sayf("  别名: %s\n", strings.Join(d.aliases, ", "))
		}
		sayf("  示例: %s\n", d.example)
		if d.name == "set" {
			sayraw(T("  配置项清单见 help 下半部分；set <键> 可查看单项说明与当前值\n",
				"  see the config key list in help; set <key> shows one key's usage and value\n"))
		}
		return
	}
	// 不是命令就当作配置项查
	if spec := findConfKey(name); spec != nil {
		c.showKey(spec)
		return
	}
	sayf(T("  没有名为 %s 的命令或配置项（输入 help 查看全部）\n", "  no command or config key named %s (type help)\n"), name)
}

// showKey 打印单个配置项的键名、中文名、说明、取值和当前值
func (c *console) showKey(spec *confKeySpec) {
	c.s.cfg.mu.RLock()
	val := spec.get(c.s.cfg)
	c.s.cfg.mu.RUnlock()
	if val == "" {
		val = T("（未设置）", "(not set)")
	}
	usage := spec.Usage
	if isEN() {
		if v, ok := confUsageEN[spec.Key]; ok {
			usage = v
		}
	}
	sayf("  %s  %s\n", spec.Key, spec.Label)
	sayf(T("  取值: %s\n", "  values: %s\n"), usage)
	if spec.Restart {
		say(T("  生效: 修改后需要 restart\n", "  effect: needs restart\n"))
	} else {
		say(T("  生效: 立即生效并自动保存\n", "  effect: takes effect immediately and is saved\n"))
	}
	sayf(T("  当前: %s\n", "  value: %s\n"), val)
	sayf(T("  修改: set %s <值>\n", "  change: set %s <value>\n"), spec.Key)
}

func (c *console) cmdStatus() {
	cfg := c.s.cfg
	state := T("运行中", "running")
	if !c.running {
		state = T("已停止（start 恢复）", "stopped (use start)")
	}
	sayf(T("  状态      : %s\n", "  status    : %s\n"), state)
	cfg.mu.RLock()
	port := cfg.Port
	accounts := len(cfg.Order)
	anon := c.anonDescLocked()
	cfg.mu.RUnlock()
	sayf(T("  监听端口  : %d\n", "  port      : %d\n"), port)
	sayf(T("  共享目录  : %s\n", "  shared    : %s\n"), strings.Join(c.s.Roots, " | "))
	sayf(T("  本机地址  : http://127.0.0.1:%d\n", "  local URL : http://127.0.0.1:%d\n"), port)
	ips := localIPs()
	for i, ip := range ips {
		if i >= 4 {
			sayf(T("              ... 另有 %d 个地址\n", "              ... and %d more\n"), len(ips)-4)
			break
		}
		sayf(T("  局域网地址: http://%s:%d\n", "  LAN URL   : http://%s:%d\n"), ip, port)
	}
	sayf("  WebDAV    : http://127.0.0.1:%d/webdav\n", port)
	sayf(T("  配置文件  : %s\n", "  config    : %s\n"), c.s.cfg.confPath())
	sayf(T("  账户数量  : %d（users 查看明细）\n", "  accounts  : %d (see users)\n"), accounts)
	sayf(T("  匿名访问  : %s\n", "  anonymous : %s\n"), anon)
}

// anonDescLocked 用一句话描述匿名访客当前的实际权限（调用方需持锁）
func (c *console) anonDescLocked() string {
	cfg := c.s.cfg
	if a, ok := cfg.lookupAccountLocked("guest"); ok && a != nil {
		if v := strings.Join(a.Rules["default"], "|"); v != "" {
			return v + T("（[guest] 规则）", " ([guest] rule)")
		}
		return "none（[guest] 未设置默认权限）"
	}
	if cfg.hasUserAccountsLocked() {
		return "none" + T("（已建账户且未配置 [guest]，匿名无权限，可用 anon 开启）",
			" (accounts exist without [guest]; use anon to allow access)")
	}
	return "rwd" + T("（尚未配置任何账户，匿名全权）", " (no account yet, anonymous has full access)")
}

func (c *console) cmdStart() {
	if c.running {
		say(T("  服务已在运行；要应用端口/证书改动请用 restart\n", "  already running; use restart to apply port/cert changes\n"))
		return
	}
	if err := c.s.start(); err != nil {
		sayf(T("  ✗ 启动失败: %v\n", "  ✗ failed to start: %v\n"), err)
		return
	}
	c.running = true
	sayf(T("  ✓ 已启动，监听端口 %d\n", "  ✓ started on port %d\n"), c.s.cfg.Port)
}

func (c *console) cmdStop() {
	if !c.running {
		say(T("  服务本来就没有运行\n", "  server is not running\n"))
		return
	}
	c.stop()
	c.running = false
	say(T("  ✓ 已停止 HTTP 监听（控制台仍在，start 恢复，quit 退出）\n",
		"  ✓ HTTP listener stopped (console stays; start to resume, quit to exit)\n"))
}

func (c *console) cmdRestart() {
	if !c.running {
		c.cmdStart()
		return
	}
	if err := c.s.restart(); err != nil {
		sayf(T("  ✗ 重启失败: %v\n", "  ✗ restart failed: %v\n"), err)
		return
	}
	sayf(T("  ✓ 已重启，监听端口 %d\n", "  ✓ restarted on port %d\n"), c.s.cfg.Port)
}

func (c *console) cmdOpen() {
	if !c.running {
		say(T("  服务未运行，先 start 再打开\n", "  server is stopped; start it first\n"))
		return
	}
	url := fmt.Sprintf("http://127.0.0.1:%d", c.s.cfg.Port)
	if err := openURL(url); err != nil {
		sayf(T("  未能自动打开浏览器，请手动访问 %s\n", "  could not open browser, visit %s manually\n"), url)
		return
	}
	sayf(T("  ✓ 已在浏览器打开 %s\n", "  ✓ opened %s in browser\n"), url)
}

func (c *console) cmdPort(f []string) {
	if len(f) < 2 {
		c.s.cfg.mu.RLock()
		cur := c.s.cfg.Port
		c.s.cfg.mu.RUnlock()
		sayf(T("  当前端口: %d\n  用法: port <端口>（1-65535，如 port 8080）\n",
			"  current port: %d\n  usage: port <number> (1-65535, e.g. port 8080)\n"), cur)
		return
	}
	if _, err := c.s.cfg.confSet("port", f[1]); err != nil {
		sayf(T("  ✗ 端口不合法: %v\n", "  ✗ invalid port: %v\n"), err)
		return
	}
	c.applySideEffects("port")
	c.cmdSave()
	if c.running {
		sayf(T("  ✓ 端口已改为 %d，执行 restart 生效\n", "  ✓ port set to %d, run restart to apply\n"), c.s.cfg.Port)
	} else {
		sayf(T("  ✓ 端口已改为 %d，执行 start 启动\n", "  ✓ port set to %d, run start to launch\n"), c.s.cfg.Port)
	}
}

func (c *console) cmdUsers() {
	cfg := c.s.cfg
	cfg.mu.RLock()
	defer cfg.mu.RUnlock()
	if len(cfg.Order) == 0 {
		say(T("  （没有任何账户：匿名全权；执行 adduser 创建管理员）\n",
			"  (no accounts: anonymous has full access; run adduser to create one)\n"))
		return
	}
	if isEN() {
		sayf("  %-16s %-8s %-14s %s\n", "user", "role", "password", "default rule")
	} else {
		sayf("  %-16s %-8s %-10s %s\n", "用户名", "角色", "密码", "默认权限")
	}
	var paths [][3]string
	for _, name := range cfg.Order {
		a := cfg.Accounts[name]
		if a == nil {
			continue
		}
		pwd := T("（空=免密）", "(empty)")
		if a.Password != "" {
			pwd = "********"
		}
		def := strings.Join(a.Rules["default"], "|")
		if def == "" {
			def = T("（未设置）", "(unset)")
		}
		role := a.Role
		if role == "" {
			role = RoleUser
		}
		sayf("  %-16s %-8s %-10s %s\n", a.Name, role, pwd, def)
		// 逐个路径的规则单列出来，否则"以为限制了、其实没写对"看不出来
		for _, rk := range []string{"none", "r", "w", "d"} {
			for _, p := range a.Rules[rk] {
				paths = append(paths, [3]string{a.Name, rk, p})
			}
		}
	}
	if len(paths) > 0 {
		say(T("  ---- 路径规则（最长前缀优先）----\n", "  ---- per-path rules (longest prefix wins) ----\n"))
		for _, x := range paths {
			sayf("  %-16s %-6s %s\n", x[0], x[1], x[2])
		}
	}
}

// cmdAddUser 新增用户；first 为首次引导时的精简流程
func (c *console) cmdAddUser(first bool) {
	name := ask(c.r, "  用户名", "admin")
	if name == "" {
		say(T("  用户名不能为空", "  user name cannot be empty"))
		return
	}
	if c.user(name) != nil {
		sayf(T("  用户 %s 已存在，请用 passwd 改密码\n", "  user %s already exists, use passwd to change its password\n"), name)
		return
	}
	pwd, ok := askPassword(c.r, T("  密码（留空表示免密登录）: ", "  password (empty = no password): "))
	if !ok {
		return
	}

	rule := "d"
	if !first {
		say(T("  权限可选: none=无权限  r=只读  w=可写  d=可删除  rw / rwd 组合\n",
			"  rule: none / r / w / d, or combine as rw / rwd\n"))
		rule = ask(c.r, "  默认权限", "d")
		// 写错就取消创建：原来回落成 d 等于"填错反而给了最高权限"
		if !validRule(rule) {
			sayf(T("  权限写法不合法: %q，已取消创建（可用 userset %s d 之后补）\n",
				"  invalid rule: %q, cancelled (you can set it later with userset %s d)\n"), rule, name)
			return
		}
		rule = normalizeRule(rule)
	}

	role := RoleUser
	if first || strings.EqualFold(name, "admin") {
		role = RoleAdmin
	}
	c.s.cfg.mu.Lock()
	c.s.cfg.Accounts[name] = &Account{Name: name, Password: hashPassword(pwd), Role: role, Rules: map[string][]string{"default": {rule}}}
	c.s.cfg.Order = append(c.s.cfg.Order, name)
	c.s.cfg.mu.Unlock()

	sayf(T("  ✓ 已创建用户 %s（权限 %s，角色 %s）\n", "  ✓ created user %s (rule %s, role %s)\n"), name, rule, role)
	if pwd == "" {
		say(T("  注意：该用户密码为空，任何人都能用这个名字直接登录\n", "  note: empty password, anyone can log in with this name\n"))
	}
	c.cmdSave()
}

func validRule(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return false
	}
	if s == "none" || s == "n" {
		return true
	}
	for _, ch := range s {
		if !strings.ContainsRune("rwd", ch) {
			return false
		}
	}
	return true
}

// normalizeRule 把简写统一成 ini 里认的名字，"n" 不归一化会写成 rule.n 而永不生效
func normalizeRule(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "n" {
		return "none"
	}
	return s
}

// pickUser 命令带了用户名就直接用，否则先列账户再问
func (c *console) pickUser(f []string, prompt string) string {
	if len(f) >= 2 {
		return f[1]
	}
	c.cmdUsers()
	return ask(c.r, prompt, "")
}

func (c *console) cmdPasswd(f []string) {
	name := c.pickUser(f, T("  要改密码的用户名", "  user name"))
	a := c.user(name)
	if a == nil {
		sayf(T("  用户 %s 不存在\n", "  user %s does not exist\n"), name)
		return
	}
	pwd, ok := askPassword(c.r, T("  新密码（留空表示改为免密）: ", "  new password (empty = passwordless): "))
	if !ok {
		say(T("  已取消", "  cancelled"))
		return
	}
	c.s.cfg.mu.Lock()
	a.Password = hashPassword(pwd)
	a.Ver++ // 旧会话（已下发的 JWT）立即失效
	defRule := strings.Join(a.Rules["default"], "|")
	c.s.cfg.mu.Unlock()
	if pwd == "" {
		sayf(T("  ✓ 用户 %s 已改为免密登录\n", "  ✓ user %s is now passwordless\n"), name)
		if !strings.EqualFold(name, "guest") {
			sayf(T("  [警告] %s 现在任何人输入用户名即可登录（权限 %s），别给它写/删权限\n",
				"  [warn] anyone can now log in as %s (rule %s); avoid granting write/delete\n"), name, defRule)
		}
	} else {
		sayf(T("  ✓ 用户 %s 密码已更新（旧会话已失效）\n", "  ✓ password updated for %s (old sessions revoked)\n"), name)
	}
	c.cmdSave()
}

func (c *console) cmdDelUser(f []string) {
	name := c.pickUser(f, T("  要删除的用户名", "  user name"))
	cfg := c.s.cfg
	cfg.mu.RLock()
	acc, ok := cfg.lookupAccountLocked(name)
	cfg.mu.RUnlock()
	if !ok || acc == nil {
		sayf(T("  用户 %s 不存在\n", "  user %s does not exist\n"), name)
		return
	}
	// 管理员是能改配置的角色，误删代价大：多问一句
	if acc.IsAdmin() && !strings.EqualFold(name, "guest") {
		if !askYes(c.r, T("  "+name+" 是管理员，确认删除？", "  "+name+" is an admin, delete it?"), false) {
			say(T("  已取消", "  cancelled"))
			return
		}
	}
	cfg.mu.Lock()
	realName, realKey := acc.Name, name
	for k := range cfg.Accounts {
		if strings.EqualFold(k, name) {
			realKey = k
			break
		}
	}
	delete(cfg.Accounts, realKey)
	for i, n := range cfg.Order {
		if n == name || strings.EqualFold(n, name) {
			cfg.Order = append(cfg.Order[:i], cfg.Order[i+1:]...)
			break
		}
	}
	cfg.mu.Unlock()
	sayf(T("  ✓ 已删除用户 %s\n", "  ✓ deleted user %s\n"), realName)
	c.cmdSave()
}

// cmdUserSet 修改已有账户的权限：默认权限，或某个路径上的单独规则
func (c *console) cmdUserSet(f []string) {
	cfg := c.s.cfg
	if len(f) < 2 {
		c.cmdUsers()
		sayraw(T(`
  用法:
    userset <用户> <权限>            修改默认权限，如 userset bob rw
    userset <用户> <权限> <路径>     给某个目录单独设权限，如 userset bob none D:\secret
    userset <用户> unset <路径>      删除该路径上的单独规则
  权限: r=只读 w=可写 d=可删除，可组合 rw / rwd；none=无权限
`, `
  usage:
    userset <user> <rule>            change default rule, e.g. userset bob rw
    userset <user> <rule> <path>     set a per-path rule, e.g. userset bob none D:\secret
    userset <user> unset <path>      remove the per-path rule
  rule: r / w / d, combine as rw / rwd; none = no access
`))
		return
	}
	name := f[1]
	cfg.mu.RLock()
	acc, ok := cfg.lookupAccountLocked(name)
	cfg.mu.RUnlock()
	if !ok || acc == nil {
		sayf(T("  用户 %s 不存在（users 查看）\n", "  user %s does not exist (see users)\n"), name)
		return
	}

	if len(f) >= 4 && strings.EqualFold(f[2], "unset") {
		p := strings.Join(f[3:], " ")
		cfg.mu.Lock()
		n := removeRulePath(acc, p)
		cfg.mu.Unlock()
		if n == 0 {
			sayf(T("  该路径上没有单独规则: %s\n", "  no per-path rule on: %s\n"), p)
			return
		}
		sayf(T("  ✓ 已删除 %s 在 %s 上的规则\n", "  ✓ removed rule of %s on %s\n"), acc.Name, p)
		c.cmdSave()
		return
	}

	if len(f) < 3 {
		c.cmdUserSet(f[:1])
		return
	}
	rule := strings.ToLower(strings.TrimSpace(f[2]))
	if rule != "none" && !validRule(rule) {
		sayf(T("  权限写法不合法: %s（r / w / d 可组合，或 none）\n",
			"  invalid rule: %s (combine r / w / d, or none)\n"), rule)
		return
	}
	rule = normalizeRule(rule)
	if len(f) == 3 {
		cfg.mu.Lock()
		acc.Rules["default"] = []string{rule}
		cfg.mu.Unlock()
		sayf(T("  ✓ %s 的默认权限改为 %s\n", "  ✓ default rule of %s changed to %s\n"), acc.Name, rule)
		c.cmdSave()
		return
	}
	p := strings.TrimRight(strings.Join(f[3:], " "), `\/`)
	if p == "" {
		say(T("  路径不能为空", "  path cannot be empty"))
		return
	}
	if !filepath.IsAbs(p) {
		sayf(T("  ✗ 规则路径必须是绝对路径（%q 不合法），否则不会生效\n",
			"  ✗ rule path must be absolute (%q is not), otherwise it never applies\n"), p)
		return
	}
	cfg.mu.Lock()
	removeRulePath(acc, p) // 同一路径只保留一条规则，避免多键互相打架
	acc.Rules[rule] = append(acc.Rules[rule], p)
	cfg.mu.Unlock()
	sayf(T("  ✓ %s 在 %s 上的权限设为 %s\n", "  ✓ rule of %s on %s set to %s\n"), acc.Name, p, rule)
	c.cmdSave()
}

// removeRulePath 删掉某路径在所有 rule.* 下的记录，返回删除条数
func removeRulePath(acc *Account, p string) int {
	target := strings.ToLower(strings.TrimRight(p, `\/`))
	if target == "" {
		return 0
	}
	n := 0
	for k, list := range acc.Rules {
		if k == "default" {
			continue
		}
		keep := make([]string, 0, len(list))
		for _, x := range list {
			if strings.ToLower(strings.TrimRight(x, `\/`)) != target {
				keep = append(keep, x)
				continue
			}
			n++
		}
		if len(keep) == 0 {
			delete(acc.Rules, k)
		} else {
			acc.Rules[k] = keep
		}
	}
	return n
}

// cmdAnon 设置匿名（guest）访问策略
// 只改 rule.default，不动已配的路径规则和密码——原来整个重建 Account，
// 会把 userset guest ... 配好的分目录权限和 guest 密码一起冲掉
func (c *console) cmdAnon() {
	c.s.cfg.mu.RLock()
	cur := c.anonDescLocked()
	c.s.cfg.mu.RUnlock()
	sayf(T("  当前匿名访问: %s\n", "  current anonymous access: %s\n"), cur)
	say(T("  匿名访问策略：", "  anonymous access:"))
	say(T("    1) 免密全权（任何人可读写删除）", "    1) full access (anyone can read/write/delete)"))
	say(T("    2) 只读（可看可下载，不能改）", "    2) read-only"))
	say(T("    3) 禁止匿名（必须登录）", "    3) forbidden (login required)"))
	sel := ask(c.r, "  选择", "2")
	rule := "none" // 3) 及任何其他输入都按"禁止匿名"
	switch sel {
	case "1":
		rule = "rwd"
	case "2":
		rule = "r"
	case "3", "":
	default:
		say(T("  未识别，按 3) 禁止匿名处理", "  unrecognized, treating as 3) forbidden"))
	}

	c.s.cfg.mu.Lock()
	// 复用已有的 guest 段（含大小写变体），没有才新建
	key := "guest"
	var acc *Account
	for k := range c.s.cfg.Accounts {
		if strings.EqualFold(k, "guest") {
			key, acc = k, c.s.cfg.Accounts[k]
			break
		}
	}
	if acc == nil {
		acc = &Account{Name: "guest", Rules: map[string][]string{}}
		c.s.cfg.Accounts[key] = acc
		c.s.cfg.Order = append(c.s.cfg.Order, key)
	}
	if acc.Rules == nil {
		acc.Rules = map[string][]string{}
	}
	kept := 0
	for k := range acc.Rules {
		if k != "default" {
			kept++
		}
	}
	acc.Rules["default"] = []string{rule}
	c.s.cfg.mu.Unlock()

	switch rule {
	case "rwd":
		say(T("  ✓ 匿名访问：免密全权", "  ✓ anonymous: full access"))
	case "r":
		say(T("  ✓ 匿名访问：只读", "  ✓ anonymous: read-only"))
	default:
		say(T("  ✓ 已禁止匿名访问（未登录只能看到登录框，所有接口 403）",
			"  ✓ anonymous access forbidden (login required, APIs return 403)"))
	}
	if kept > 0 {
		sayf(T("  已保留原有的 %d 组路径规则（users 可查看）\n", "  kept %d existing per-path rules (see users)\n"), kept)
	}
	c.cmdSave()
}

// printConf 打印全部配置项；byLabel=true 时显示中文名（show），否则显示键名（set）
func (c *console) printConf(byLabel bool) {
	cfg := c.s.cfg
	cfg.mu.RLock()
	defer cfg.mu.RUnlock()
	for _, spec := range confKeySpecs {
		v := spec.get(cfg)
		if v == "" {
			v = T("（未设置）", "(not set)")
		}
		name := spec.Key
		if byLabel {
			name = spec.Label
		}
		sayf("  %s%s\n", padRight(name, 16), v)
	}
}

func (c *console) cmdShow() {
	say(T("  ---- 全局 ----\n", "  ---- global ----\n"))
	c.printConf(true)
	sayf("  %s: %s\n", padRight(T("配置文件", "config file"), 16), c.s.cfg.confPath())
	say(T("  ---- 账户 ----\n", "  ---- accounts ----\n"))
	c.cmdUsers()
}

func (c *console) cmdSet(f []string) {
	cfg := c.s.cfg
	if len(f) < 2 {
		say(T("  当前配置（set <键> <值> 修改，set <键> 看单项说明）:",
			"  current config (set <key> <value> to change, set <key> for details):"))
		c.printConf(false)
		say(T("  说明见 help", "  see help"))
		return
	}

	key := strings.ToLower(f[1])
	if len(f) == 2 {
		if spec := findConfKey(key); spec != nil {
			c.showKey(spec)
		} else {
			sayf(T("  不支持的配置项: %s（set 不带参数可列出全部，help 有说明）\n",
				"  unknown config key: %s (run set to list all, see help)\n"), key)
		}
		return
	}
	val := strings.Join(f[2:], " ")
	if findConfKey(key) == nil {
		sayf(T("  不支持的配置项: %s（set 不带参数可列出全部，help 有说明）\n",
			"  unknown config key: %s (run set to list all, see help)\n"), key)
		return
	}
	restart, err := cfg.confSet(key, val) // 允许 `set html.notice` 这种想清空的写法
	if err != nil {
		sayf("  ✗ %s: %v\n", key, err)
		return
	}
	c.applySideEffects(key)
	if key == "port" && c.running {
		restart = true
	}
	if restart && key == "port" && !c.running {
		sayf(T("  ✓ %s = %s（执行 start 启动）\n", "  ✓ %s = %s (run start)\n"), key, val)
	} else if restart {
		sayf(T("  ✓ %s = %s（需 restart 生效）\n", "  ✓ %s = %s (needs restart)\n"), key, val)
	} else {
		sayf("  ✓ %s = %s\n", key, val)
	}
	c.cmdSave()
}

// applySideEffects 把只存在 Config 里的值同步到运行时状态
func (c *console) applySideEffects(key string) {
	switch key {
	case "path":
		c.s.cfg.mu.RLock()
		roots := append([]string(nil), c.s.cfg.RootPaths...)
		c.s.cfg.mu.RUnlock()
		c.s.Roots = roots
	case "expose.ini":
		c.s.setAllowINI(c.s.cfg.ExposeINI)
	}
}

func (c *console) cmdSave() {
	p := c.s.cfg.confPath()
	if err := c.s.persistConfig(); err != nil {
		sayf(T("  ✗ 保存失败: %v\n", "  ✗ save failed: %v\n"), err)
		return
	}
	sayf(T("  ✓ 已保存到 %s\n", "  ✓ saved to %s\n"), p)
}

// confPath 返回应写入的 ini 路径
func (cfg *Config) confPath() string {
	if cfg.ConfFile != "" {
		return cfg.ConfFile
	}
	return defaultConfigPath()
}

// Save 把当前配置完整写回 ini（覆盖写，带注释）
// 全局项从 confKeySpecs 统一生成，避免"控制台能改、保存时被丢掉"
func (cfg *Config) Save(path string) error {
	cfg.mu.RLock()
	defer cfg.mu.RUnlock()

	var b strings.Builder
	b.WriteString("# mini-file 配置文件（由管理控制台生成，可手工编辑）\n")
	b.WriteString("# 权限说明: r=读 w=写 d=删除，可组合为 rw / rwd；rule.default 为默认权限\n")
	b.WriteString("# 全部配置项可用控制台 show / set 查看修改，help 有逐项说明\n\n")
	for _, spec := range confKeySpecs {
		v := spec.get(cfg)
		// 文本/列表为空时不写，保持 ini 干净；布尔与数值一定写，避免默认值漂移
		if v == "" && (spec.Kind == kText || spec.Kind == kList) {
			continue
		}
		fmt.Fprintf(&b, "%s=%s\n", spec.Key, v)
	}
	if cfg.ShareSecret != "" {
		fmt.Fprintf(&b, "share.secret=%s\n", cfg.ShareSecret)
	}
	for _, name := range cfg.Order {
		a := cfg.Accounts[name]
		if a == nil {
			continue
		}
		fmt.Fprintf(&b, "\n[%s]\npassword=%s\n", a.Name, a.Password)
		role := a.Role
		if role == "" {
			role = RoleUser
		}
		fmt.Fprintf(&b, "role=%s\n", role)
		for _, d := range a.Manage {
			fmt.Fprintf(&b, "manage=%s\n", d)
		}
		for _, rt := range a.Roots {
			fmt.Fprintf(&b, "root=%s\n", rt)
		}
		for _, rk := range []string{"default", "none", "r", "w", "d"} {
			if v, ok := a.Rules[rk]; ok && len(v) > 0 {
				fmt.Fprintf(&b, "rule.%s=%s\n", rk, strings.Join(v, "|"))
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// 先写临时文件再 rename：写到一半中断不会把原配置截断
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
