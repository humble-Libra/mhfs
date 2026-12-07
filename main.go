package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed asset
var assetFS embed.FS

//go:embed web
var webFS embed.FS

// version 由构建时注入：-ldflags "-X main.version=v1.2.3"
// 本地直接 go build 时显示 dev
var version = "dev"

type Server struct {
	cfg     *Config
	Roots   []string
	logMu   sync.Mutex
	logFile *os.File
	tpl     *template.Template
	guard   *loginGuard
	handler http.Handler
	srvMu   sync.Mutex
	srv     *http.Server

	confAbs  string      // 配置文件绝对路径，永不对外暴露
	logAbs   string      // 运行日志绝对路径，永不对外暴露
	confInfo os.FileInfo // 配置文件身份，用于识别改名/短名/硬链接
	logInfo  os.FileInfo
	allowINI bool // expose.ini = true 时允许共享 .ini
}

// start 启动（或重启）HTTP 监听
func (s *Server) start() error {
	addr := fmt.Sprintf(":%d", s.cfg.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil && s.cfg.Port == 80 {
		// 80 端口无权限或被占用时退到 8080，避免默认配置直接起不来
		if ln2, err2 := net.Listen("tcp", ":8080"); err2 == nil {
			fmt.Printf("端口 80 无法监听（%v），已改用 8080\n", err)
			ln, err = ln2, nil
			s.cfg.Port = 8080
		}
	}
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 20 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	s.srvMu.Lock()
	s.srv = srv
	s.srvMu.Unlock()
	go func() {
		if s.cfg.SSLCert != "" && s.cfg.SSLKey != "" {
			srv.ServeTLS(ln, s.cfg.SSLCert, s.cfg.SSLKey)
		} else {
			srv.Serve(ln)
		}
	}()
	return nil
}

func (s *Server) shutdown() {
	s.srvMu.Lock()
	srv := s.srv
	s.srvMu.Unlock()
	if srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
}

func (s *Server) restart() error {
	s.shutdown()
	return s.start()
}

// consoleIsOurs / pauseIfDoubleClick 见 platform.go 与 platform_windows.go / platform_other.go

func fatal(msg string) {
	fmt.Fprintf(os.Stderr, "\n[错误] %s\n", msg)
	pauseIfDoubleClick()
	os.Exit(1)
}

func usage() {
	out := flag.CommandLine.Output()
	fmt.Fprintf(out, "MINI FILE %s\n\n", version)
	fmt.Fprintf(out, "用法: %s [选项]\n\n", os.Args[0])
	fmt.Fprintf(out, "选项:\n")
	flag.PrintDefaults()
	fmt.Fprintf(out, "\n示例:\n")
	fmt.Fprintf(out, "  %s                      共享当前目录，监听 80 端口，并进入管理控制台\n", os.Args[0])
	fmt.Fprintf(out, "  %s -path \"D:\\share\" -port 8080\n", os.Args[0])
	fmt.Fprintf(out, "  %s -file mini-file.ini   使用配置文件\n", os.Args[0])
	fmt.Fprintf(out, "\n启动后在控制台输入 help 可随时修改密码、增删用户、调整端口与权限。\n")
}

func main() {
	var confFile, confPath string
	var port uint
	var showVer, forceConsole bool

	flag.CommandLine.Init(os.Args[0], flag.ContinueOnError)
	flag.CommandLine.SetOutput(os.Stdout)
	flag.StringVar(&confFile, "file", "", "Configuration file.")
	flag.StringVar(&confPath, "path", ".", "Shared directories, separated by '|'.")
	flag.UintVar(&port, "port", 80, "HTTP listening port.")
	flag.BoolVar(&showVer, "version", false, "Print version.")
	flag.BoolVar(&forceConsole, "console", false, "Force the interactive console (no terminal detected).")
	flag.Usage = usage

	if err := flag.CommandLine.Parse(os.Args[1:]); err != nil {
		// ErrHelp 时 flag 已打印用法
		if err == flag.ErrHelp {
			pauseIfDoubleClick()
			return
		}
		pauseIfDoubleClick()
		os.Exit(2)
	}

	if showVer {
		fmt.Println(version)
		pauseIfDoubleClick()
		return
	}

	cfg := defaultConfig()
	cfg.Port = int(port)
	cfg.RootPaths = splitPaths(confPath)
	cfg.ConfFile = confFile

	// 未显式指定 -file 时，自动读取当前目录的 mhfs.ini（兼容旧的 mini-file.ini / chfs.ini），
	// 否则每次启动都读不到上次控制台保存的账户，反复提示"创建管理员"
	if cfg.ConfFile == "" {
		for _, name := range []string{"mhfs.ini", "mini-file.ini", "chfs.ini"} {
			if st, e := os.Stat(name); e == nil && !st.IsDir() {
				cfg.ConfFile = name
				break
			}
		}
	}
	if cfg.ConfFile != "" {
		if err := loadConfig(cfg.ConfFile, cfg); err != nil {
			fatal(fmt.Sprintf("Error on --file=\"%s\": %v", cfg.ConfFile, err))
		}
	}
	// 命令行显式给出的 -port / -path 优先级高于配置文件
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "port":
			cfg.Port = int(port)
		case "path":
			cfg.RootPaths = splitPaths(confPath)
		}
	})
	for _, r := range cfg.RootPaths {
		st, err := os.Stat(r)
		if err != nil || !st.IsDir() {
			fatal(fmt.Sprintf("共享目录不可用: %s", r))
		}
	}

	s := &Server{cfg: cfg, Roots: cfg.RootPaths, guard: newLoginGuard(), allowINI: cfg.ExposeINI}
	if cfg.ConfFile != "" {
		if abs, err := filepath.Abs(cfg.ConfFile); err == nil {
			s.confAbs = abs
			if fi, e := os.Stat(abs); e == nil {
				s.confInfo = fi
			}
		}
	}
	if cfg.LogDir != "" {
		os.MkdirAll(cfg.LogDir, 0o755)
		logPath := cfg.LogDir + string(os.PathSeparator) + "ops.log"
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			s.logFile = f
			if abs, e := filepath.Abs(logPath); e == nil {
				s.logAbs = abs
				if fi, e2 := os.Stat(abs); e2 == nil {
					s.logInfo = fi
				}
			}
		}
	}

	tpl, err := template.ParseFS(webFS, "web/index.html")
	if err != nil {
		fatal("页面模板加载失败: " + err.Error())
	}
	s.tpl = tpl

	warnRulePaths(cfg)
	warnWeakAccounts(cfg)
	warnAllow(cfg)
	warnIfConfExposed(s)

	sub, err := fs.Sub(assetFS, "asset")
	if err != nil {
		fatal(err.Error())
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mini-file/", s.handleAPI)
	mux.Handle("/asset/", http.StripPrefix("/asset/", http.FileServer(http.FS(sub))))
	mux.HandleFunc("/webdav/", s.handleWebdav)
	mux.HandleFunc("/webdav", s.handleWebdav)
	mux.HandleFunc("/", s.handleIndex)

	s.handler = s.allowFilter(s.secureHeaders(mux))

	if err := s.start(); err != nil {
		if strings.Contains(err.Error(), "Only one usage of each socket address") ||
			strings.Contains(err.Error(), "address already in use") ||
			strings.Contains(err.Error(), "通常每个套接字地址") {
			fatal(fmt.Sprintf("端口 %d 已被占用，请用 -port 换一个端口", cfg.Port))
		}
		if strings.Contains(err.Error(), "Access is denied") || strings.Contains(err.Error(), "拒绝访问") {
			fatal(fmt.Sprintf("端口 %d 无权限监听，请换用 1024 以上的端口", cfg.Port))
		}
		fatal("服务启动失败: " + err.Error())
	}
	printBanner(cfg)

	// 交互控制台：可在服务运行时随时改密码、建用户、改配置
	if interactiveStdin() || forceConsole {
		runConsole(s, s.shutdown)
		fmt.Println("服务已停止")
		return
	}

	// 无终端（管道/服务方式启动）：等信号退出
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	fmt.Println("\n正在停止服务...")
	s.shutdown()
	fmt.Println("服务已停止")
}

