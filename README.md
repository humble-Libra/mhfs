# Mini File

> **二次开发声明**：本项目是 chfs 3.1 的个人二次开发与学习实践，非官方项目，仅供个人学习与内网自用。详见 [NOTICE.md](NOTICE.md)。
>
> 项目缩写：**mhfs**

一个单文件、零依赖的 HTTP 文件共享服务器：把目录变成网页，支持上传、下载、在线文本、打包下载、账户权限与 WebDAV 入口。
纯 Go 标准库实现，Windows 单 exe 运行。

## 目录

```
mini-file/
├─ main.go              启动、参数、路由、IP 白名单、banner、ops.log
├─ console.go           交互式管理控制台（改密码/建用户/改配置/热重启）
├─ confkeys.go          配置项登记表：help/show/set/save 共用一份定义
├─ config.go            ini 解析与保存
├─ protect.go           内置保护名单（配置文件/密钥/凭据永不对外暴露）
├─ account.go           权限位（R/W/D）、路径解析、规则匹配
├─ auth.go              JWT（HS256）签发与校验
├─ api.go               全部 /mini-file/* 接口
├─ asset/               前端资源（含自绘 logo）
├─ web/index.html       页面模板
├─ build.ps1            编译脚本
├─ dist/                产物：mini-file.exe + mini-file.ini
├─ docs/                逆向分析、重建、安全审计报告与截图
├─ reverse/             逆向数据 dump 与解析/探测脚本
└─ audit/               安全测试脚本、三套账户配置、测试根目录
```

## 编译

本地只编当前平台（秒级）：

```powershell
pwsh -File .\build.ps1              # → dist\mhfs.exe
pwsh -File .\build.ps1 -Arch 386    # 指定 windows/386
```

多平台产物由 GitHub Actions 编译（`.github/workflows/build.yml`），覆盖 12 个目标：

| 系统 | 架构 |
|---|---|
| windows | amd64 / 386 / arm64 |
| linux | amd64 / 386 / armv7 / arm64 / loong64 |
| darwin | amd64 / arm64 |
| freebsd | amd64 / arm64 |

- push `main`：`gofmt` / `go vet` / `go test` + 全矩阵编译，全绿后**自动打 tag 并发 Release**，
  版本号按最新 tag 递增补丁号（首个为 `v0.1.0`，之后 `v0.1.1`、`v0.1.2`…）。
- 手动打 `v*` tag：用这个 tag 直接发布，不递增（想跳大版本就 `git tag v1.0.0 && git push --tags`）。
- PR / `workflow_dispatch`：只编译验证，版本为 `dev-<sha>`，不发布。
- Release 资产：12 个平台二进制 + `SHA256SUMS.txt`，Actions Artifacts 保留 30 天。
- 不想本地编也不想等：`pwsh -File .\build.ps1 -Ci`（用 `gh` 触发 CI）。

**不要在本地 for 循环交叉编译**：每个新 `GOOS/GOARCH` 都要重编整套标准库，Windows 上会长时间没输出，看起来像卡死。

## 运行

```powershell
.\dist\mini-file.exe -path "D:\share" -port 8080
.\dist\mini-file.exe -file .\mini-file.ini
```

启动后自动进入管理控制台（无终端时自动跳过），服务同时在后台运行。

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

## 管理控制台

启动即在终端进入 `mini-file>`，服务不中断：

```
users             列出账户
adduser           新增用户
passwd [用户]     改密码（留空=免密）
deluser <用户>    删除用户
anon              匿名策略：1 全权 / 2 只读 / 3 禁止
show              查看当前完整配置
set               列出全部配置项及当前值
set <键> <值>     修改配置项，如 set html.title 我的网盘
save / quit       写回 ini / 停止服务
port / restart    改端口 / 热重启
```

### 配置项

`help` 里的清单、`show` 的输出、`set` 的校验、`save` 的落盘，全部由 `confkeys.go` 里的同一张
`confKeySpecs` 表生成——不会出现「ini 里能写、控制台不认」或「控制台能改、保存时被丢掉」。

