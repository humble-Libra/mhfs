# Mini File

> **关于本项目**：独立实现的轻量文件共享服务器，接口与配置参考了 [chfs](https://github.com/isorchard/chfs)；
> 源码以 MIT 许可证发布，详见 [NOTICE.md](NOTICE.md)。缩写 **mhfs**。

一个单文件、零依赖的 HTTP 文件共享服务器：把目录变成网页，支持上传、下载、在线文本、打包下载、账户权限与 WebDAV。
服务端只用 Go 标准库，前端只有三个自有文件（`app.css`、`app.js`、`favicon.svg`），不引任何第三方库。
第三方来源说明见 [REFERENCES.md](REFERENCES.md)。Windows 单 exe 运行。

![界面预览](asset/screenshot.png)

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
├─ asset/               前端资源（app.css / app.js / favicon.svg / screenshot.png）
├─ web/index.html       页面模板
├─ build.ps1            编译脚本
├─ dist/                产物：mini-file.exe + mini-file.ini
```

## 编译

本地只编当前平台（秒级）：

```powershell
pwsh -File .\build.ps1              # → dist\mhfs.exe
pwsh -File .\build.ps1 -Arch 386    # 指定 windows/386
pwsh -File .\build.ps1 -Upx         # 再用 UPX 压到约 2.5 MB（需先装 upx）
```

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
- Release 资产：13 个平台二进制 + `SHA256SUMS.txt`，Actions Artifacts 保留 30 天。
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

## 管理控制台

启动即在终端进入 `mini-file>`，服务不中断：

```
users             列出账户（含每个路径的单独规则）
adduser           新增用户
userset [用户] [权限] [路径]
                  改权限：只给用户=改默认权限；再给路径=该目录单独设权限；
                  userset bob unset D:\secret 删除该路径规则
passwd [用户]     改密码（留空=免密，改完旧会话立即失效）
deluser <用户>    删除用户
anon              匿名策略：1 全权 / 2 只读 / 3 禁止
                  （只改默认权限，已配的路径规则和密码保留）
show              查看当前完整配置
set               列出全部配置项及当前值
set <键> <值>     修改配置项，如 set html.title 我的网盘
save / quit       写回 ini / 停止服务
port / restart    改端口 / 热重启
```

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
- 账户有角色：`role=admin` 为管理员（不受 `rule.*` 约束，恒为读写删）；`role=user` 为普通用户。名为 `admin` 的内置账号一定是管理员，且不可删除或降级。
- 普通用户可用 `manage=<绝对路径>` 被委派目录管理权，在该目录内给他人分配权限，但授出的权限不能超过自己在同一路径的权限。
- 未配置任何账户（直接双击临时分享）：匿名全权。
- 一旦设置了管理员账户，匿名自动降为**只读**——能看能下，不能上传、改名、删除。
- 需要更细控制时显式写 `[guest] rule.default=...`，以它为准。
- 覆盖是逐路径判断的：目录可写不代表里面的文件可写，上传同名文件、新建同名文本、改名覆盖目标都会再校验目标自身的规则，`rule.none` 的文件不会被同目录的上传/改名顶掉。
- 删除目录只校验目录自身的 `d`，但会先扫一遍子项——里面若有被 `rule.none` 单独禁掉的文件，整目录删除会被拒绝。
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