func printBanner(cfg *Config) {
	fmt.Println()
	fmt.Println("**************************************************")
	fmt.Printf("              MINI FILE %s \n", version)
	fmt.Println("          Tiny HTTP file server for LAN ")
	fmt.Println("**************************************************")
	fmt.Printf("   Shared path:\t%s\n", strings.ToUpper(strings.Join(cfg.RootPaths, " | ")))
	fmt.Printf("Listening port:\t%d\n", cfg.Port)
	if cfg.ConfFile != "" {
		fmt.Printf("   Config file:\t%s\n", cfg.ConfFile)
	}
	ips := localIPs()
	if len(ips) > 0 {
		fmt.Printf("      Websites:\thttp://%s:%d\n", ips[0], cfg.Port)
		for _, ip := range ips[1:] {
			fmt.Printf("               \thttp://%s:%d\n", ip, cfg.Port)
		}
	}
	fmt.Printf("   Webdav URLs:\thttp://%s:%d/webdav\n", firstOr(ips, "127.0.0.1"), cfg.Port)
	fmt.Printf("    Local URL:\thttp://127.0.0.1:%d\n", cfg.Port)
	fmt.Println()
	fmt.Println("  浏览器打开上面的地址即可访问；控制台输入 help 管理账户与配置，quit 停止服务。")
	fmt.Println()
}

