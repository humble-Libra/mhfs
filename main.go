package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed asset/app.css asset/app.js asset/admin.css asset/admin.js asset/favicon.svg
var assetFS embed.FS

//go:embed web
var webFS embed.FS

// version 由构建时注入：-ldflags "-X main.version=v1.2.3"
// 本地直接 go build 时显示 dev
var version = "dev"

// commit / buildTime 同样由 CI 注入，便于用户反馈问题时对上版本
var (
	commit    = "none"
	buildTime = "unknown"
)

// guiDefault：Windows 下默认进入图形界面（无参数双击即开窗口）。
// 仍可用 -console 强制控制台；保留 -X main.guiDefault=1 作为显式标记（兼容旧构建脚本）。
var guiDefault = ""

// GUI 启动阶段（HTTP 监听/共享目录校验）产生的提示，交给 runGUI 显示在窗口里，
// 让用户能在图形界面内直接修正端口或目录，而不是启动失败就直接退出。
var (
	guiInitialNotice string
	guiStartFailed   bool
)

type Server struct {
	cfg        *Config
	Roots      []string
	logMu      sync.Mutex
	logFile    *os.File
	tpl        *template.Template
	guard      *loginGuard
	shareGuard *loginGuard
	handler    http.Handler
	srvMu      sync.Mutex
	srv        *http.Server

	protMu   sync.RWMutex // 保护 confInfo/logInfo/allowINI，Save 刷新配置身份时会并发读写
	confAbs  string       // 配置文件绝对路径，永不对外暴露
	logAbs   string       // 运行日志绝对路径，永不对外暴露
	confInfo os.FileInfo  // 配置文件身份，用于识别改名/短名/硬链接
	logInfo  os.FileInfo
	allowINI bool        // expose.ini = true 时允许共享 .ini
	vfs      *vfsTree    // 虚拟目录/链接节点（hfs.vfs），可为空
	stats    *statsStore // 下载/预览 Hits 统计，可为空
	connMu   sync.Mutex
	conns    map[string]int // 每 IP 进行中的请求数（max.conn）
}

