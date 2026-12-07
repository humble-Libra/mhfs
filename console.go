package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 终端相关的平台实现见 console_windows.go / console_other.go

// ---------------- 交互控制台 ----------------

type console struct {
	s    *Server
	r    *bufio.Reader
	stop func()
}

func ask(r *bufio.Reader, prompt, def string) string {
	if def != "" {
		fmt.Printf("%s [%s]: ", prompt, def)
	} else {
		fmt.Printf("%s: ", prompt)
	}
	line, _ := r.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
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
		v := strings.ToLower(ask(r, prompt+" ("+d+")", ""))
		switch v {
		case "":
			return def
		case "y", "yes", "是":
			return true
		case "n", "no", "否":
			return false
		}
		fmt.Println("  请输入 y 或 n")
	}
}

// runConsole 常驻交互控制台：服务在后台跑，这里随时改配置
func runConsole(s *Server, stop func()) {
	c := &console{s: s, r: bufio.NewReader(os.Stdin), stop: stop}
	fmt.Println("------------------------------------------------------------------")
	fmt.Println("  已进入管理控制台，服务正在后台运行。输入 help 查看命令，quit 停止服务。")
	fmt.Println("------------------------------------------------------------------")

	if len(s.cfg.Accounts) == 0 {
		fmt.Println()
		fmt.Println("  [提示] 当前没有任何账户，任何人都能匿名读写删除。")
		if askYes(c.r, "  现在就创建管理员账户吗？", true) {
			c.cmdAddUser(true)
		}
	}

	for {
		fmt.Print("\nmini-file> ")
		line, err := c.r.ReadString('\n')
		if err != nil {
			fmt.Println()
			return
		}
		f := strings.Fields(strings.TrimSpace(line))
		if len(f) == 0 {
			continue
		}
		switch strings.ToLower(f[0]) {
		case "help", "h", "?":
			c.help()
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
			if len(f) < 2 {
				fmt.Println("  用法: port 8080")
				continue
			}
			if _, err := s.cfg.confSet("port", f[1]); err != nil {
				fmt.Printf("  ✗ 端口不合法: %v\n", err)
				continue
			}
			c.applySideEffects("port")
			fmt.Printf("  端口已改为 %d，执行 restart 生效\n", s.cfg.Port)
		case "restart":
			if err := s.restart(); err != nil {
				fmt.Printf("  重启失败: %v\n", err)
			} else {
				fmt.Printf("  已重启，监听端口 %d\n", s.cfg.Port)
			}
		case "quit", "exit", "q":
			fmt.Println("  正在停止服务并退出...")
			c.stop()
			return
		default:
			fmt.Printf("  未知命令: %s（输入 help 查看）\n", f[0])
		}
	}
}

func (c *console) help() {
	fmt.Print(`
  ── 命令 ──
  users                 列出所有账户及权限
  adduser               新增用户（交互输入名字/密码/权限）
  userset               修改已有用户的权限（默认 / 按路径）
  passwd [用户名]       修改密码；不带参数时先列账户再询问
  deluser <用户名>      删除用户
  anon                  设置匿名访问：免密全权 / 只读 / 禁止
  show                  查看当前完整配置（全局项 + 账户）
  set                   不带参数时列出所有配置项及当前值
  set <键> <值>         修改配置项，如 set html.title 我的网盘
  save                  把当前配置写回 ini 文件
  port <端口>           修改监听端口（restart 生效）
  restart               重启 HTTP 监听
  quit                  停止服务并退出

  ── 配置项 ──
`)
	for _, spec := range confKeySpecs {
		tail := spec.Usage
		if spec.Restart {
			tail += "（需 restart）"
		}
		fmt.Printf("  %s%s\n", padRight(spec.Key, 16), tail)
	}
	fmt.Print(`
  ── 权限位 ──
  r=只读  w=可写  d=可删除，可组合 rw / rwd；none=无权限
`)

}

