# 参考与来源说明

本项目在设计与接口上参考了 **chfs 3.1**（文件共享服务器，作者 isorchard，
仓库地址 <https://github.com/isorchard/chfs>）。本项目是其个人二次开发与学习实践，
与原作者无隶属关系，也不代表上游立场；上游代码的许可证以该仓库自带文件为准。

早期版本曾把 chfs 3.1 释放包里提取的部分前端资源（`mini-file.min.css`、
`mini-file.min.js`、图标与图片）以及下列第三方库直接放在 `asset/` 目录随包分发。
这些文件**已全部删除**，页面样式、图标、交互、二维码替代方案（分享链接）
均由本项目重新实现，二进制里不再包含任何第三方前端代码：

| 曾用库 | 用途 | 现在 |
|---|---|---|
| Bootstrap 3.3.7 | 栅格、按钮、模态框、字体图标 | `asset/app.css` + 自绘 SVG 图标 |
| jQuery 3.x | DOM 操作与 Ajax | 原生 DOM / `fetch` |
| jquery-confirm | 弹窗 | `asset/app.js` 内置 modal |
| clipboard.js | 复制 | `navigator.clipboard` + `execCommand` 兜底 |
| qrcode.js | 扫码分享 | 复制分享链接 |
| uppie | 拖拽上传 | 原生 drag & drop + `webkitGetAsEntry` |
| in18.js | 多语言 | 不做，界面为中文 |

服务端只使用 Go 标准库，无第三方模块依赖（见 `go.mod`）。
