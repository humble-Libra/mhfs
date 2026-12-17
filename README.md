# Mini File

> **关于本项目**：独立实现的轻量文件共享服务器，接口与配置参考了 [chfs](https://github.com/isorchard/chfs)，
> 界面视觉参考了经典 HFS 的硬朗风格（方正边框、零圆角、密集表格、深蓝表头）；源码以 MIT 许可证发布，详见 [NOTICE.md](NOTICE.md)。缩写 **mhfs**。

一个单文件、零依赖的 HTTP 文件共享服务器：把目录变成网页，支持上传、下载、在线文本、打包下载、账户权限与 WebDAV。
服务端只用 Go 标准库，前端只有自有文件（`app.css`、`app.js`、`admin.css`、`admin.js`、`favicon.svg`），不引任何第三方库。
第三方来源说明见 [REFERENCES.md](REFERENCES.md)。Windows 单 exe 运行，并额外提供图形界面版 `mhfs-gui.exe`。

![界面预览](asset/screenshot.png)

## 目录

```
mini-file/
├─ main.go              启动、参数、路由、IP 白名单、banner、ops.log
├─ console.go           交互式管理控制台（改密码/建用户/改配置/热重启）
├─ gui_windows.go       Windows 图形界面版（纯 syscall 调 Win32，无 cgo/第三方库）
├─ gui_other.go         非 Windows 的 GUI 占位（guiSupported=false）
├─ confkeys.go          配置项登记表：help/show/set/save 共用一份定义
├─ config.go            ini 解析与保存
├─ protect.go           内置保护名单（配置文件/密钥/凭据永不对外暴露）
├─ account.go           权限位（R/W/D）、路径解析、规则匹配
├─ auth.go              JWT（HS256）签发与校验
├─ api.go               全部 /mini-file/* 接口
├─ asset/               前端资源（app.css / app.js / admin.css / admin.js / favicon.svg / screenshot.png）
├─ web/index.html       页面模板
├─ web/admin.html       管理后台页面模板
├─ trash.go             普通用户删除移入回收站（.mhfs-trash），管理员永久删除
├─ vfs.go               虚拟目录 / 真实目录挂载 / 单文件挂载 / 链接节点（hfs.vfs）
├─ meta.go              文件备注（hfs.comments.txt 等）与 Hits 下载统计
├─ gzip.go              文本响应 gzip 压缩中间件
├─ flags.go             节点/目录 flags（hfs.flags 与 VFS flags）及防盗链判定
├─ guard_ext.go          ban.list、每 IP 并发上限、robots.txt、限速输出、事件钩子
├─ eventcmd_*.go         事件钩子命令执行（Windows cmd / 其他 sh）
├─ diskfree_*.go        磁盘可用空间查询（上传最小余量校验）
├─ longpath_windows.go  Windows 8.3 短名还原（防保护名单被短名绕过）
├─ build.ps1            编译脚本
├─ dist/                产物：mhfs.exe（配置文件在用户配置目录）
```

## 编译

本地只编当前平台（秒级）：

```powershell
pwsh -File .\build.ps1              # → dist\mhfs.exe（控制台版）+ dist\mhfs-gui.exe（Windows GUI 版）
pwsh -File .\build.ps1 -Arch 386    # 指定 windows/386
pwsh -File .\build.ps1 -NoGui       # 只编控制台版
pwsh -File .\build.ps1 -Upx         # 再用 UPX 压到约 2.5 MB（需先装 upx，两个 exe 一起压）
```

两个 exe 是**同一份代码**，只差链接参数：`mhfs.exe` 是控制台子系统，`mhfs-gui.exe` 带 `-H=windowsgui`。
**Windows 下两者无参数双击都默认优先进入图形界面**（`mhfs-gui.exe` 不带黑框，`mhfs.exe` 会带一个控制台窗口）。
需要纯命令行/控制台时加 `-console`（脚本、服务、无终端环境都建议加）；`-path` / `-port` / `-file` / `-open=false` 等参数在两种模式下都有效，传入的值会直接显示在 GUI 里并可继续修改。

体积说明：脚本固定带 `-trimpath -ldflags "-s -w"`，产物约 7.3 MB；直接 `go build` 会多出符号表和
DWARF 调试信息（约 10.5 MB），发版前务必用脚本或 CI。Go 的 `net/http` + `crypto` + `html/template`
把裸二进制下限锁在 7 MB 左右，想再小只能用 `-Upx`（代价是启动解压、个别杀软误报）。

多平台产物由 GitHub Actions 编译（`.github/workflows/build.yml`），覆盖 13 个目标：

| 系统 | 架构 |
|---|---|
| windows | amd64 / 386 / arm64 |
| linux | amd64 / 386 / armv7 / arm64 / loong64 |
| darwin | amd64 / arm64 |
| freebsd | amd64 / arm64 |

产物文件名按常见叫法命名：`windows-x64` / `windows-x86` / `windows-arm64`、`linux-x64` / `linux-x86` /
`linux-armv7` / `linux-arm64` / `linux-loongarch64`、`macos-x64`（Intel）/ `macos-arm64`（Apple Silicon）、
`freebsd-x64` / `freebsd-arm64`，另有一份 `openwrt-armv7`（与 `linux-armv7` 同目标，静态链接，软路由直接用）。

- push `main`：`gofmt` / `go vet` / `go test` + 全矩阵编译，全绿后**自动打 tag 并发 Release**，
  版本号按最新 tag 递增补丁号（首个为 `v0.1.0`，之后 `v0.1.1`、`v0.1.2`…）。
- 手动打 `v*` tag：用这个 tag 直接发布，不递增（想跳大版本就 `git tag v1.0.0 && git push --tags`）。
- PR / `workflow_dispatch`：只编译验证，版本为 `dev-<sha>`，不发布。
- Release 资产：13 个平台控制台二进制（Windows 3 个目标另有对应的 `mhfs-gui-<版本>-windows-*.exe`）+ `SHA256SUMS.txt`，Actions Artifacts 保留 30 天。
- 不想本地编也不想等：`pwsh -File .\build.ps1 -Ci`（用 `gh` 触发 CI）。

**不要在本地 for 循环交叉编译**：每个新 `GOOS/GOARCH` 都要重编整套标准库，Windows 上会长时间没输出，看起来像卡死。

## 运行

```powershell
.\dist\mini-file.exe -path "D:\share" -port 8080   # 配置存到用户配置目录
.\dist\mini-file.exe -file .\myconf.ini             # 显式指定配置文件
```

不指定 `-file` 时配置文件放在用户级配置目录，与常见软件一致：

- Windows：`%APPDATA%\mini-file\mhfs.ini`
- Linux：`$XDG_CONFIG_HOME/mini-file/mhfs.ini`（默认 `~/.config/mini-file/mhfs.ini`）
- macOS：`~/Library/Application Support/mini-file/mhfs.ini`

首次启动若当前目录存在旧版的 `mhfs.ini` / `mini-file.ini` / `chfs.ini`，会自动迁移到用户配置目录（目标已存在时不覆盖），旧文件删除。

Windows 默认进入图形界面（`-console` 强制进入文本控制台），服务同时在后台运行。

## 图形界面（Windows）

`dist\mhfs-gui.exe` 双击即用，原生 Win32 窗口（浅色现代风格：深色顶栏 + 白色圆角卡片 + 扁平自绘按钮），单窗口包含：

- **服务**：运行状态、端口输入框 +「应用」（改完立即重启生效并保存）、「重启服务」、
  「打开网页」、「复制地址」、「停止 / 启动」、「更换目录…」（系统目录选择框，可追加或替换共享目录）、
  顶栏「其他设置…」（列出 `confKeySpecs` 的全部配置项：开关用勾选框、枚举/语言用下拉框、路径可用「选择…」浏览框，其余填文本或数字；覆盖端口/路径/标题/公告/上传/隐藏/限速/黑白名单/VFS/事件/SSL 等所有 ini 参数）。
- **匿名访问**：下拉框选择「免密全权 / 只读 / 禁止匿名」+「应用策略」，实时显示当前生效策略（未显式配置时按默认规则显示）；写入 `[guest]` 的 `rule.default`，与控制台 `anon`/Web 后台逻辑一致。
- **账户与权限**：账户列表（角色 / 默认权限 / 是否免密）、「添加用户…」「修改密码…」「编辑权限…」「删除用户」
  （弹出原生小对话框；管理员删除前二次确认；改密码/改权限后旧会话立即失效）。
- **运行日志**：启动信息、本机与局域网地址、配置路径，以及每次改端口/换目录/改配置/增删用户的记录。

界面为现代浅色风格：Microsoft YaHei UI 字体、深色顶栏、白底圆角卡片、扁平自绘按钮（主操作蓝色、删除红色警示），普通标签统一白底不透明显式绘制避免拖影。

所有改动与控制台版走同一套 `confSet` / `persistConfig` / 账户逻辑，改完自动写回 ini。
**无路径 / 路径失效 / 端口被占用时 GUI 不再直接退出**：窗口照常打开，日志区提示原因，可在界面里改端口或换目录后点「启动／重启服务」。
没有指定路径且无配置文件时默认共享进程当前目录（双击时通常是 exe 所在目录）；配置文件里的 `path` 优先于当前目录。
GUI 版没有终端输出，`-open=false` 可关掉启动时自动打开浏览器。

## 管理控制台

启动即在终端进入 `mini-file :端口>`（服务停止时提示符变为 `mini-file [已停止]>`），服务不中断：

```
status / st       查看运行状态：在跑/停止、端口、本机与局域网地址、共享目录、账户数、匿名策略
start / stop      启停 HTTP 监听（控制台保留，像服务一样开关）
restart / rs      重启 HTTP 监听（改端口/证书后生效）
open / browse     用系统默认浏览器打开本机地址
quit / exit       停止服务并退出

users / ls        列出账户（含每个路径的单独规则）
adduser           新增用户
userset <用户> <权限> [路径]
                  改权限：只给用户=改默认权限；再给路径=该目录单独设权限；
                  userset bob unset D:\secret 删除该路径规则
passwd [用户]     改密码（留空=免密，改完旧会话立即失效）
deluser <用户>    删除用户（管理员会二次确认）
anon / guest      匿名策略：1 全权 / 2 只读 / 3 禁止（先显示当前策略）
                  （只改默认权限，已配的路径规则和密码保留）

show / conf       查看当前完整配置
set               列出全部配置项及当前值
set <键>          查看单项说明（取值、是否需 restart）与当前值
set <键> <值>     修改配置项并自动保存，如 set html.title 我的网盘
port [端口]       不带参数显示当前端口；带参数等价于 set port
save              把当前配置写回 ini
```

小改进：命令不区分大小写；拼错时给出最接近的命令建议（如 `usres` → `users`）；
`help <命令>` 或 `? <命令>` 查看单条命令的用法、别名和示例；`help <配置键>` 直接查配置项说明。

## 接口

统一前缀 `/mini-file/`：

| 接口 | 说明 |
|---|---|
| GET `/` | 首页 |
| GET `/asset/*` | 内嵌静态资源 |
| GET `/mini-file/files?filepath=` | 目录列表 JSON |
| GET `/mini-file/exist?file=` | 存在性 |
| GET `/mini-file/search?str=` | 递归搜索 |
| GET `/mini-file/shared/<path>` | 文件下载（Range） |
| GET `/mini-file/downloaddir/<path>.zip` | 目录打包 |
| POST `/mini-file/upload`、`/upload2` | 单文件 / 多文件上传 |
| POST `/mini-file/newdir`、`/rename` | 建目录 / 改名 |
| DELETE `/mini-file/rmfiles` | 删除 |
| POST `/mini-file/newtext`、`/updatetext` | 在线文本 |
| POST/DELETE `/mini-file/session` | 登录 / 注销（JWT） |

### WebDAV

`/webdav/` 是一个可挂载的 WebDAV 端点，支持 `OPTIONS`、`PROPFIND`（Depth 0/1）、`GET/HEAD`、
`PUT`、`MKCOL`、`DELETE`、`COPY`、`MOVE`、`LOCK/UNLOCK`、`PROPPATCH`，可以直接当网络驱动器用：

```powershell
# Windows 资源管理器 / net use（Basic 认证）
net use Z: http://192.168.1.10:8080/webdav /user:admin 密码

# macOS Finder：前往 → 连接服务器
# http://192.168.1.10:8080/webdav

# rclone
rclone config   # 选 webdav，url 填 http://192.168.1.10:8080/webdav
```

- 鉴权支持 Basic（客户端填写账户密码）和浏览器里已登录的 cookie；匿名按 `[guest]` 规则处理。
- 权限与网页端同一套：读要 `r`，上传/新建要 `w`，删除/覆盖/移动要 `d`；`rule.none` 的文件在列表里不出现、不能读，也不能通过 COPY/MOVE 搬到规则外。
- 路径穿越、符号链接/目录联接逃逸、`.ini` 与内置保护名单在 WebDAV 上同样生效。
- `LOCK` 只做协议应答（返回锁令牌），服务端不维护锁表——单人/小团队场景下不会出现客户端被锁卡死的问题。

> Windows 自带的 WebDAV 客户端默认只允许 HTTPS + Basic，走 `http://` 需要把
> `HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters\BasicAuthLevel` 改成 `2`
> 并重启 `WebClient` 服务；macOS / rclone 无此限制。

### 网页端

网页端：可上传文件/目录、新建目录与文本、打包下载文件夹、按权限改名删除；
`.txt` `.csv` `.md` 等文本文件（≤4 MB）可直接在浏览器里打开编辑并保存；
图片、视频、音频、PDF 点文件名就在当前页面弹层里预览，不跳新标签页，弹层里可直接下载。
图片预览可用 `image.preview=false` 关掉（关掉后图片改为直接下载）。

### 配置项

`help` 里的清单、`show` 的输出、`set` 的校验、`save` 的落盘，全部由 `confkeys.go` 里的同一张
`confKeySpecs` 表生成——不会出现「ini 里能写、控制台不认」或「控制台能改、保存时被丢掉」。

| 键 | 说明 | 取值 |
|---|---|---|
| `port` | 监听端口 | 1-65535，需 restart；默认 80，监听不了自动退到 8080 |
| `path` | 共享目录 | 多个用 `\|` 分隔 |
| `allow` | IP 白名单 | 留空不限；支持 `192.168.1.0/24`、单 IP，需 restart |
| `log` | 操作日志目录 | 留空不记；改动需重启程序 |
| `html.title` | 页面标题 | 浏览器标签与页头 |
| `html.notice` | 页面公告 | 页面顶部提示条，留空不显示 |
| `image.preview` | 图片预览 | `false`=图片改为直接下载、预览接口 403 |
| `folder.download` | 目录打包下载 | `disable` 关闭目录 zip |
| `file.remove` | 允许网页删除 | `false` 时删除接口 403 |
| `max.upload` | 单次上传上限 | MB，默认 `8192`（8 GB）；`0`=不限制 |
| `session.timeout` | 会话超时 | 分钟 |
| `hidden` | 隐藏规则 | 名称通配符，`\|` 分隔 |
| `expose.ini` | 共享 .ini 文件 | `true` 放开（配置本体仍屏蔽） |
| `ssl.cert` / `ssl.key` | HTTPS | 两者同时给出才启用，需 restart |
| `default.docs` | 目录默认文档 | `\|` 分隔，默认 `index.html\|index.htm`；留空关闭；URL 末尾加 `~nodefault` 跳过 |
| `html.gzip` | 文本响应 gzip | 默认 `true`，对 HTML/JSON/CSS/JS 做 gzip 压缩 |
| `upload.autonumber` | 上传同名自动编号 | `true` 时改名 `name (1).ext`，不覆盖 |
| `min.free.space` | 最小磁盘余量 | MB，低于该值拒绝上传并返回 507；`0`=不检查 |
| `upload.filter` | 上传过滤掩码 | 文件名通配符，`\|` 分隔；`*.lnk` 始终拒绝 |
| `vfs.file` | 虚拟目录定义文件 | hfs.vfs 格式；留空=配置目录下的 `hfs.vfs`，需 restart |
| `ban.list` | IP 黑名单 | IP 或 CIDR，`\|` 分隔，命中直接 403，立即生效 |
| `referer.allow` | 防盗链来源白名单 | 允许的来源主机（含子域），`\|` 分隔；留空不检查；空 Referer 与同站请求放行 |
| `robots` | 禁止爬虫 | `true` 提供 `/robots.txt`（Disallow: /） |
| `max.conn` | 每 IP 并发上限 | 同一 IP 同时进行的请求数；`0`=不限，超过返回 429 |
| `max.speed` | 单响应限速 | KB/s，文件下载/预览按速度节流；`0`=不限 |
| `events.file` | 事件钩子文件 | hfs.events 格式，每行 `事件=命令`；留空=配置目录下 `hfs.events` |

布尔项接受 `true/false`、`1/0`、`on/off`、`enable/disable`，ini 与 `set` 命令一致。

配置默认保存在用户配置目录的 `mhfs.ini`（旧版本当前目录下的 `mhfs.ini` / `mini-file.ini` / `chfs.ini` 启动时自动迁移，也可用 `-file` 显式指定）。
`-port`、`-path` 显式给出时优先于配置文件。

## 虚拟目录（hfs.vfs）

借鉴 HFS 的 VFS 节点模型：不改磁盘结构，在配置文件同目录放一个 `hfs.vfs`（或用 `vfs.file` 指定路径），即可把多个目录、单文件和外部链接组织成一棵站点目录树。保存后重启（或控制台 `rs` 重启）生效。

```ini
# 节名就是 URL 路径；路径支持中文，父级未写时自动补成虚拟目录
[/资料]
type=dir
note=团队资料

[/资料/项目A]
type=real
path=D:\projects\A          # 挂载真实目录：可浏览、上传、删除，权限按该真实路径规则计算

[/资料/说明.md]
type=file
path=D:\docs\readme.md      # 挂载单个文件：可下载、预览

[/官网]
type=link
url=https://example.com     # 外部链接（仅 http/https/ftp/mailto 或站内 / 路径）

[/资料/保密]
type=dir
note=仅管理员可见
```

- 节点类型：`dir` 纯虚拟目录、`real` 真实目录挂载、`file` 单文件挂载、`link` 链接；省略 `type` 时按 `url`/`path` 自动推断。
- 访问控制：`real`/`file` 节点按挂载后的真实 OS 路径套用现有 `rule.*`；虚拟目录与链接节点按伪路径 `vfs:/路径` 计算，例如 `rule.none=vfs:/资料/保密`。
- 虚拟节点会合并进所在目录的列表；与磁盘同名时 VFS 优先。
- 直接访问 `/<虚拟目录>` 会跳到单页对应路径，`/<链接>` 直接 302 跳转，`/<real 挂载>/<文件>` 可直接下载。
- WebDAV 与全局搜索已接入 VFS 节点；WebDAV 可在 `real` 挂载目录下直接上传/删除/改名。
- 节点 flags：在节点里写 `flags=hidden|nodl|nolog` 可隐藏条目、禁止下载、跳过操作日志。

## HFS 兼容细节

- **文件备注**：目录里放 `hfs.comments.txt`（每行 `文件名=备注`）、`descript.ion`（`文件名 备注` 或 `"文件名" 备注`）、或 `<文件名>.comment`（内容即备注）。这些元数据文件本身受内置保护名单屏蔽，不会出现在列表或允许上传；备注显示在文件名后。
- **Hits 统计**：每次下载/预览/直链打开计数 +1，列表文件名后显示「N 次」。统计保存在配置文件同目录的 `mhfs-stats.json`（去抖写入，退出前落盘）。
- **上传增强**：临时文件 + rename 原子落盘（中断不留半截文件）；`upload.autonumber=true` 时同名自动编号 `name (1).ext`；`min.free.space` 限制最小磁盘余量；`upload.filter` 过滤危险文件名，`.lnk` 硬编码永远拒绝。
- **默认文档 / 缓存 / 压缩**：访问子目录路径（如 `/docs/`）时自动查找 `default.docs` 并以内联 HTML 渲染；文件响应带弱 `ETag`，支持 `If-None-Match`/`If-Modified-Since` 返回 304（与 `Range` 并存）；`html.gzip=true` 时对文本类响应按 `Accept-Encoding` 做 gzip。
- **目录 flags（hfs.flags）**：在任意真实目录放 `hfs.flags`，每行 `文件名=hidden|nodl|nolog`（`*` 对全目录生效）：
  - `hidden`：不在列表/搜索/WebDAV 中出现（知道 URL 仍可访问，与 HFS Hidden 一致）
  - `nodl`：禁止下载/预览/打包/WebDAV GET，对目录生效时其子内容继承
  - `nolog`：不写操作日志（下载、上传、改名、删除等）

### 防滥用与限速

- **IP 黑名单** `ban.list`：IP 或 CIDR，请求进入即拦截（403），改动立即生效。
- **防盗链** `referer.allow`：对下载/预览/直链/打包请求检查 `Referer`；无 Referer、同站 Host、白名单主机（含 `*.` 子域）放行，其余 403。
- **禁止爬虫** `robots=true`：`/robots.txt` 返回 `User-agent: * / Disallow: /`。
- **并发限制** `max.conn`：同一 IP 同时进行的请求数超过上限返回 429（带 `Retry-After`）。
- **限速** `max.speed`：文件下载/预览按 KB/s 节流。

### 事件钩子（hfs.events）

在配置目录放 `hfs.events`（或 `events.file` 指定路径），每行 `事件=命令`，支持事件：`upload`、`delete`、`rename`、`mkdir`、`text`。

```ini
upload=backup.bat "%os%" "%user%"
delete=echo %event% %path% %ip% >> D:\logs\hfs-events.log
```

- 占位符：`%event%`、`%path%` 与 `%url%`（站内 URL 路径）、`%os%`（磁盘绝对路径）、`%name%`、`%user%`、`%ip%`。
- 同时注入同名环境变量 `MHFS_EVENT`、`MHFS_PATH`、`MHFS_OS_PATH`、`MHFS_NAME`、`MHFS_USER`、`MHFS_IP`。
- 命令异步执行，不阻塞请求；单个钩子超时 10 秒。Windows 用 `cmd /S /C`，其他系统用 `sh -c`。
- 该文件受内置保护名单屏蔽，不能通过网页读写/上传。

## 权限模型

- `r` 只读、`w` 读写、`d` 读写删，可组合 `rw` / `rwd`。
- `rule.default` 为默认权限，`rule.none/r/w/d` 可按路径覆盖，最长前缀优先。
- 账户有角色：`role=admin` 为管理员（不受 `rule.*` 约束，恒为读写删）；`role=user` 为普通用户。名为 `admin` 的内置账号一定是管理员，且不可删除或降级。
- 普通用户可用 `manage=<绝对路径>` 被委派目录管理权，在该目录内给他人分配权限，但授出的权限不能超过自己在同一路径的权限。
- 未配置任何账户（直接双击临时分享）：匿名全权。
- 一旦设置了管理员账户，匿名自动降为**只读**——能看能下，不能上传、改名、删除。
- 需要更细控制时显式写 `[guest] rule.default=...`，以它为准。
- 覆盖是逐路径判断的：目录可写不代表里面的文件可写，上传同名文件、新建同名文本、改名覆盖目标都会再校验目标自身的规则，`rule.none` 的文件不会被同目录的上传/改名顶掉。
- 删除目录只校验目录自身的 `d`，但会先扫一遍子项——里面若有被 `rule.none` 单独禁掉的文件，整目录删除会被拒绝。
- 删除行为与 Windows 一致：**管理员组（`role=admin`）删除是永久删除**；普通用户、guest 和匿名删除不会直接销毁文件，而是移入该共享根下的 `.mhfs-trash/<时间-随机>/data/` 回收站（保留原文件名与目录结构，`info.txt` 记录删除人/时间/原路径），由管理员在磁盘上恢复或清理。`.mhfs-trash` 对接口完全隐藏，不能通过网页/WebDAV 列出或下载。
- 只被授权深层目录的用户，上层目录会以“可穿透”方式显示：只列出通往授权目录的那几层，其他内容不可见。

### 用户级根目录

账户段里写 `root=<绝对路径>`（可重复多行）后，该用户看到的就是自己的根，而不是全局 `path`：

```ini
[admin]
root=C:\
[bob]
root=D:\box1
root=E:\box2
```

- 一个用户可配多个根：网页端第一层列出各根（Windows 显示盘符 `D:`，Linux 显示 `/box1`），进入后即为常规浏览。
- 没配 `root=` 的账户回落到全局 `path`，与旧配置完全兼容。
- WebDAV、打包下载、在线文本、分享链接都按登录用户自己的根解析；分享链接里带根名，跨根不可猜测。
- 管理员在 `/admin` 的 ⌂ 按钮里增删任意账户的根，改动立即生效。

## Web 管理后台

管理员登录后从首页右上角“管理”进入 `/admin`：

- 左侧用户列表：新建、删除、重置密码、角色调整、设置该用户的根目录。
- 右侧目录树（只显示目录）：逐层展开，节点上直接显示目标用户的生效权限，实心点表示显式规则、空心点表示继承。
- 选中目录后按四档设置：无权限 / 只读 / 可写 / 可写可删；也可以清除显式规则回到继承。
- 匿名访问策略：免密全权 / 只读 / 禁止，改动立即生效。
- 普通用户进入同一页面时只看得到自己被委派的目录，不能新建用户、不能改匿名策略。

口令以 PBKDF2-HMAC-SHA256 存储在 ini 中；旧版本的明文口令会在首次登录成功后自动改写为哈希。

