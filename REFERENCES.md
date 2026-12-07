# 参考与来源说明

本项目的接口路径（`/mini-file/...`）、权限语义（`w`/`d`/`n`、匿名三态）和配置项命名
与 **chfs 3.1**（文件共享服务器，作者 isorchard，<https://github.com/isorchard/chfs>）
保持兼容，便于从 chfs 迁移。兼容关系仅指公开行为层面，代码为独立实现。

本项目的 `asset/app.css`、`asset/app.js`、`asset/favicon.svg`、`web/index.html`
以及构建脚本全部自行编写，不随包分发任何第三方前端框架或图标库。
开发过程中曾评估、后改为自研的常见前端组件如下，仅供对照说明实现范围：

| 常见做法 | 用途 | 本项目 |
|---|---|---|
| 栅格/组件框架 | 布局、按钮、模态框 | `asset/app.css` 自写样式 |
| 自绘图标集 | 文件类型图标 | `web/index.html` 内联 SVG sprite |
| DOM 库 | DOM 操作与 Ajax | 原生 DOM / `fetch` |
| 弹窗库 | 对话框 | `asset/app.js` 内置 modal |
| 剪贴板库 | 复制链接 | `navigator.clipboard` + `execCommand` 兜底 |
| 二维码库 | 扫码分享 | 复制分享链接 |
| 拖拽上传库 | 上传进度 | 原生 drag & drop + `webkitGetAsEntry` |
| 多语言库 | 界面语言 | 固定中文 |

服务端只使用 Go 标准库，无第三方模块依赖（见 `go.mod`）。