// start 启动（或重启）HTTP 监听
func (s *Server) start() error {
	addr := fmt.Sprintf(":%d", s.cfg.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil && s.cfg.Port == 80 {
		// 80 端口无权限或被占用时退到 8080，避免默认配置直接起不来
		if ln2, err2 := net.Listen("tcp", ":8080"); err2 == nil {
			fmt.Printf(tr("端口 80 无法监听（%v），已改用 8080\n"), err)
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
	if s.stats != nil {
		s.stats.flush() // 退出/重启前把未落盘的 Hits 统计写回磁盘
	}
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
	fmt.Fprintf(os.Stderr, "\n"+T("[错误] %s\n", "[error] %s\n"), tr(msg))
	pauseIfDoubleClick()
	os.Exit(1)
}

func usage() {
	out := flag.CommandLine.Output()
	fmt.Fprintf(out, "MINI FILE %s\n\n", version)
	fmt.Fprintf(out, T("用法: %s [选项]\n\n", "usage: %s [options]\n\n"), os.Args[0])
	fmt.Fprintf(out, T("选项:\n", "options:\n"))
	flag.PrintDefaults()
	fmt.Fprintf(out, T("\n示例:\n", "\nexamples:\n"))
	fmt.Fprintf(out, T("  %s                      共享当前目录，监听 80 端口（Windows 默认打开图形界面）\n",
		"  %s                      share the current dir on port 80 (opens the GUI on Windows)\n"), os.Args[0])
	fmt.Fprintf(out, "  %s -path \"D:\\share\" -port 8080\n", os.Args[0])
	fmt.Fprintf(out, T("  %s -file mini-file.ini   使用配置文件\n", "  %s -file mini-file.ini   use a config file\n"), os.Args[0])
	fmt.Fprintf(out, T("  %s -console              强制使用命令行控制台（不进图形界面）\n",
		"  %s -console              force the text console instead of the GUI\n"), os.Args[0])
	fmt.Fprintf(out, T("\nWindows 默认进入图形界面，所有参数都能在窗口“其他设置…”里修改；-console 下输入 help 也可改。\n",
		"\nOn Windows the GUI opens by default and all settings can be edited in \"Other settings…\"; with -console type help.\n"))
}

func main() {
	var confFile, confPath string
	var port uint
	var showVer, forceConsole, autoOpen, forceGUI bool

	flag.CommandLine.Init(os.Args[0], flag.ContinueOnError)
	flag.CommandLine.SetOutput(os.Stdout)
	flag.StringVar(&confFile, "file", "", "Configuration file (default: user config dir).")
	flag.StringVar(&confPath, "path", ".", "Shared directories, separated by '|'.")
	flag.UintVar(&port, "port", 80, "HTTP listening port.")
	flag.BoolVar(&showVer, "version", false, "Print version.")
	flag.BoolVar(&forceConsole, "console", false, "Force the interactive text console instead of the GUI.")
	flag.BoolVar(&autoOpen, "open", true, "Open the browser after startup.")
	flag.BoolVar(&forceGUI, "gui", false, "Start with the graphical window (Windows only, default there).")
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

	// Windows 默认优先图形界面；-console 强制控制台，-gui 强制图形界面（非 Windows 报错）
	if forceGUI && !guiSupported {
		fatal("当前平台不提供图形界面，请去掉 -gui 使用命令行/控制台版本")
	}
	guiMode := guiSupported && !forceConsole || forceGUI || guiDefault == "1"

	cfg := defaultConfig()
	cfg.Port = int(port)
	cfg.RootPaths = splitPaths(confPath)
	cfg.ConfFile = confFile

	// 未显式指定 -file 时，配置文件放到用户级配置目录（Windows: %APPDATA%\mini-file\mhfs.ini，
	// Linux/macOS 用系统对应的用户配置目录），和常见软件一致，不再随手写到当前目录。
	// 兼容旧版本：目标文件不存在而当前目录有 mhfs.ini / mini-file.ini / chfs.ini 时自动迁移过去。
	if cfg.ConfFile == "" {
		defPath := defaultConfigPath()
		if st, e := os.Stat(defPath); e == nil && !st.IsDir() {
			cfg.ConfFile = defPath
		} else {
			var legacy string
			if wd, e := os.Getwd(); e == nil {
				legacy = findLegacyConfigIn(wd)
			}
			if legacy != "" {
				if err := migrateConfigFile(legacy, defPath); err != nil {
					fmt.Printf("  "+T("[提示] 旧配置文件迁移失败（%v），继续使用原路径：%s\n",
						"[warn] failed to migrate legacy config (%v), keep using %s\n"), err, legacy)
					cfg.ConfFile = legacy
				} else {
					fmt.Println("  " + T("已把旧配置迁移到用户目录: ", "migrated legacy config to: ") + defPath)
					cfg.ConfFile = defPath
				}
			} else {
				cfg.ConfFile = defPath
			}
		}
	}
	if cfg.ConfFile != "" {
		if _, statErr := os.Stat(cfg.ConfFile); statErr == nil || confFile != "" {
			// 显式 -file 给了不存在的文件时保持原来的报错行为；默认路径首次启动时还没有文件，正常跳过
			if err := loadConfig(cfg.ConfFile, cfg); err != nil {
				fatal(fmt.Sprintf("Error on --file=\"%s\": %v", cfg.ConfFile, err))
			}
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
	// 语言：配置文件优先，auto 时看系统环境变量
	if cfg.Lang == "" {
		cfg.Lang = "auto"
	}
	setLang(resolveLang(cfg.Lang, os.Getenv("LANG")+" "+os.Getenv("LC_ALL")))

	var badRoots []string
	for _, r := range cfg.RootPaths {
		st, err := os.Stat(r)
		if err != nil || !st.IsDir() {
			if !guiMode {
				fatal(fmt.Sprintf(tr("共享目录不可用: %s"), r))
			}
			badRoots = append(badRoots, r)
		}
	}
	if len(badRoots) > 0 {
		guiInitialNotice += fmt.Sprintf(T("[警告] 共享目录不可用: %s（可在界面里点“更换目录…”修正）\r\n",
			"[warn] shared folder not available: %s (use \"Change folder…\" to fix)\r\n"), strings.Join(badRoots, " | "))
	}

	s, err := buildServer(cfg)
	if err != nil {
		fatal(err.Error())
	}

	warnStartup(cfg)
	warnIfConfExposed(s)

	if err := s.start(); err != nil {
		if guiMode {
			// 图形界面模式下不直接退出：把错误带到窗口里，用户可以改端口/目录后点“启动”
			msg := ""
			if strings.Contains(err.Error(), "Only one usage of each socket address") ||
				strings.Contains(err.Error(), "address already in use") ||
				strings.Contains(err.Error(), "通常每个套接字地址") {
				msg = fmt.Sprintf(tr("端口 %d 已被占用，请在界面里改端口后点“重启服务”"), cfg.Port)
			} else if strings.Contains(err.Error(), "Access is denied") || strings.Contains(err.Error(), "拒绝访问") {
				msg = fmt.Sprintf(tr("端口 %d 无权限监听，请换用 1024 以上的端口"), cfg.Port)
			} else {
				msg = tr("服务启动失败: ") + err.Error()
			}
			guiStartFailed = true
			guiInitialNotice += "[错误] " + msg + "\r\n"
		} else {
			if strings.Contains(err.Error(), "Only one usage of each socket address") ||
				strings.Contains(err.Error(), "address already in use") ||
				strings.Contains(err.Error(), "通常每个套接字地址") {
				fatal(fmt.Sprintf(tr("端口 %d 已被占用，请用 -port 换一个端口"), cfg.Port))
			}
			if strings.Contains(err.Error(), "Access is denied") || strings.Contains(err.Error(), "拒绝访问") {
				fatal(fmt.Sprintf(tr("端口 %d 无权限监听，请换用 1024 以上的端口"), cfg.Port))
			}
			fatal(tr("服务启动失败: ") + err.Error())
		}
	}

	// 图形界面（Windows 默认进入；或 -gui 强制指定）
	if guiMode {
		os.Exit(runGUI(s, autoOpen))
	}

	printBanner(cfg)

	// 自动开浏览器：交互模式下等"要不要创建管理员"那一问结束再开，
	// 否则用户还没回答，窗口就被浏览器盖住了；无头 Linux 直接跳过。
	interactive := interactiveStdin() || forceConsole
	openBrowser := func() {
		if !autoOpen {
			return
		}
		if err := openURL(fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)); err != nil {
			if errors.Is(err, errNoGUI) {
				fmt.Println("  " + tr("未检测到图形界面，已跳过自动打开浏览器"))
				return
			}
			fmt.Println(tr("  未能自动打开浏览器，请手动访问上面的地址"))
		}
	}

	// 交互控制台：可在服务运行时随时改密码、建用户、改配置
	if interactive {
		runConsole(s, s.shutdown, openBrowser)
		fmt.Println(tr("服务已停止"))
		return
	}

	// 无终端（管道/服务方式启动）：先开浏览器，再等信号退出
	openBrowser()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	fmt.Println(tr("\n正在停止服务..."))
	s.shutdown()
	fmt.Println(tr("服务已停止"))
}

// buildServer 按配置组装 Server：打开操作日志、解析页面模板、挂路由与中间件。
// 控制台版与 GUI 版共用，保证两条入口行为一致。
func buildServer(cfg *Config) (*Server, error) {
	s := &Server{cfg: cfg, Roots: cfg.RootPaths, guard: newLoginGuard(), shareGuard: newLoginGuard(), allowINI: cfg.ExposeINI}
	if vf := vfsDefaultPath(cfg); vf != "" {
		if tree, err := loadVFSTree(vf); err != nil {
			fmt.Printf("[警告] 虚拟目录定义读取失败（%s）: %v\n", vf, err)
		} else if tree != nil {
			s.vfs = tree
		}
	}
	s.stats = newStatsStore(statsFile(cfg))
	if cfg.ConfFile != "" {
		s.refreshConfInfo()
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
		return nil, errors.New(tr("页面模板加载失败: ") + err.Error())
	}
	s.tpl = tpl

	sub, err := fs.Sub(assetFS, "asset")
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mini-file/", s.handleAPI)
	mux.Handle("/asset/", http.StripPrefix("/asset/", http.FileServer(http.FS(sub))))
	mux.HandleFunc("/webdav/", s.handleWebdav)
	mux.HandleFunc("/webdav", s.handleWebdav)
	mux.HandleFunc("/s", s.handleShare)
	mux.HandleFunc("/admin", s.handleAdminPage)
	mux.HandleFunc("/", s.handleIndex)

	s.handler = s.banFilter(s.allowFilter(s.connLimit(s.secureHeaders(s.gzipFilter(mux)))))
	return s, nil
}

// gzipFilter 按 html.gzip 配置压缩文本类响应（HTML/JSON/CSS/JS 等）。
// 跳过 HEAD、Range、204/304 与非文本类型，避免破坏断点续传和下载长度。
func (s *Server) gzipFilter(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead || r.Header.Get("Range") != "" ||
			!strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip") ||
			strings.Contains(strings.ToLower(r.Header.Get("Upgrade")), "websocket") {
			next.ServeHTTP(w, r)
			return
		}
		s.cfg.mu.RLock()
		enabled := s.cfg.HTMLGzip
		s.cfg.mu.RUnlock()
		if !enabled {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		next.ServeHTTP(gw, r)
		gw.finish()
	})
}

func compressibleType(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
	switch ct {
	case "text/html", "text/plain", "text/css", "text/javascript", "application/javascript",
		"application/json", "application/xml", "text/xml", "image/svg+xml":
		return true
	}
	return false
}

func printBanner(cfg *Config) {
	fmt.Println()
	fmt.Println("**************************************************")
	fmt.Printf("              MINI FILE %s \n", version)
	fmt.Println("          Tiny HTTP file server for LAN ")
	fmt.Println("**************************************************")
	fmt.Printf("   "+T("共享目录", "Shared path")+":\t%s\n", strings.ToUpper(strings.Join(cfg.RootPaths, " | ")))
	fmt.Printf(T("监听端口", "Listening port")+":\t%d\n", cfg.Port)
	if commit != "none" {
		fmt.Printf("       "+T("构建", "Build")+":\t%s  %s\n", commit, buildTime)
	}
	if cfg.ConfFile != "" {
		fmt.Printf("   "+T("配置文件", "Config file")+":\t%s\n", cfg.ConfFile)
	}
	ips := localIPs()
	if len(ips) > 0 {
		fmt.Printf("      "+T("访问地址", "Websites")+":\thttp://%s:%d\n", ips[0], cfg.Port)
		for _, ip := range ips[1:] {
			fmt.Printf("               \thttp://%s:%d\n", ip, cfg.Port)
		}
	}
	fmt.Printf("   Webdav URLs:\thttp://%s:%d/webdav\n", firstOr(ips, "127.0.0.1"), cfg.Port)
	fmt.Printf("    "+T("本机地址", "Local URL")+":\thttp://127.0.0.1:%d\n", cfg.Port)
	fmt.Println()
	fmt.Println(T("  浏览器打开上面的地址即可访问；控制台输入 help 管理账户与配置，quit 停止服务。",
		"  Open the URL above in a browser; type help in the console to manage accounts, quit to stop."))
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
	if !s.allowIniEnabled() {
		fmt.Println("   [安全] .ini 文件默认整体不对外暴露；确需共享可在配置中写 expose.ini = true")
	}
	fmt.Println()
}

// warnStartup 启动时把"写了但不生效"的配置点出来：
// rule.* 路径不是标准绝对路径会静默失效，空密码账户任何人都能登录，allow 全非法则全部 403
func warnStartup(cfg *Config) {
	for _, name := range cfg.Order {
		acc := cfg.Accounts[name]
		if acc == nil {
			continue
		}
		for k, list := range acc.Rules {
			if k == "default" {
				continue
			}
			for _, p := range list {
				if !filepath.IsAbs(p) || (runtime.GOOS == "windows" && strings.ContainsRune(p, '/')) {
					fmt.Printf("   [警告] [%s] rule.%s 的路径 %q 不是标准绝对路径，该规则不会生效\n", name, k, p)
				}
			}
		}
	}
	for name, a := range cfg.Accounts {
		if a != nil && !strings.EqualFold(name, "guest") && a.Password == "" {
			fmt.Printf("   [警告] 账户 %s 没有密码，任何人都能直接登录；用 passwd 设置密码\n", name)
		}
	}
	if len(cfg.Allow) > 0 {
		valid := 0
		for _, a := range cfg.Allow {
			var ok bool
			if strings.Contains(a, "/") {
				_, _, err := net.ParseCIDR(a)
				ok = err == nil
			} else {
				ok = net.ParseIP(a) != nil
			}
			if ok {
				valid++
			} else {
				fmt.Printf("   [警告] allow 里的 %q 不是合法地址，已忽略\n", a)
			}
		}
		if valid == 0 {
			fmt.Println("   [警告] allow 名单里没有任何有效 IP，所有请求都会被拒绝（403）")
		}
	}
	fmt.Println()
}

func firstOr(a []string, def string) string {
	if len(a) > 0 {
		return a[0]
	}
	return def
}

func localIPs() (out []string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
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
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				out = append(out, n.IP.String())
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

// urlPathForHash 把 URL 路径编码成前端 hash 路由（#/段/段）
func urlPathForHash(p string) string {
	segs := strings.Split(strings.Trim(cleanVFSURL(p), "/"), "/")
	out := make([]string, 0, len(segs))
	for _, seg := range segs {
		if seg != "" {
			out = append(out, url.PathEscape(seg))
		}
	}
	return "/#/" + strings.Join(out, "/")
}

// serveDirectPath 处理直接访问 /xxx 的请求：
//   - VFS 链接节点 -> 302 跳转；VFS 虚拟目录 -> 跳到单页对应路径
//   - 真实目录 -> 依次查找 default.docs（URL 以 ~nodefault 结尾则跳过），找不到就跳到单页
//   - 真实文件 -> 复用 servePathIn（权限、Range、ETag、Hits 一并生效）
func (s *Server) serveDirectPath(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	p := cleanVFSURL(r.URL.Path)
	nodefault := false
	if strings.HasSuffix(strings.ToLower(p), "~nodefault") {
		nodefault = true
		p = cleanVFSURL(strings.TrimSuffix(p[:len(p)-len("~nodefault")], "/"))
	}
	if s.hasHiddenSegment(p) {
		http.NotFound(w, r)
		return
	}
	if s.vfs != nil {
		if vn, exact := s.vfs.exact(p); exact {
			switch vn.Type {
			case "link":
				if !s.can(r, vfsPseudo(vn.Path), PermR) {
					http.Error(w, "Forbidden", http.StatusForbidden)
					return
				}
				http.Redirect(w, r, vn.Target, http.StatusFound)
				return
			case "dir":
				if !s.can(r, vfsPseudo(vn.Path), PermR) {
					http.Error(w, "Forbidden", http.StatusForbidden)
					return
				}
				http.Redirect(w, r, urlPathForHash(p), http.StatusFound)
				return
			}
		}
	}
	osPath, ok := s.resolveFor(r, p)
	if !ok || s.isDeniedPath(osPath) || !s.can(r, osPath, PermR) {
		http.NotFound(w, r)
		return
	}
	st, err := os.Stat(osPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !st.IsDir() {
		s.servePathIn(w, r, p, true, s.rootsOf(r))
		return
	}
	if !nodefault {
		for _, doc := range s.cfg.defaultDocs() {
			if badName(doc) {
				continue
			}
			cand := filepath.Join(osPath, doc)
			if s.isDeniedPath(cand) || !s.insideFor(r, cand) || !s.can(r, cand, PermR) {
				continue
			}
			if fi, e := os.Stat(cand); e == nil && !fi.IsDir() {
				ct := ""
				switch strings.ToLower(filepath.Ext(doc)) {
				case ".html", ".htm":
					ct = "text/html; charset=utf-8"
				}
				s.servePathInCT(w, r, strings.TrimRight(p, "/")+"/"+doc, true, s.rootsOf(r), ct)
				return
			}
		}
	}
	http.Redirect(w, r, urlPathForHash(p), http.StatusFound)
}

// handleWebdav 见 webdav.go：PROPFIND/GET/PUT/MKCOL/DELETE/COPY/MOVE/LOCK

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/robots.txt" {
		s.serveRobots(w, r)
		return
	}
	if r.URL.Path != "/" {
		// 非单页入口的真实路径：链接节点跳转、目录默认文档、直接文件下载
		s.serveDirectPath(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// 语言按浏览器逐请求决定，切换语言不用重启，也不影响其他人的控制台
	lang := resolveLang(s.cfg.Lang, r.Header.Get("Accept-Language"))
	isAdmin := false
	userName := ""
	if acc, ok := s.accountOf(r); ok && acc != nil {
		isAdmin = acc.IsAdmin()
		// guest 段代表匿名策略，不是登录身份
		if !strings.EqualFold(acc.Name, "guest") {
			userName = acc.Name
		}
	}
	s.tpl.ExecuteTemplate(w, "index.html", map[string]interface{}{
		"Title":        s.cfg.HTMLTitle,
		"Notice":       s.cfg.HTMLNotice,
		"Lang":         lang,
		"Version":      version,
		"Commit":       commit,
		"BuildTime":    buildTime,
		"FirstRun":     len(s.cfg.Accounts) == 0,
		"FolderZip":    strings.EqualFold(s.cfg.FolderDownload, "enable"),
		"MaxUpload":    s.cfg.MaxUpload, // MB，0 表示不限制
		"ImagePreview": s.cfg.ImagePreview,
		"Admin":        isAdmin,
		"User":         userName,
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
