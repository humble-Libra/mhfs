package main

import (
	"fmt"
	"strings"
)

// 轻量双语：中文是源语言，英文用整句查表替换。
// 只覆盖给人看的文案，协议/日志/错误码不动。

var uiLang = "zh"

func setLang(v string) {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)), "en") {
		uiLang = "en"
		return
	}
	uiLang = "zh"
}

func isEN() bool { return uiLang == "en" }

// resolveLang 把配置值（zh/en/auto）和 Accept-Language 归一成 zh 或 en
func resolveLang(pref, accept string) string {
	switch strings.ToLower(strings.TrimSpace(pref)) {
	case "en", "en-us", "en-gb":
		return "en"
	case "zh", "zh-cn", "zh-hans":
		return "zh"
	}
	a := strings.ToLower(accept)
	if i := strings.Index(a, "zh"); i >= 0 {
		return "zh"
	}
	if strings.Contains(a, "en") {
		return "en"
	}
	return "zh"
}

// T 用于零散的中英二选一
func T(zh, en string) string {
	if isEN() {
		return en
	}
	return zh
}

func tr(s string) string {
	if !isEN() {
		return s
	}
	if v, ok := enDict[s]; ok {
		return v
	}
	return s
}

func say(a ...interface{}) {
	for i, v := range a {
		if s, ok := v.(string); ok {
			a[i] = tr(s)
		}
	}
	fmt.Println(a...)
}

func sayf(format string, a ...interface{}) { fmt.Printf(tr(format), a...) }

func sayraw(s string) { fmt.Print(tr(s)) }

var confUsageEN = map[string]string{
	"port":              "1-65535; ports below 1024 need root on Linux",
	"path":              "separate multiple paths with |, e.g. D:\\share|E:\\pub",
	"allow":             "empty = no limit; supports 192.168.1.0/24 and single IPs",
	"log":               "empty = no log; changing it needs a program restart",
	"html.title":        "text shown in the browser tab and page header",
	"html.notice":       "notice bar at the top of the page; empty = hidden",
	"image.preview":     "false = images download instead of inline preview",
	"folder.download":   "enable = allow zipping a whole folder; disable = off",
	"file.remove":       "false = forbid deleting files and folders from the web UI",
	"max.upload":        "unit MB; 0 = no limit",
	"session.timeout":   "minutes before a login expires",
	"hidden":            "name wildcards separated by |, e.g. *.log|secret*",
	"expose.ini":        "true = list/download .ini files; the config file itself stays hidden",
	"ssl.cert":          "certificate path; HTTPS starts only when ssl.key is also set",
	"ssl.key":           "private key path; HTTPS starts only when ssl.cert is also set",
	"lang":              "zh / en / auto; auto follows the browser language",
	"default.docs":      "default file(s) served for directory URLs, separated by |; empty = off; append ~nodefault to a URL to skip",
	"html.gzip":         "true = gzip HTML/JSON/CSS/JS responses when the browser supports it",
	"upload.autonumber": "true = rename uploads to 'name (1).ext' instead of overwriting",
	"min.free.space":    "MB; reject uploads when free disk space is below this value; 0 = off",
	"upload.filter":     "filename wildcards separated by |; matching uploads are rejected; *.lnk is always rejected",
	"vfs.file":          "path to hfs.vfs-format virtual folder definitions; empty = hfs.vfs next to the config file; restart needed",
	"ban.list":          "IPs or CIDRs separated by |; matching clients get 403 immediately",
	"referer.allow":     "allowed referer hosts (subdomains included), separated by |; empty = off; empty referer and same-site requests pass",
	"robots":            "true = serve /robots.txt with Disallow: / (HFS 'Stop spiders')",
	"max.conn":          "max concurrent requests per IP; 0 = unlimited",
	"max.speed":         "per-response speed limit in KB/s for file downloads/previews; 0 = unlimited",
	"events.file":       "hfs.events-style hooks: one 'event=command' per line; empty = hfs.events next to the config file",
}

