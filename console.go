package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// ---------------- 终端能力 ----------------

// interactiveStdin 判断标准输入是否连着真实控制台（而非管道/重定向）
func interactiveStdin() bool {
	k := syscall.NewLazyDLL("kernel32.dll")
	p := k.NewProc("GetFileType")
	h, err := syscall.GetStdHandle(syscall.STD_INPUT_HANDLE)
	if err != nil {
		return false
	}
	r, _, _ := p.Call(uintptr(h))
	return r == 2 // FILE_TYPE_CHAR
}

// readPassword 关闭回显读取一行；终端不支持时退化为普通读取
func readPassword(r *bufio.Reader, prompt string) string {
	fmt.Print(prompt)
	k := syscall.NewLazyDLL("kernel32.dll")
	getMode := k.NewProc("GetConsoleMode")
	setMode := k.NewProc("SetConsoleMode")
	h, _ := syscall.GetStdHandle(syscall.STD_INPUT_HANDLE)
	var mode uint32
	const enableEcho = 0x0004
	okMode := false
	if r1, _, _ := getMode.Call(uintptr(h), uintptr(unsafe.Pointer(&mode))); r1 != 0 {
		okMode = true
		setMode.Call(uintptr(h), uintptr(mode&^enableEcho))
	}
	line, _ := r.ReadString('\n')
	if okMode {
		setMode.Call(uintptr(h), uintptr(mode))
		fmt.Println()
	}
	return strings.TrimSpace(line)
}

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
			var p int
			fmt.Sscanf(f[1], "%d", &p)
			if p <= 0 || p > 65535 {
				fmt.Println("  端口不合法")
				continue
			}
			s.cfg.Port = p
			fmt.Printf("  端口已改为 %d，执行 restart 生效\n", p)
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
  users                 列出所有账户及权限
  adduser               新增用户（交互输入名字/密码/权限）
  passwd [用户名]       修改密码；不带参数时改当前指定用户的密码
  deluser <用户名>      删除用户
  anon                  设置匿名访问：免密全权 / 只读 / 禁止
  show                  查看当前完整配置
  set <键> <值>         修改配置项，如 set html.title 我的网盘
  port <端口>           修改监听端口（restart 生效）
  restart               重启 HTTP 监听
  save                  把当前配置写回 ini 文件
  quit                  停止服务并退出