// warnIfConfExposed 配置文件落在共享目录里时给出提示（此时它已被屏蔽）
func warnIfConfExposed(s *Server) {
	if s.confAbs == "" {
		return
	}
	if _, ok := s.relToRoot(s.confAbs); !ok {
		return
	}
	fmt.Printf("   [安全] 配置文件 %s 位于共享目录内，已在列表/下载/搜索/打包中屏蔽\n",
		filepath.Base(s.confAbs))
	if !s.allowINI {
		fmt.Println("   [安全] .ini 文件默认整体不对外暴露；确需共享可在配置中写 expose.ini = true")
	}
	fmt.Println()
}

// warnRulePaths rule.* 只接受标准的绝对路径；写成 URL 风格（/share/x、C:/share/x）
// 会静默失效——"以为限制了其实没限制"必须启动时点出来
func warnRulePaths(cfg *Config) {
	var bad [][3]string
	for _, name := range cfg.Order {
		acc, ok := cfg.Accounts[name]
		if !ok {
			continue
		}
		for k, list := range acc.Rules {
			if k == "default" {
				continue
			}
			for _, p := range list {
				broken := !filepath.IsAbs(p)
				if runtime.GOOS == "windows" && strings.ContainsRune(p, '/') {
					broken = true
				}
				if broken {
					bad = append(bad, [3]string{name, k, p})
				}
			}
		}
	}
	if len(bad) == 0 {
		return
	}
	for _, b := range bad {
		fmt.Printf("   [警告] [%s] rule.%s 的路径 %q 不是标准绝对路径，该规则不会生效\n", b[0], b[1], b[2])
	}
	fmt.Println()
}

// warnWeakAccounts 空密码账户能被任何人以该用户名直接登录，启动时点明
func warnWeakAccounts(cfg *Config) {
	var open []string
	cfg.mu.RLock()
	for name, a := range cfg.Accounts {
		if a == nil || strings.EqualFold(name, "guest") {
			continue
		}
		if a.Password == "" {
			open = append(open, a.Name+"("+strings.Join(a.Rules["default"], "|")+")")
		}
	}
	cfg.mu.RUnlock()
	for _, x := range open {
		fmt.Printf("   [警告] 账户 %s 没有密码，任何人都能直接登录；用 passwd 设置密码\n", x)
	}
	if len(open) > 0 {
		fmt.Println()
	}
}