var enDict = map[string]string{
	// ---- 交互提示 ----
	"  请输入 y 或 n":   "  please answer y or n",
	"  密码太短，至少 4 位": "  password too short (min 4 chars)",
	"  两次输入不一致，请重来": "  passwords do not match, try again",
	"  已进入管理控制台，服务正在后台运行。输入 help 查看命令，quit 停止服务。": "  Admin console ready, server keeps running. Type help for commands, quit to stop.",
	"\n  [提示] 当前没有任何账户，任何人都能匿名读写删除。":              "\n  [note] No account yet: anyone can read, write and delete anonymously.",
	"  现在就创建管理员账户吗？":                              "  Create an admin account now?",
	"  用户名":                                       "  username",
	"  密码（留空表示免密登录）: ":                            "  password (leave empty for passwordless): ",
	"  新密码（留空表示改为免密）: ":                           "  new password (leave empty for passwordless): ",
	"  默认权限": "  default permission",
	"  选择":   "  choose",

	// ---- 命令 ----
	"  用法: port 8080":            "  usage: port 8080",
	"  ✗ 端口不合法: %v\n":            "  ✗ invalid port: %v\n",
	"  端口已改为 %d，执行 restart 生效\n": "  port set to %d, run restart to apply\n",
	"  重启失败: %v\n":               "  restart failed: %v\n",
	"  已重启，监听端口 %d\n":            "  restarted, listening on port %d\n",
	"  正在停止服务并退出...":             "  stopping service and exiting...",
	"  未知命令: %s（输入 help 查看）\n":   "  unknown command: %s (type help)\n",
	"  ── 权限位 ──\n  r=只读  w=可写  d=可删除，可组合 rw / rwd；none=无权限\n": "  ── permission bits ──\n  r=read  w=write  d=delete; combine as rw / rwd; none=no access\n",
	"  （没有任何账户：匿名用户只读；未配置任何账户时为全权，见权限模型）":                      "  (no account: anonymous is read-only; with zero accounts set up, anonymous has full access)",
	"  ---- 路径规则（最长前缀优先）----":                                  "  ---- path rules (longest prefix wins) ----",
	"  用户名不能为空":                                        "  username cannot be empty",
	"  用户 %s 已存在，请用 passwd 改密码\n":                      "  user %s already exists, use passwd to change it\n",
	"  权限可选: none=无权限  r=只读  w=可写  d=可删除  rw / rwd 组合": "  permission: none / r / w / d, or rw / rwd",
	"  权限写法不合法: %q，已取消创建（可用 userset %s d 之后补）\n":       "  invalid permission: %q, creation cancelled (fix later with userset %s d)\n",
	"  ✓ 已创建用户 %s（权限 %s）\n":                            "  ✓ user %s created (permission %s)\n",
	"  注意：该用户密码为空，任何人都能用这个名字直接登录":                      "  note: empty password, anyone can log in with this name",
	"  用户 %s 不存在\n":                                    "  user %s does not exist\n",
	"  已取消":                                            "  cancelled",
	"  ✓ 用户 %s 已改为免密登录\n":                              "  ✓ user %s now logs in without password\n",
	"  [警告] %s 现在任何人输入用户名即可登录（权限 %s），别给它写/删权限\n":       "  [warn] anyone can log in as %s (permission %s); avoid granting write/delete\n",
	"  ✓ 用户 %s 密码已更新\n":                                "  ✓ password updated for %s\n",
	"  ✓ 已删除用户 %s\n":                                   "  ✓ user %s deleted\n",
	"  用户 %s 不存在（users 查看）\n":                          "  user %s does not exist (see users)\n",
	"  该路径上没有单独规则: %s\n":                               "  no specific rule on path: %s\n",
	"  ✓ 已删除 %s 在 %s 上的规则\n":                           "  ✓ removed rule for %s on %s\n",
	"  权限写法不合法: %s（r / w / d 可组合，或 none）\n":            "  invalid permission: %s (r / w / d or none)\n",
	"  ✓ %s 的默认权限改为 %s\n":                              "  ✓ default permission of %s changed to %s\n",
	"  路径不能为空":                                         "  path cannot be empty",
	"  ✗ 规则路径必须是绝对路径（%q 不合法），否则不会生效\n":                 "  ✗ rule path must be absolute (%q rejected), otherwise it never applies\n",
	"  ✓ %s 在 %s 上的权限设为 %s\n":                          "  ✓ permission of %s on %s set to %s\n",
	"  匿名访问策略：":                                        "  anonymous access policy:",
	"    1) 免密全权（任何人可读写删除）":                            "    1) full access without password (anyone can read/write/delete)",
	"    2) 只读（可看可下载，不能改）":                             "    2) read-only (view and download only)",
	"    3) 禁止匿名（必须登录）":                                "    3) no anonymous access (login required)",
	"  ✓ 匿名访问：免密全权":                                    "  ✓ anonymous: full access",
	"  ✓ 匿名访问：只读":                                      "  ✓ anonymous: read-only",
	"  ✓ 已禁止匿名访问（未登录只能看到登录框，所有接口 403）":                 "  ✓ anonymous access disabled (all APIs return 403 without login)",
	"  已保留原有的 %d 组路径规则（users 可查看）\n":                   "  kept %d existing path rules (see users)\n",
	"  ---- 全局 ----":                                   "  ---- global ----",
	"  ---- 账户 ----":                                   "  ---- accounts ----",
	"  当前配置（set <键> <值> 修改）:":                          "  current config (set <key> <value> to change):",
	"  说明见 help":                                       "  see help for details",
	"  不支持的配置项: %s（set 不带参数可列出全部，help 有说明）\n":          "  unsupported config key: %s (run set without arguments to list all)\n",
	"  ✗ %s: %v\n": "  ✗ %s: %v\n",
	"  ✓ %s = %s（需 restart 生效）\n": "  ✓ %s = %s (restart to apply)\n",
	"  ✓ %s = %s\n":               "  ✓ %s = %s\n",
	"  ✗ 保存失败: %v\n":              "  ✗ save failed: %v\n",
	"  ✓ 已保存到 %s\n":               "  ✓ saved to %s\n",

	// ---- 启动 / 参数 ----
	"端口 80 无法监听（%v），已改用 8080\n": "port 80 is unavailable (%v), falling back to 8080\n",
	" 未能自动打开浏览器，请手动访问上面的地址":     " could not open the browser, please visit the URL above",
	"未检测到图形界面，已跳过自动打开浏览器":       "no graphical session detected, skipped opening the browser",
	"服务已停止":                      "server stopped",
	"\n正在停止服务...":                "\nstopping service...",
	"共享目录不可用: %s":                "shared directory unavailable: %s",
	"页面模板加载失败: ":                 "failed to load page template: ",
	"端口 %d 已被占用，请用 -port 换一个端口":  "port %d is in use, choose another one with -port",
	"端口 %d 无权限监听，请换用 1024 以上的端口": "no permission to listen on port %d, use a port above 1024",
	"服务启动失败: ":                   "failed to start server: ",
	"共享目录":                       "Shared path",
	"监听端口":                       "Listening port",
	"构建":                         "Build",
	"配置文件":                       "Config file",
	"访问地址":                       "Websites",
	"WebDAV":                     "Webdav URLs",
	"本机地址":                       "Local URL",
	"  浏览器打开上面的地址即可访问；控制台输入 help 管理账户与配置，quit 停止服务。":        "  Open the URL above in a browser; type help in the console to manage accounts, quit to stop.",
	"   [安全] 配置文件 %s 位于共享目录内，已在列表/下载/搜索/打包中屏蔽\n":            "   [security] config file %s is inside the shared directory and is hidden from listing/download/search/zip\n",
	"   [安全] .ini 文件默认整体不对外暴露；确需共享可在配置中写 expose.ini = true": "   [security] .ini files are hidden by default; set expose.ini = true if you really need them",
	"   [警告] [%s] rule.%s 的路径 %q 不是标准绝对路径，该规则不会生效\n":        "   [warn] [%s] rule.%s path %q is not absolute, this rule is ignored\n",
	"   [警告] 账户 %s 没有密码，任何人都能直接登录；用 passwd 设置密码\n":          "   [warn] account %s has no password, anyone can log in; use passwd to set one\n",
	"   [警告] allow 里的 %q 不是合法地址，已忽略\n":                      "   [warn] %q in allow is not a valid address, ignored\n",
	"   [警告] allow 名单里没有任何有效 IP，所有请求都会被拒绝（403）":             "   [warn] no valid IP in allow list, every request will be rejected (403)",
}