`)
}

func (c *console) cmdUsers() {
	c.s.cfg.mu.RLock()
	defer c.s.cfg.mu.RUnlock()
	if len(c.s.cfg.Order) == 0 {
		fmt.Println("  （没有任何账户，匿名用户拥有全部权限）")
		return
	}
	fmt.Printf("  %-16s %-10s %s\n", "用户名", "密码", "默认权限")
	for _, name := range c.s.cfg.Order {
		a := c.s.cfg.Accounts[name]
		if a == nil {
			continue
		}
		pwd := "（空=免密）"
		if a.Password != "" {
			pwd = "********"
		}
		fmt.Printf("  %-16s %-10s %s\n", a.Name, pwd, strings.Join(a.Rules["default"], "|"))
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
		fmt.Println("  权限可选: r=只读  w=可写  d=可删除  rw / rwd 组合")
		rule = ask(c.r, "  默认权限", "d")
		if !validRule(rule) {
			fmt.Println("  权限写法不合法，已按 d 处理")
			rule = "d"
		}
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
	for _, ch := range s {
		if !strings.ContainsRune("rwd", ch) {
			return false
		}
	}
	return true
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
	c.s.cfg.mu.Unlock()
	if pwd == "" {
		fmt.Printf("  ✓ 用户 %s 已改为免密登录\n", name)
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

// cmdAnon 设置匿名（guest）访问策略
func (c *console) cmdAnon() {
	fmt.Println("  匿名访问策略：")
	fmt.Println("    1) 免密全权（任何人可读写删除）")
	fmt.Println("    2) 只读（可看可下载，不能改）")
	fmt.Println("    3) 禁止匿名（必须登录）")
	sel := ask(c.r, "  选择", "2")
	c.s.cfg.mu.Lock()
	switch sel {
	case "1":
		c.s.cfg.Accounts["guest"] = &Account{Name: "guest", Password: "", Rules: map[string][]string{"default": {"rwd"}}}
		if !contains(c.s.cfg.Order, "guest") {
			c.s.cfg.Order = append(c.s.cfg.Order, "guest")
		}
		fmt.Println("  ✓ 匿名访问：免密全权")
	case "2":
		c.s.cfg.Accounts["guest"] = &Account{Name: "guest", Password: "", Rules: map[string][]string{"default": {"r"}}}
		if !contains(c.s.cfg.Order, "guest") {
			c.s.cfg.Order = append(c.s.cfg.Order, "guest")
		}
		fmt.Println("  ✓ 匿名访问：只读")
	default:
		// 保留 guest 账户但把权限置为 none：这样匿名访问会被判定为无权限，
		// 而不是"没有 guest 段 = 匿名全权"的原版兜底行为
		c.s.cfg.Accounts["guest"] = &Account{Name: "guest", Password: "", Rules: map[string][]string{"default": {"none"}}}
		if !contains(c.s.cfg.Order, "guest") {
			c.s.cfg.Order = append(c.s.cfg.Order, "guest")
		}
		fmt.Println("  ✓ 已禁止匿名访问（未登录只能看到登录框，所有接口 403）")
	}
	c.s.cfg.mu.Unlock()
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
	fmt.Printf("  监听端口    : %d\n", cfg.Port)
	fmt.Printf("  共享目录    : %s\n", strings.Join(cfg.RootPaths, " | "))
	fmt.Printf("  页面标题    : %s\n", cfg.HTMLTitle)
	fmt.Printf("  上传上限    : %d MB\n", cfg.MaxUpload)
	fmt.Printf("  隐藏规则    : %s\n", strings.Join(cfg.Hidden, "|"))
	fmt.Printf("  会话超时    : %d 分钟\n", cfg.SessionTimeout)
	fmt.Printf("  配置文件    : %s\n", cfg.confPath())
	fmt.Println("  ---- 账户 ----")
	c.cmdUsers()
}

func (c *console) cmdSet(f []string) {
	if len(f) < 2 {
		fmt.Println("  用法: set <键> <值>")
		fmt.Println("  可改: path | html.title | html.notice | max.upload | hidden | session.timeout | log")
		return
	}
	key := strings.ToLower(f[1])
	val := strings.Join(f[2:], " ")
	cfg := c.s.cfg
	switch key {
	case "path":
		if val == "" {
			fmt.Println("  值不能为空")
			return
		}
		paths := splitPaths(val)
		for _, p := range paths {
			if st, err := os.Stat(p); err != nil || !st.IsDir() {
				fmt.Printf("  目录不存在: %s\n", p)
				return
			}
		}
		cfg.RootPaths = paths
		c.s.Roots = paths
	case "html.title":
		cfg.HTMLTitle = val
	case "html.notice":
		cfg.HTMLNotice = val
	case "max.upload":
		var n int
		fmt.Sscanf(val, "%d", &n)
		if n < 0 {
			fmt.Println("  不能为负")
			return
		}
		cfg.MaxUpload = n
	case "hidden":
		cfg.Hidden = splitList(val)
	case "session.timeout":
		var n int
		fmt.Sscanf(val, "%d", &n)
		if n <= 0 {
			n = 30
		}
		cfg.SessionTimeout = n
	case "log":
		cfg.LogDir = val
	default:
		fmt.Printf("  不支持的键: %s\n", key)
		return
	}
	fmt.Printf("  ✓ %s = %s（部分项需 restart 生效）\n", key, val)
	c.cmdSave()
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
func (cfg *Config) Save(path string) error {
	cfg.mu.RLock()
	defer cfg.mu.RUnlock()

	var b strings.Builder
	b.WriteString("# mini-file 配置文件（由管理控制台生成，可手工编辑）\n")
	b.WriteString("# 权限说明: r=读 w=写 d=删除，可组合为 rw / rwd；rule.default 为默认权限\n\n")
	fmt.Fprintf(&b, "port=%d\n", cfg.Port)
	fmt.Fprintf(&b, "path=%s\n", strings.Join(cfg.RootPaths, "|"))
	if cfg.LogDir != "" {
		fmt.Fprintf(&b, "log=%s\n", cfg.LogDir)
	}
	fmt.Fprintf(&b, "html.title=%s\n", cfg.HTMLTitle)
	if cfg.HTMLNotice != "" {
		fmt.Fprintf(&b, "html.notice=%s\n", cfg.HTMLNotice)
	}
	if len(cfg.Hidden) > 0 {
		fmt.Fprintf(&b, "hidden=%s\n", strings.Join(cfg.Hidden, "|"))
	}
	fmt.Fprintf(&b, "max.upload=%d\n", cfg.MaxUpload)
	fmt.Fprintf(&b, "session.timeout=%d\n", cfg.SessionTimeout)
	if cfg.SSLCert != "" {
		fmt.Fprintf(&b, "ssl.cert=%s\n", cfg.SSLCert)
	}
	if cfg.SSLKey != "" {
		fmt.Fprintf(&b, "ssl.key=%s\n", cfg.SSLKey)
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