func (c *console) cmdUsers() {
	c.s.cfg.mu.RLock()
	defer c.s.cfg.mu.RUnlock()
	if len(c.s.cfg.Order) == 0 {
		fmt.Println("  （没有任何账户：匿名用户只读；未配置任何账户时为全权，见权限模型）")
		return
	}
	fmt.Printf("  %-16s %-10s %s\n", "用户名", "密码", "默认权限")
	var paths [][3]string
	for _, name := range c.s.cfg.Order {
		a := c.s.cfg.Accounts[name]
		if a == nil {
			continue
		}
		pwd := "（空=免密）"
		if a.Password != "" {
			pwd = "********"
		}
		def := strings.Join(a.Rules["default"], "|")
		if def == "" {
			def = "（未设置）"
		}
		fmt.Printf("  %-16s %-10s %s\n", a.Name, pwd, def)
		// 逐个路径的规则单列出来，否则"以为限制了、其实没写对"看不出来
		for _, rk := range []string{"none", "r", "w", "d"} {
			for _, p := range a.Rules[rk] {
				paths = append(paths, [3]string{a.Name, rk, p})
			}
		}
	}
	if len(paths) > 0 {
		fmt.Println("  ---- 路径规则（最长前缀优先）----")
		for _, x := range paths {
			fmt.Printf("  %-16s %-6s %s\n", x[0], x[1], x[2])
		}
	}
}