| 键 | 说明 | 取值 |
|---|---|---|
| `port` | 监听端口 | 1-65535，需 restart |
| `path` | 共享目录 | 多个用 `\|` 分隔 |
| `allow` | IP 白名单 | 留空不限；支持 `192.168.1.0/24`、单 IP，需 restart |
| `log` | 操作日志目录 | 留空不记；改动需重启程序 |
| `html.title` | 页面标题 | 浏览器标签与页头 |
| `html.notice` | 页面公告 | 页面顶部提示条，留空不显示 |
| `image.preview` | 图片预览 | `false`=图片改为直接下载、预览接口 403 |
| `folder.download` | 目录打包下载 | `disable` 关闭目录 zip |
| `file.remove` | 允许网页删除 | `false` 时删除接口 403 |
| `max.upload` | 单次上传上限 | MB，`0`=不限制 |
| `session.timeout` | 会话超时 | 分钟 |
| `hidden` | 隐藏规则 | 名称通配符，`\|` 分隔 |
| `expose.ini` | 共享 .ini 文件 | `true` 放开（配置本体仍屏蔽） |
| `ssl.cert` / `ssl.key` | HTTPS | 两者同时给出才启用，需 restart |

布尔项接受 `true/false`、`1/0`、`on/off`、`enable/disable`，ini 与 `set` 命令一致。

配置自动写回当前目录的 `mini-file.ini`（也兼容读取旧的 `chfs.ini`）。
`-port`、`-path` 显式给出时优先于配置文件。

## 权限模型

- `r` 只读、`w` 读写、`d` 读写删，可组合 `rw` / `rwd`。
- `rule.default` 为默认权限，`rule.none/r/w/d` 可按路径覆盖，最长前缀优先。
- 无 `[guest]` 段 = 匿名全权；`[guest] rule.default=none` = 禁止匿名。

## 安全特性

路径逐段校验 + `EvalSymlinks` 真实路径比对（防穿越与 junction 逃逸）、删除接口空路径拦截、
隐藏规则（`hidden`，逐段匹配）、JWT 绑定会话超时、登录失败限速、上传大小上限、
日志注入净化、方法白名单、统一安全响应头、请求头/空闲超时。

### 配置文件保护（默认开启，不可关闭）

不带 `-path` 启动时共享的是当前目录，而这里往往同时放着 `mhfs.ini`——里面有明文口令。
因此改名为 mhfs 后加了一层**按身份识别**的保护：

- 正在使用的配置文件（含 `-file` 指定的任意文件名，如 `secret.conf`）与 `ops.log`：
  按文件本体（`os.SameFile`）比对，改名、硬链接、Windows 8.3 短名都绕不过去。
- 固定名称：`mhfs.ini` / `mini-file.ini` / `chfs.ini` / `ops.log` / `.git` / `.env` / `.ssh` /
  `.aws` / `id_rsa` / `*.pem` / `*.key` / `*.pfx` / `*.jks` / `*.kdbx` 等。
- `.ini` 文件默认整体不对外暴露（共享目录里随手放的 ini 同样可能带口令）。

覆盖范围是**所有入口**：目录列表、搜索、`exist` 探测、单文件下载、目录打包 zip、
新建/编辑文本、上传、改名、删除。写在保护名单里的东西既看不见，也改不了——否则上传一个同名
ini 就能把匿名权限提到全权。

确实要共享第三方 ini 时，在配置里加一行（位置随意，写在哪都能识别）：

```ini
expose.ini = true
```

即使打开这个开关，正在使用的配置文件和 `mhfs.ini` 等固定名称仍然继续屏蔽。

配置落在共享目录内时，启动横幅会明确提示已屏蔽：

```
[安全] 配置文件 secret.conf 位于共享目录内，已在列表/下载/搜索/打包中屏蔽
```

## 明暗主题

页面默认暗黑，右上角 ☀️/🌙 切换，选择存 `localStorage`；暗色规则限定在 `html[data-theme="dark"]`，
亮色即 Bootstrap 原貌。

## 开源前必读

`asset/js/mini-file.min.js`、`asset/css/mini-file.min.css` 与部分图标仍是从原 chfs 程序提取的资源，
仅改了文件名，版权不属于本项目。正式开源前请重写这两个文件与图标，或整体按 LGPLv3 发布并保留原版权声明。