// warnAllow allow 名单里写了但解析不出来的项会让所有请求被拒，必须先说清楚
func warnAllow(cfg *Config) {
	if len(cfg.Allow) == 0 {
		return
	}
	valid := 0
	for _, a := range cfg.Allow {
		if strings.Contains(a, "/") {
			if _, _, err := net.ParseCIDR(a); err == nil {
				valid++
			} else {
				fmt.Printf("   [警告] allow 里的 %q 不是合法网段，已忽略\n", a)
			}
			continue
		}
		if net.ParseIP(a) != nil {
			valid++
		} else {
			fmt.Printf("   [警告] allow 里的 %q 不是合法 IP，已忽略\n", a)
		}
	}
	if valid == 0 {
		fmt.Println("   [警告] allow 名单里没有任何有效 IP，所有请求都会被拒绝（403）")
	}
	fmt.Println()
}

func firstOr(a []string, def string) string {
	if len(a) > 0 {
		return a[0]
	}
	return def
}

func localIPs() []string {
	var out []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, i := range ifaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
				out = append(out, ipnet.IP.String())
			}
		}
	}
	return out
}

// secureHeaders 统一加安全响应头
func (s *Server) secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
				"img-src 'self' data:; object-src 'none'; base-uri 'self'; frame-ancestors 'self'")
		if strings.HasPrefix(r.URL.Path, "/mini-file/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// allowFilter 实现 allow 白名单（支持 192.168.1.0/24 与单 IP）
func (s *Server) allowFilter(next http.Handler) http.Handler {
	if len(s.cfg.Allow) == 0 {
		return next
	}
	var nets []*net.IPNet
	var ips []net.IP
	for _, a := range s.cfg.Allow {
		if strings.Contains(a, "/") {
			if _, n, err := net.ParseCIDR(a); err == nil {
				nets = append(nets, n)
			}
		} else if ip := net.ParseIP(a); ip != nil {
			ips = append(ips, ip)
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(host)
		ok := false
		for _, x := range ips {
			if x.Equal(ip) {
				ok = true
			}
		}
		for _, n := range nets {
			if n.Contains(ip) {
				ok = true
			}
		}
		if !ok {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleWebdav(w http.ResponseWriter, r *http.Request) {
	// 3.1 内置完整 WebDAV；本重建版先返回 501，接口位置与鉴权钩子已预留
	http.Error(w, "webdav not implemented in this rebuild", http.StatusNotImplemented)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	s.tpl.ExecuteTemplate(w, "index.html", map[string]interface{}{
		"Title":        s.cfg.HTMLTitle,
		"Notice":       s.cfg.HTMLNotice,
		"Version":      version,
		"FolderZip":    strings.EqualFold(s.cfg.FolderDownload, "enable"),
		"MaxUpload":    s.cfg.MaxUpload, // MB，0 表示不限制
		"ImagePreview": s.cfg.ImagePreview,
	})
}

// sanitizeLog 去掉换行、引号和过长内容，防止日志注入
func sanitizeLog(v string) string {
	v = strings.ReplaceAll(v, "\r", "")
	v = strings.ReplaceAll(v, "\n", "")
	v = strings.ReplaceAll(v, "'", "`")
	v = strings.ReplaceAll(v, "\"", "`")
	if len(v) > 256 {
		v = v[:256] + "..."
	}
	return v
}

func (s *Server) opsLog(r *http.Request, user, action, target string) {
	if s.logFile == nil {
		return
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	line := fmt.Sprintf("%s - %s - user(%s) %s '%s'\n",
		time.Now().Format("2006-01-02 15:04:05"), sanitizeLog(host), sanitizeLog(user),
		sanitizeLog(action), sanitizeLog(target))
	s.logMu.Lock()
	s.logFile.WriteString(line)
	s.logMu.Unlock()
}