// cmdAddUser 新增用户；first 为首次引导时的精简流程
func (c *console) cmdAddUser(first bool) {
	name := ask(c.r, "  用户名", "admin")
	if name == "" {
		fmt.Println("  用户名不能为空")
		return
	}
	c.s.cfg.mu.RLock()
	_, exists := c.s.cfg.Accounts[name]
	c.s.cfg.mu.RUnlock()
	if exists {
		fmt.Printf("  用户 %s 已存在，请用 passwd 改密码\n", name)
		return
	}
	var pwd string
	for {
		pwd = readPassword(c.r, "  密码（留空表示免密登录）: ")
		if pwd == "" {
			break
		}
		if len(pwd) < 4 {
			fmt.Println("  密码太短，至少 4 位")
			continue
		}
		again := readPassword(c.r, "  再输一次确认: ")
		if again != pwd {
			fmt.Println("  两次输入不一致，请重来")
			continue
		}
		break
	}

	rule := "d"
	if !first {
		fmt.Println("  权限可选: none=无权限  r=只读  w=可写  d=可删除  rw / rwd 组合")
		rule = ask(c.r, "  默认权限", "d")
		// 写错就取消创建：原来回落成 d 等于"填错反而给了最高权限"
		if !validRule(rule) {
			fmt.Printf("  权限写法不合法: %q，已取消创建（可用 userset %s d 之后补）\n", rule, name)
			return
		}
		rule = normalizeRule(rule)
	}

	c.s.cfg.mu.Lock()
	c.s.cfg.Accounts[name] = &Account{Name: name, Password: pwd, Rules: map[string][]string{"default": {rule}}}
	c.s.cfg.Order = append(c.s.cfg.Order, name)
	c.s.cfg.mu.Unlock()

	fmt.Printf("  ✓ 已创建用户 %s（权限 %s）\n", name, rule)
	if pwd == "" {
		fmt.Println("  注意：该用户密码为空，任何人都能用这个名字直接登录")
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

func (c *console) cmdPasswd(f []string) {
	var name string
	if len(f) >= 2 {
		name = f[1]
	} else {
		c.cmdUsers()
		name = ask(c.r, "  要改密码的用户名", "")
	}
	c.s.cfg.mu.RLock()
	a := c.s.cfg.Accounts[name]
	c.s.cfg.mu.RUnlock()
	if a == nil {
		fmt.Printf("  用户 %s 不存在\n", name)
		return
	}
	pwd := readPassword(c.r, "  新密码（留空表示改为免密）: ")
	if pwd != "" {
		if len(pwd) < 4 {
			fmt.Println("  密码太短，至少 4 位，已取消")
			return
		}
		again := readPassword(c.r, "  再输一次确认: ")
		if again != pwd {
			fmt.Println("  两次输入不一致，已取消")
			return
		}
	}
	c.s.cfg.mu.Lock()
	a.Password = pwd
	a.Ver++ // 旧会话（已下发的 JWT）立即失效
	defRule := strings.Join(a.Rules["default"], "|")
	c.s.cfg.mu.Unlock()
	if pwd == "" {
		fmt.Printf("  ✓ 用户 %s 已改为免密登录\n", name)
		if !strings.EqualFold(name, "guest") {
			fmt.Printf("  [警告] %s 现在任何人输入用户名即可登录（权限 %s），别给它写/删权限\n", name, defRule)
		}
	} else {
		fmt.Printf("  ✓ 用户 %s 密码已更新\n", name)
	}
	c.cmdSave()
}

func (c *console) cmdDelUser(f []string) {
	var name string
	if len(f) >= 2 {
		name = f[1]
	} else {
		c.cmdUsers()
		name = ask(c.r, "  要删除的用户名", "")
	}
	c.s.cfg.mu.Lock()
	if _, ok := c.s.cfg.Accounts[name]; !ok {
		c.s.cfg.mu.Unlock()
		fmt.Printf("  用户 %s 不存在\n", name)
		return
	}
	delete(c.s.cfg.Accounts, name)
	for i, n := range c.s.cfg.Order {
		if n == name {
			c.s.cfg.Order = append(c.s.cfg.Order[:i], c.s.cfg.Order[i+1:]...)
			break
		}
	}
	c.s.cfg.mu.Unlock()
	fmt.Printf("  ✓ 已删除用户 %s\n", name)
	c.cmdSave()
}

// cmdUserSet 修改已有账户的权限：默认权限，或某个路径上的单独规则
func (c *console) cmdUserSet(f []string) {
	cfg := c.s.cfg
	if len(f) < 2 {
		c.cmdUsers()
		fmt.Print(`
  用法:
    userset <用户> <权限>            修改默认权限，如 userset bob rw
    userset <用户> <权限> <路径>     给某个目录单独设权限，如 userset bob none D:\secret
    userset <用户> unset <路径>      删除该路径上的单独规则
  权限: r=只读 w=可写 d=可删除，可组合 rw / rwd；none=无权限
`)
		return
	}
	name := f[1]
	cfg.mu.RLock()
	acc, ok := cfg.lookupAccountLocked(name)
	cfg.mu.RUnlock()
	if !ok || acc == nil {
		fmt.Printf("  用户 %s 不存在（users 查看）\n", name)
		return
	}

	if len(f) >= 4 && strings.EqualFold(f[2], "unset") {
		p := strings.Join(f[3:], " ")
		cfg.mu.Lock()
		n := removeRulePath(acc, p)
		cfg.mu.Unlock()
		if n == 0 {
			fmt.Printf("  该路径上没有单独规则: %s\n", p)
			return
		}
		fmt.Printf("  ✓ 已删除 %s 在 %s 上的规则\n", acc.Name, p)
		c.cmdSave()
		return
	}

	if len(f) < 3 {
		c.cmdUserSet(nil)
		return
	}
	rule := strings.ToLower(strings.TrimSpace(f[2]))
	if rule != "none" && !validRule(rule) {
		fmt.Printf("  权限写法不合法: %s（r / w / d 可组合，或 none）\n", rule)
		return
	}
	rule = normalizeRule(rule)
	if len(f) == 3 {
		cfg.mu.Lock()
		acc.Rules["default"] = []string{rule}
		cfg.mu.Unlock()
		fmt.Printf("  ✓ %s 的默认权限改为 %s\n", acc.Name, rule)
		c.cmdSave()
		return
	}
	p := strings.TrimRight(strings.Join(f[3:], " "), `\/`)
	if p == "" {
		fmt.Println("  路径不能为空")
		return
	}
	if !filepath.IsAbs(p) {
		fmt.Printf("  ✗ 规则路径必须是绝对路径（%q 不合法），否则不会生效\n", p)
		return
	}
	cfg.mu.Lock()
	removeRulePath(acc, p) // 同一路径只保留一条规则，避免多键互相打架
	acc.Rules[rule] = append(acc.Rules[rule], p)
	cfg.mu.Unlock()
	fmt.Printf("  ✓ %s 在 %s 上的权限设为 %s\n", acc.Name, p, rule)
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
			if strings.ToLower(strings.TrimRight(x, `\/`)) == target {
				n++
				continue
			}
			keep = append(keep, x)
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
	fmt.Println("  匿名访问策略：")
	fmt.Println("    1) 免密全权（任何人可读写删除）")
	fmt.Println("    2) 只读（可看可下载，不能改）")
	fmt.Println("    3) 禁止匿名（必须登录）")
	sel := ask(c.r, "  选择", "2")
	rule := "none" // 3) 及任何其他输入都按"禁止匿名"
	switch sel {
	case "1":
		rule = "rwd"
	case "2":
		rule = "r"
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
		fmt.Println("  ✓ 匿名访问：免密全权")
	case "r":
		fmt.Println("  ✓ 匿名访问：只读")
	default:
		fmt.Println("  ✓ 已禁止匿名访问（未登录只能看到登录框，所有接口 403）")
	}
	if kept > 0 {
		fmt.Printf("  已保留原有的 %d 组路径规则（users 可查看）\n", kept)
	}
	c.cmdSave()
}

func contains(a []string, v string) bool {
	for _, x := range a {
		if x == v {
			return true
		}
	}
	return false
}

func (c *console) cmdShow() {
	cfg := c.s.cfg
	fmt.Println("  ---- 全局 ----")
	cfg.mu.RLock()
	for _, spec := range confKeySpecs {
		v := spec.get(cfg)
		if v == "" {
			v = "（未设置）"
		}
		fmt.Printf("  %s: %s\n", padRight(spec.Label, 16), v)
	}
	fmt.Printf("  %s: %s\n", padRight("配置文件", 16), cfg.confPath())
	cfg.mu.RUnlock()
	fmt.Println("  ---- 账户 ----")
	c.cmdUsers()
}

func (c *console) cmdSet(f []string) {
	cfg := c.s.cfg
	if len(f) < 2 {
		fmt.Println("  当前配置（set <键> <值> 修改）:")
		cfg.mu.RLock()
		for _, spec := range confKeySpecs {
			v := spec.get(cfg)
			if v == "" {
				v = "（未设置）"
			}
			fmt.Printf("  %s%s\n", padRight(spec.Key, 16), v)
		}
		cfg.mu.RUnlock()
		fmt.Println("  说明见 help")
		return
	}

	key := strings.ToLower(f[1])
	val := strings.Join(f[2:], " ")
	if findConfKey(key) == nil {
		fmt.Printf("  不支持的配置项: %s（set 不带参数可列出全部，help 有说明）\n", key)
		return
	}
	// 允许 `set html.notice` 这种想清空的写法
	restart, err := cfg.confSet(key, val)
	if err != nil {
		fmt.Printf("  ✗ %s: %v\n", key, err)
		return
	}
	c.applySideEffects(key)
	if restart {
		fmt.Printf("  ✓ %s = %s（需 restart 生效）\n", key, val)
	} else {
		fmt.Printf("  ✓ %s = %s\n", key, val)
	}
	c.cmdSave()
}

// applySideEffects 把只存在 Config 里的值同步到运行时状态
func (c *console) applySideEffects(key string) {
	switch key {
	case "path":
		c.s.Roots = c.s.cfg.RootPaths
	case "expose.ini":
		c.s.allowINI = c.s.cfg.ExposeINI
	}
}

func (c *console) cmdSave() {
	p := c.s.cfg.confPath()
	if err := c.s.cfg.Save(p); err != nil {
		fmt.Printf("  ✗ 保存失败: %v\n", err)
		return
	}
	fmt.Printf("  ✓ 已保存到 %s\n", p)
}

// confPath 返回应写入的 ini 路径
func (cfg *Config) confPath() string {
	if cfg.ConfFile != "" {
		return cfg.ConfFile
	}
	wd, err := os.Getwd()
	if err != nil {
		return "mini-file.ini"
	}
	return filepath.Join(wd, "mini-file.ini")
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
	for _, name := range cfg.Order {
		a := cfg.Accounts[name]
		if a == nil {
			continue
		}
		fmt.Fprintf(&b, "\n[%s]\n", a.Name)
		fmt.Fprintf(&b, "password=%s\n", a.Password)
		for _, rk := range []string{"default", "none", "r", "w", "d"} {
			if v, ok := a.Rules[rk]; ok && len(v) > 0 {
				fmt.Fprintf(&b, "rule.%s=%s\n", rk, strings.Join(v, "|"))
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}
