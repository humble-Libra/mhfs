# mini-file 安全审计报告

- 日期：2026-12-17
- 审计对象：mini-file（本地工作区副本，main @ 2b6a9ce，Windows amd64 构建，Go 1.20.14）
- 范围：`*.go`（主程序、Web API、WebDAV、admin API、权限/保护逻辑、配置读写）、`asset/admin.js`、`web/*.html`
- 方式：源码逐文件审阅 + 起临时实例黑盒验证（临时目录已删除，未改动任何代码）
- 结论：整体安全基线与权限模型设计扎实，但存在 **2 个高危、7 个中危、若干低危** 问题，其中 6 项已用实测复现

## 问题汇总

| # | 级别 | 问题 | 状态 |
|---|------|------|------|
| 1 | 高 | 自定义文件名的配置文件在首次 Save 后身份保护失效，可被直接下载 | 实测复现 |
| 2 | 高 | Windows 8.3 短文件名绕过隐藏/保护名单（.env、.ssh 等） | 实测复现 |
| 3 | 中 | WebDAV MOVE 不校验源目录删除权限 d | 实测复现 |
| 4 | 中 | 匿名用户可改写 guest 账户密码并落盘 | 实测复现 |
| 5 | 中 | 管理员账户可被重置为空密码 | 实测复现 |
| 6 | 中 | WebDAV COPY 复制目录不跳过身份保护文件；PROPFIND 列出配置元数据 | 代码确认 + 实测关联 |
| 7 | 中 | 委托管理者清空 rule.none 可将他人权限放大到超过自己 | 实测复现 |
| 8 | 中 | 写接口 CSRF 校验只覆盖 admin/* 与 session（Win7 旧浏览器可被利用） | 实测复现 |
| 9 | 中 | WebDAV Basic 认证无限速：可爆破 + PBKDF2 CPU 放大 | 代码确认 |
| 10 | 中 | 上传任意内容文件可被同源渲染（旧浏览器下为存储型 XSS） | 代码确认 |
| 11 | 低 | 删除目录的 rule.none 保护在 >20000 项时被放行 | 代码确认 |
| 12 | 低 | 目录统计会泄露 rule.none 文件的数量/体量 | 代码确认 |
| 13 | 低 | 搜索凑够一页后仍遍历整棵树，无并发限制 | 代码确认 |
| 14 | 低 | 会话版本号 Ver 不落盘，删号重建同名账户后旧 Cookie 复活 | 代码确认 |
| 15 | 低 | 其他（负数 TTL 永久分享、免密管理员、明文 HTTP Cookie、配置权限 0644、data race、限速共享 IP 桶等） | 代码确认 |

---

## 详细说明

### 1. [高] 配置文件身份保护在一次 Save 后永久失效

- 位置：`console.go:617` `Config.Save`（写 `path+".tmp"` 后 `os.Rename` 覆盖）；`main.go:210` `s.confInfo = fi` 只在启动时 `os.Stat` 一次
- 机制：保护逻辑用 `os.SameFile(fi, s.confInfo)` 判断目标是否为配置文件。Save 是"写临时文件 + rename 替换"，替换后原 inode/文件索引消失，`confInfo` 指向已删除的旧文件，`SameFile` 从此恒为 false，且没有任何地方刷新它。
- 默认文件名 `mhfs.ini` 等靠名字/扩展名名单兜底；但用 `-file` 指定自定义名（如共享目录内的 `myconf.cfg`）时，启动横幅会打印"已在列表/下载/搜索/打包中屏蔽"，实际上：
  - 保存前访问返回 404（生效）
  - 任意一次触发 Save（管理员登录触发明文密码升级、改配置、改密码、匿名改 guest 密码……）之后，有读权限的用户即可通过 WebDAV / Web API 下载完整配置
- 实测：临时实例 `-file share\src\myconf.cfg`；保存前 `bob` GET `/webdav/src/myconf.cfg` → 404；管理员用明文密码登录一次后，再 GET → 200，返回完整 ini（含 PBKDF2 哈希、`share.secret`、目录结构）。
- 修复方向：Save 成功后重新 `os.Stat(path)` 刷新 `confInfo`（注意并发读写加锁）；或改为启动时解析 `path` 的最终规范路径并同时按路径拦截；或 Save 时保留旧 `FileInfo` 一并参与 `SameFile` 判断。

### 2. [高] Windows 8.3 短文件名绕过隐藏/保护名单

- 位置：`protect.go` 名单匹配；`api.go` `resolveIn` 仅拒绝 `..`、`:`（ADS）、尾随点空格
- 机制：Windows NTFS（Win7 默认全卷启用 8dot3；Win10/11 系统卷也启用）会为 `.env` 生成 `ENV~1`、`.ssh` 生成 `SSH~1`。路径各段只按用户输入字符串做名单匹配，`ENV~1` / `SSH~1` 不在名单内；随后 `os.Stat`/`os.Open` 会把短名解析到真实文件。
- 实测（临时共享目录 `pub/` 下有 `.env`、`.ssh/config`）：
  - 列表只显示 `bycsrf`、`readme.txt`，隐藏项正常隐藏
  - `GET /webdav/pub/ENV~1` → 200，返回 `DB_PASSWORD=topsecret`
  - `GET /webdav/pub/SSH~1/config` → 200，返回 ssh config
  - Web API `GET /mini-file/shared/pub/ENV~1`（带 Cookie）→ 200
- 影响：默认保护名单（`.env`、`.ssh`、`.git`、`id_rsa`、`*.pem`、`mhfs.ini` 等）在 Windows 下均可被可读该目录的用户用猜测的短名直接读取。
- 修复方向：在每个路径段校验前，先把段解析为真实长名（Windows：`GetLongPathNameW`，或 `os.Lstat` 后对存在的路径段用 `filepath.EvalSymlinks` 再取 `Base`；更稳妥是对每段做 `os.Open`+`GetFinalPathNameByHandleW`/`os.SameFile` 类比对），用解析后的名字做隐藏/保护名单匹配；同时拒绝 `~数字` 形式的疑似短名或直接对最终路径逐段实名校验。

### 3. [中] WebDAV MOVE 不校验源目录删除权限 d

- 位置：`webdav.go:456` `davCopyMove`，仅要求 `src` 有 R、`dst` 父目录有 W、覆盖时 `dst` 有 D
- 影响：只有只读 r 权限的用户可以把只读目录里的文件 MOVE 到自己的可写目录，源文件被删——违反权限模型（Web 端 rename 要求 D）。COPY 只需 R 是合理的，MOVE 缺 D 检查。
- 实测：`bob` 配置 `rule.default=r`、`rule.w=<share>\dst`；`MOVE /webdav/src/secret.txt → /webdav/dst/moved.txt` 返回 201，`src/secret.txt` 消失，目标存在。
- 修复方向：`move==true` 时增加 `s.davMask(acc, srcPath)&PermD == 0` 检查（目录文件同理，且放在 `noneChild` 检查之前）。

### 4. [中] 匿名用户可改写 guest 账户密码并落盘

- 位置：`api.go:1163` `apiPassword` + `accountOf`
- 机制：未登录请求 `findAccount("")` 会返回 `[guest]` 账户；guest 默认没有密码，`acc.Password != ""` 的旧密码校验被跳过；`len(newPwd)>=4` 后即 `hashPassword(newPwd)`、`acc.Ver++`、`cfg.Save` 写回 ini，并给匿名请求下发 `JWT=...acct=guest`。
- 实测：匿名 `POST /mini-file/password new=guestpw123` → 204，`Set-Cookie: JWT=...` 与 `user=guest`，ini 的 `[guest]` 段落写入 PBKDF2 哈希；随后匿名拿到 guest JWT（仍是 guest 权限，不是提权）。
- 影响：未认证的配置篡改面；可被脚本批量污染配置；若 admin 之后依赖 guest 配置也会受影响。
- 修复方向：`apiPassword` 要求已登录（`user != ""`）且非 guest（与 `apiShare` 一致）；或对无密码账户禁止匿名改密。

### 5. [中] 管理员账户可被重置为空密码

- 位置：`admin.go:257` `adminUpdateUser` 的 password 分支（`admin.go:280-289`）
- 机制：重置密码允许留空（"免密登录"是普通用户的预期特性），但只在"把角色改成 admin"时检查 `target.Password == ""`；对已是 admin 的目标重置为空不拦截。
- 实测：管理员 `POST /mini-file/admin/users/update name=admin&password=` → 200；随后 `user=admin&pwd=` 登录 → 201；用该 Cookie 调 `/mini-file/admin/me` → 200。ini 中 admin 段 `password=` 为空。
- 影响：一次误操作或一个被攻陷的低信任管理员即可留下无密码管理员入口；且 `adminCreateUser`/改角色路径都禁止空密码 admin，逻辑不一致。
- 修复方向：password 分支里若 `target.IsAdmin() && pwd == ""` 直接拒绝；同时建议对普通账户显式确认"留空=免密"。

### 6. [中] WebDAV 身份保护旁路：COPY 复制目录与 PROPFIND 元数据

- 位置：`webdav.go` `davCopyTree` 未调用 `isProtectedEntry`；`davPropfind`（`webdav.go:196`）只按 `isDeniedName/isHidden` 过滤
- COPY：源目录内的配置文件被原样复制到目标目录后，新文件不再是 `confInfo` 同一个文件，`SameFile` 永远为 false，即使 #1 未发生也可读（默认 `.ini` 名靠名单兜底，自定义名无兜底）。
- PROPFIND：自定义名配置文件不在名字名单中，会出现在 PROPFIND 结果（名字/大小/时间）；直接 GET 在 `confInfo` 未失效时仍被 404（与 #1 修复后可保持）。
- 修复方向：`davCopyTree` 遍历时对每个子项调用 `isProtectedEntry`，命中则跳过（同 zip 打包逻辑）；`davPropfind` 子项过滤补上 `isProtectedEntry`；#1 修复后此路径同样受益。

### 7. [中] 委托管理者清空 rule.none 可实现越权放权

- 位置：`admin.go:558` `adminSetPerm`，`admin.go:608` `subsetMask(s.cfg.maskFor(actor, osPath), mask)`
- 机制：只校验"新写入的规则值"是否是管理者自身权限的子集。清空规则时 `mask=0` 恒通过，但效果是去掉 target 的显式 `none`，让 target 回落到 default（或父规则），可能高于管理者自身权限。
- 实测：`bob` 不是管理员，`manage=<share>\pub`，自身在 `/pub` 仅 R（default=r）；`carol` default=d 且 `rule.none=<share>\pub`。bob 调 `POST /mini-file/admin/perm user=carol&path=/pub&rule=` → 200；carol 访问 `/mini-file/files?filepath=/pub` 从 403 变成 `currentMask:"RWD"` 并列出全部文件。
- 修复方向：若要清空规则（target 原有规则非空、新值空），按"清空后该路径的有效权限（default/父级规则/同名规则合并结果）"校验其 ⊆ actor 在该路径的有效权限；做不到就只允许 admin 清空规则。

### 8. [中] 写接口 CSRF 校验覆盖不全

- 位置：仅 `admin.go:74`（admin API 非 GET）和 `api.go:574`（`apiSession` POST）调用 `sameOriginRequest`；`newdir`、`rename`、`rmfiles`、`newtext`、`updatetext`、`upload`、`upload2`、`share`、`password` 都没有 Source/Origin 校验
- 防护现状：JWT Cookie 为 `SameSite=Lax`，现代浏览器跨站表单 POST 不携带；但 Win7 上的 IE11 / 旧版 Chrome 不支持 SameSite，Cookie 仍会被带上 → 跨站页面可借管理员/已登录用户的身份执行新建目录、上传、改名、删除、改分享等操作。
- 实测：带管理员 Cookie + `Origin: http://evil.example` 的 `POST /mini-file/newdir filepath=/pub/bycsrf` → 201 且目录创建成功；同请求打 `/mini-file/admin/anon` → 403 `cross-origin request rejected`。
- 修复方向：把所有非 GET 的 `/mini-file/*` 写接口统一放到同一个 `sameOriginRequest` 前置检查里（含 DELETE /mini-file/rmfiles 的 Referer/Origin 检查）；或下发 CSRF token。

### 9. [中] WebDAV Basic 认证无限速

- 位置：`webdav.go:30` `davAuth`（Basic 分支直接 `verifyPassword`，没有 loginGuard/shareGuard 之类的计数）
- 影响：① 可在线高速爆破密码，绕过 Web 登录"5 次 / 5 分钟"限制；② 每次失败都执行 120000 次 PBKDF2-HMAC-SHA256，单请求几十毫秒 CPU，并发请求可把服务打满（32 位 Win7 老机更明显）；③ 多个请求之间不共享失败计数。
- 修复方向：Basic 认证失败也走 `loginGuard`（按 RemoteAddr+账号，校验前先判 blocked，失败后 fail）；认证成功后清零。

### 10. [中] 上传内容同源渲染 / 存储型 XSS（旧浏览器）

- 位置：`api.go:913` `servePathIn`：只有 `textTypes`（含 `.html/.htm/.js/.css/.xml/.json`）被强制 `text/plain`；其它扩展由 `http.ServeContent` 按扩展名（Windows 走注册表 MIME）或内容嗅探决定 Content-Type，且默认 `Content-Disposition: inline`
- 影响：任何有写权限的用户上传未知扩展文件（如 `x.foo` 内容为 HTML）或被映射为 `text/html` 的扩展、或 `.svg` 内联打开，会在站点同源下渲染/执行。
  - 现代浏览器：全局 CSP `script-src 'self'` 能挡住内联脚本执行，但 `style-src 'unsafe-inline'` 仍允许同源内容伪造/钓鱼；
  - Win7 上的 IE11 只认 `X-Content-Security-Policy`，不认标准 `Content-Security-Policy` → 内联脚本直接执行，构成本地存储型 XSS（可读取页面 DOM、以受害者身份调用 API）。
- 修复方向：服务端按扩展名白名单设置 Content-Type（图片白名单内联，其余一律 `application/octet-stream` + `attachment`）；`.svg` 即使预览也建议 `attachment` 或强制 `text/plain`；若需要兼容 IE11，追加 `X-Content-Security-Policy`。

### 11. [低] 删除目录的 rule.none 保护可被 >20000 项目录绕过

- 位置：`api.go:717-740` `noneChild`：`count > 20000` 时 `return io.EOF`，`found` 为空 → 调用方认为"无保护子项"
- 影响：对目录有 D+W 权限的用户可构造 >20000 个文件把 `rule.none` 保护项挤出扫描窗口，然后整目录删除/重命名（`apiRemove`、`apiRename`、WebDAV DELETE/MOVE 均受影响）。
- 修复方向：超限或遍历出错时返回"无法确认"，调用方按"存在保护子项"拒绝，而不是放行。

### 12. [低] 目录统计泄露 rule.none 文件体量

- 位置：`api.go:1015` `apiStat`：只对 `d.IsDir() && mask==0` 做 `SkipDir`，普通文件没有 mask 检查
- 影响：不可读文件（显式 none）的大小/数量仍被计入目录统计，可推断私有文件数量与体量（聚合信息泄露）。
- 修复方向：非目录也判断 `s.maskOf(r, p)&PermR == 0` 则不计入（并处理子目录内 none 文件的归属）。

### 13. [低] 搜索提前停止不生效，无并发限制

- 位置：`api.go:511`：`if err != nil || len(resp.Files) >= pageSize { return nil }`，`nil` 只跳过当前项，WalkDir 继续遍历整棵树
- 影响：每次搜索都会全量扫描所有根，凑够 200 条后仍继续；接口无并发限制（默认首次运行匿名 PermAll 时 LAN 任意用户可触发）→ CPU/IO DoS。
- 修复方向：达到一页后返回 `fs.SkipAll`（Go 1.20 的 `path/filepath` 也提供 `SkipAll`）终止 WalkDir；并对搜索加信号量/限频。

### 14. [低] 删号重建后旧会话 Cookie 复活

- 位置：`Account.Ver` 只在内存递增，`Save` 不写 Ver；`signJWTExp(name, ver)` 只绑定账号名+Ver
- 影响：删除用户后重建同名账户（Ver 归 0，进程没重启、JWT 密钥未变），删除前签发的未过期 Cookie（Ver=0）重新通过校验；默认会话 30 分钟，风险有限。
- 修复方向：持久化 Ver 到 ini，或 JWT 载荷加入账号创建时间戳/随机 UID 并与账户比对。

### 15. [低] 其他问题与加固建议

- `apiShare` 的 `ttl` 解析忽略错误且 `ttl<0` 时 `exp=0` → 负数/非法 TTL 生成**永久分享链接**（应拒绝并返回 400）。
- 明文 HTTP 模式：JWT Cookie 可被 LAN 嗅探，未设 Secure；无 HSTS。默认监听 `0.0.0.0:80`，建议默认值或文档强调只限可信 LAN。
- 配置与日志文件：`os.WriteFile(tmp, 0644)`、日志目录 `0755`；Linux 多用户主机上其他本地用户可读 PBKDF2 哈希、`share.secret`、操作日志；建议 0600/0700。
- 免密账户：console 允许无密码创建 admin（启动有告警但不禁用）；与 #5 叠加时更危险。
- data race：`cfg.Accounts[...]` 字段（Password/Role/Ver/Rules/Manage）与 `s.Roots` 在持有/不持有 `cfg.mu` 的路径上均有读写（登录读取、admin 修改、`applySideEffects`、`allRoots`）；`confInfo` 也有读写。`go test -race` 会报，建议锁定访问或复制快照。
- 路径检查与使用之间的 TOCTOU：本机其他可写共享目录的用户可换符号链接绕过 `insideRoot`（威胁模型边缘）。
- `accountOf`/`apiPassword` 类问题之外，guest 的 Basic 认证（`guest` + 空密码）可通过验证，等价于匿名，无提权但建议一律拒绝 guest 走 Basic。
- `apiText` 服务端不限制 4MB（前端提示 4MB），`apiUpload` 的 `ParseMultipartForm(64MB)` 只限制内存；有写权限即可写/传任意大文件（磁盘 DoS）。建议按 MaxUpload 统一限制请求体。
- 登录/分享限速键为 `r.RemoteAddr`：反向代理或 NAT 后所有用户共用一个桶（一人失败 5 次把所有人锁 5 分钟）；同时 `X-Forwarded-For` 完全不生效。若部署在代理后需支持可信代理头或按账号+IP 计数。
- 用户枚举：不存在用户立即 404（不跑 PBKDF2），存在用户要跑 120k 次 PBKDF2（几十毫秒），响应时间可区分；低风险。
- 单根为盘符根（如 `D:\`）时 `relToRoot` 拼出的 `rc+sep` 是 `d:\\` 双分隔符，相对路径匹配失效（`isProtectedAbsPath` 仍按名字兜底，但基于 rel 的隐藏规则可能漏）。建议单测覆盖。

## 做得好的地方（保持）

- 认证：HS256 JWT + 每次启动随机 32 字节密钥 + 常量时间签名比较；Cookie `HttpOnly`、`SameSite=Lax`、TLS 时 `Secure`；密码 PBKDF2-HMAC-SHA256 120k 加盐，支持旧明文升级。
- 权限模型：默认拒绝（显式 none 优先，最长规则匹配），guest 不能登录/分享/进管理入口；委托管理有子集校验（除 #7 的清空路径）；内置 admin 不可降权、最后管理员保护、root 目录校验。
- 路径安全：拒绝 `..`、`:`（ADS）、尾随点空格、反斜杠分隔；`safeFilename` 清洗 CRLF/引号；zip 打包走 `isProtectedEntry` + `insideFor`，无 zip-slip；下载/列表/搜索/打包对保护名和多处身份保护有兜底（默认文件名下成立）。
- 响应安全：全局 CSP（`default-src 'self'`、`script-src 'self'`）、`nosniff`、`X-Frame-Options: SAMEORIGIN`、`Referrer-Policy: no-referrer`；JSON 错误与导出文件名安全编码；操作日志 CRLF 清洗。
- 管理面：admin 写请求已有同源校验、GET 拒写（`admin/pickdir`）、路径与保护目录校验；测试覆盖遍历、大小写绕过、跨源（admin）、坏文件名、root 保护等。

## 复现环境说明

- 用当前源码在 `agent/` 下临时构建实例，构造临时配置与共享目录，通过 `curl.exe` 验证后已停止进程并删除临时目录；未修改仓库任何文件。