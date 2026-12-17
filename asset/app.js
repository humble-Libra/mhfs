/*!
 * Mini File 前端主逻辑（本项目自有实现，不依赖任何第三方前端框架）
 *
 * 约定：
 * 1. 服务端返回的字符串（文件名、目录名、错误信息）只通过 textContent / value 写入，
 *    不做 HTML 字符串拼接，文件名里的标签不会被当成脚本执行。
 * 2. 路径在内存里保存解码后的分段数组：
 *    - query 参数用 encodeURIComponent（Go 侧会解码）；
 *    - multipart 表单字段发原文（multipart 不会解码，发编码串会找不到文件）。
 * 3. 链接逐段 encodeURIComponent，文件名里的 % # ? 不会破坏地址。
 */
(function () {
    "use strict";

    var API = "/mini-file/";
    var EDIT_MAX = 4 * 1024 * 1024;
    var LANG = document.documentElement.getAttribute("data-lang") === "en" ? "en" : "zh";
    var body = document.body;
    var maxAttr = body.getAttribute("data-max-upload");
    var maxMB = maxAttr == null ? 8192 : Number(maxAttr);
    // 0 表示不限制，不能再用一个固定上限兜底
    var MAX_UPLOAD = maxMB > 0 ? maxMB * 1024 * 1024 : Infinity;
    var FOLDER_ZIP = body.getAttribute("data-folder-zip") !== "false";
    var IMAGE_PREVIEW = body.getAttribute("data-image-preview") !== "false";
    var IS_ADMIN = body.getAttribute("data-admin") === "1";

    var ICON_KEYS = {
        folder: 1, file: 1, image: 1, audio: 1, video: 1, archive: 1,
        code: 1, pdf: 1, doc: 1, text: 1, sheet: 1, slide: 1,
        database: 1, font: 1, disk: 1, app: 1, binary: 1
    };
    var TEXT_EXT = [
        ".txt", ".csv", ".tsv", ".md", ".markdown", ".log", ".ini", ".conf", ".inf",
        ".h", ".hh", ".hpp", ".hxx", ".c", ".cpp", ".cxx", ".cc", ".m", ".mm",
        ".java", ".cs", ".pas", ".inc", ".go", ".rs", ".py", ".rb", ".pl", ".pm", ".lua",
        ".html", ".htm", ".css", ".js", ".json", ".jsm", ".xml", ".xhtml", ".xht",
        ".yaml", ".yml", ".toml", ".sh", ".bash", ".bat", ".cmd", ".ps1", ".sql", ".tex",
        ".nfo", ".mak"
    ];
    var VIDEO_EXT = [".mp4", ".webm", ".ogg", ".ogv", ".m4v", ".mov"];
    var IMAGE_EXT = [".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp", ".svg", ".ico", ".avif"];
    var AUDIO_EXT = [".mp3", ".wav", ".flac", ".aac", ".m4a", ".oga", ".opus"];
    var PDF_EXT = [".pdf"];

    // ---------------------------------------------------------------- 基础工具

    // 界面文案中英对照：键是中文原文，未收录的保持中文
    var EN = {
        "登录": "Sign in", "退出登录": "Sign out", "取消": "Cancel", "确定": "OK",
        "删除": "Delete", "重命名": "Rename", "在线编辑": "Edit", "下载": "Download",
        "关闭": "Close", "知道了": "Got it", "提示": "Notice", "请确认": "Confirm",
        "打包下载": "Download zip", "在线预览": "Preview", "分享链接": "Share link",
        "上传": "Upload", "完成": "done", "已取消": "cancelled", "上传失败": "upload failed",
        "新建文本": "New text", "新建目录": "New folder", "上传文件": "Upload files",
        "上传目录": "Upload folder", "当前目录": "This folder", "整台服务器": "Whole server",
        "这个目录还是空的": "This folder is empty", "没有匹配的文件": "No matching files",
        "加载失败，请稍后重试": "Failed to load, please retry",
        "没有访问该目录的权限": "No permission for this folder",
        "正在上传，请稍候…": "Uploading, please wait…",
        "取消上传": "Cancel upload", "图片": "Image", "视频": "Video", "音频": "Audio",
        "确定删除": "Delete", "吗？": "?", "新密码（至少 4 位）": "New password (min 4 chars)",
        "删除后将移入回收站。": "Deleted items will be moved to the recycle bin.",
        "此操作不可撤销。": "This cannot be undone.",
        "当前密码": "Current password", "密码已更新": "Password updated",
        "分享文件": "Share file", "有效期": "Expires in", "提取码（选填）": "Passcode (optional)",
        "生成链接": "Create link", "复制链接": "Copy link", "无需提取码": "No passcode needed",
        "复制": "Copy", "全选本页": "Select all on this page", "选择": "Select",
        "计算大小": "Calculate size", "计算中…": "Calculating…", "统计失败": "Failed",
        "统计失败，点击重试": "Failed, click to retry", "服务正忙，请稍后重试": "Server busy, retry later",
        "个文件": "files", "部分统计": "partial",
        "无权统计": "No permission", "文件夹": "Folder", "文件": "File",
        "批量下载": "Download all", "已选": "Selected", "项": "items",
        "取消选择": "Clear selection", "把文件拖进窗口即可上传": "Drag files here to upload"
    };

    function L(zh) {
        if (LANG !== "en") return zh;
        return EN[zh] || zh;
    }

    // 静态文案：HTML 里用 data-i18n="English" 标注，英文环境直接换掉
    function applyLang() {
        if (LANG !== "en" || !document.querySelectorAll) return;
        Array.prototype.forEach.call(document.querySelectorAll("[data-i18n]"), function (n) {
            n.textContent = n.getAttribute("data-i18n");
        });
        Array.prototype.forEach.call(document.querySelectorAll("[data-i18n-ph]"), function (n) {
            n.placeholder = n.getAttribute("data-i18n-ph");
        });
        Array.prototype.forEach.call(document.querySelectorAll("[data-i18n-title]"), function (n) {
            n.title = n.getAttribute("data-i18n-title");
        });
    }

    var SVG_NS = "http://www.w3.org/2000/svg";

    function el(tag, cls, text) {
        var n = document.createElement(tag);
        if (cls) n.className = cls;
        if (text != null) n.textContent = text;
        return n;
    }

    function icon(name, cls) {
        var s = document.createElementNS(SVG_NS, "svg");
        s.setAttribute("class", "icon" + (cls ? " " + cls : ""));
        s.setAttribute("aria-hidden", "true");
        var u = document.createElementNS(SVG_NS, "use");
        u.setAttribute("href", "#i-" + name);
        s.appendChild(u);
        return s;
    }

    function mount(parent, content) {
        if (content == null) return parent;
        if (Array.isArray(content)) {
            content.forEach(function (c) { mount(parent, c); });
            return parent;
        }
        if (typeof content === "string") {
            parent.appendChild(document.createTextNode(content));
            return parent;
        }
        parent.appendChild(content);
        return parent;
    }

    // 上传上限提示文案：优先用 GB/MB 整数，避免出现 “8G” 这种截断写法
    function uploadLimitText() {
        if (!isFinite(MAX_UPLOAD)) return "";
        var mb = MAX_UPLOAD / (1024 * 1024);
        if (mb >= 1024) return Math.round(mb / 1024 * 100) / 100 + " GB";
        return Math.round(mb * 100) / 100 + " MB";
    }

    function fmtSize(n) {
        if (!n || n <= 0) return "";
        var unit = ["B", "K", "M", "G", "T", "P", "E"];
        var i = Math.min(Math.floor(Math.log(n) / Math.log(1024)), unit.length - 1);
        var v = n / Math.pow(1024, i);
        return (i === 0 ? v : Math.round(v * 100) / 100) + unit[i];
    }

    function extOf(name) {
        var i = String(name).toLowerCase().lastIndexOf(".");
        return i < 0 ? "" : String(name).toLowerCase().slice(i);
    }

    function splitPath(p) {
        return String(p || "").split("/").filter(function (s) { return s !== ""; });
    }

    function decSeg(s) {
        try { return decodeURIComponent(s); } catch (e) { return s; }
    }

    function segsFromHash(h) {
        return splitPath(String(h || "").replace(/^#/, "")).map(decSeg);
    }

    function rawPath(segs) { return "/" + segs.join("/"); }

    function encPath(segs) { return "/" + segs.map(encodeURIComponent).join("/"); }

    function sharePath(segs) { return "/mini-file/shared" + encPath(segs); }

    function iconKey(k) {
        return ICON_KEYS[k] ? k : "file";
    }

    function isEditable(f) {
        return !!f && !f.dir && f.size <= EDIT_MAX &&
            f.mask.indexOf("W") >= 0 && TEXT_EXT.indexOf(extOf(f.name)) >= 0;
    }

    function isPlayable(f) {
        return !!f && !f.dir && f.mask.indexOf("R") >= 0 && VIDEO_EXT.indexOf(extOf(f.name)) >= 0;
    }

    // 页内预览类型：image / video / audio / pdf，其余返回空串
    function previewKind(f) {
        if (!f || f.dir || !f.mask || f.mask.indexOf("R") < 0) return "";
        var e = extOf(f.name);
        if (IMAGE_EXT.indexOf(e) >= 0) return IMAGE_PREVIEW ? "image" : "";
        if (VIDEO_EXT.indexOf(e) >= 0) return "video";
        if (AUDIO_EXT.indexOf(e) >= 0) return "audio";
        if (PDF_EXT.indexOf(e) >= 0) return "pdf";
        return "";
    }

    function previewURL(segs) {
        return API + "preview?filepath=" + encodeURIComponent(rawPath(segs));
    }

    // ---------------------------------------------------------------- 请求

    function request(url, opts) {
        opts = opts || {};
        opts.credentials = "same-origin";
        opts.headers = Object.assign({ "cache-control": "no-cache" }, opts.headers || {});
        return fetch(url, opts).then(function (res) {
            if (res.status === 401) {
                var e = new Error("unauthorized");
                e.status = 401;
                throw e;
            }
            if (!res.ok) {
                var err = new Error("http " + res.status);
                err.status = res.status;
                throw err;
            }
            var ct = res.headers.get("content-type") || "";
            return ct.indexOf("application/json") >= 0 ? res.json() : res.text();
        });
    }

    function postForm(url, fields) {
        var fd = new FormData();
        Object.keys(fields).forEach(function (k) { fd.append(k, fields[k]); });
        return request(url, { method: "POST", body: fd });
    }

    // ---------------------------------------------------------------- 弹窗

    var stack = [];

    document.addEventListener("keydown", function (e) {
        if (e.key !== "Escape" || !stack.length) return;
        var top = stack[stack.length - 1];
        if (top.dismissible) {
            e.preventDefault();
            top.close();
        }
    });

    function modal(opts) {
        opts = opts || {};
        var backdrop = el("div", "backdrop");
        var box = el("div", "modal" + (opts.wide ? " wide" : "") + (opts.preview ? " preview" : ""));
        box.setAttribute("role", "dialog");
        box.setAttribute("aria-modal", "true");

        var closed = false;
        function close() {
            if (closed) return;
            closed = true;
            if (backdrop.parentNode) backdrop.parentNode.removeChild(backdrop);
            var i = stack.indexOf(api);
            if (i >= 0) stack.splice(i, 1);
            if (opts.onClose) opts.onClose();
        }

        if (opts.title != null) {
            var head = el("div", "modal-head");
            head.appendChild(el("span", "", L(opts.title)));
            if (opts.dismissible !== false) {
                var x = el("button", "btn sm ghost");
                x.type = "button";
                x.title = "关闭";
                x.setAttribute("aria-label", "关闭");
                x.appendChild(icon("close"));
                x.addEventListener("click", close);
                head.appendChild(x);
            }
            box.appendChild(head);
        }

        var bodyEl = el("div", "modal-body");
        mount(bodyEl, opts.body);
        box.appendChild(bodyEl);

        var footEl = null;
        var buttons = [];
        if (opts.buttons && opts.buttons.length) {
            footEl = el("div", "modal-foot");
            opts.buttons.forEach(function (spec) {
                var b = el("button", "btn " + (spec.cls || ""), L(spec.text));
                b.type = "button";
                if (spec.hidden) b.style.display = "none";
                b.addEventListener("click", function () {
                    if (spec.onClick && spec.onClick(b) === false) return;
                    close();
                });
                footEl.appendChild(b);
                buttons.push(b);
            });
            box.appendChild(footEl);
        }

        backdrop.appendChild(box);
        document.body.appendChild(backdrop);

        var api = {
            close: close,
            body: bodyEl,
            box: box,
            footer: footEl,
            buttons: buttons,
            dismissible: opts.dismissible !== false
        };
        stack.push(api);

        if (opts.dismissible !== false) {
            backdrop.addEventListener("mousedown", function (e) {
                if (e.target === backdrop) close();
            });
        }
        var focusable = box.querySelector("input, textarea, button");
        if (focusable) setTimeout(function () { focusable.focus(); }, 30);
        return api;
    }

    // askBox 只有"知道了"；带 cancel 时是二次确认
    function askBox(msg, opts) {
        opts = opts || {};
        var resolve;
        var p = new Promise(function (r) { resolve = r; });
        var ok = {
            text: opts.okText || (opts.cancel ? "确定" : "知道了"),
            cls: opts.danger ? "danger" : "primary",
            onClick: function () { resolve(true); }
        };
        var buttons = opts.cancel
            ? [{ text: "取消", onClick: function () { resolve(false); } }, ok]
            : [ok];
        modal({
            title: opts.title,
            body: el("p", "", msg),
            buttons: buttons,
            onClose: function () { resolve(false); }
        });
        return p;
    }

    function alertBox(msg, title) {
        return askBox(msg, { title: title || "提示" });
    }

    function confirmBox(msg, opts) {
        opts = opts || {};
        return askBox(msg, {
            title: opts.title || "请确认",
            okText: opts.okText || "确定",
            danger: opts.danger,
            cancel: true
        });
    }

    function promptBox(opts) {
        opts = opts || {};
        return new Promise(function (resolve) {
            var input = el("input");
            input.type = "text";
            input.value = opts.value || "";
            input.maxLength = opts.maxLength || 200;
            var hint = el("div", "hint", "");
            var label = el("div", "field");
            label.appendChild(el("label", "", opts.label || ""));
            label.appendChild(input);
            label.appendChild(hint);

            var d = modal({
                title: opts.title || "",
                body: [label],
                buttons: [
                    { text: "取消", onClick: function () { resolve(null); } },
                    {
                        text: opts.okText || "确定", cls: "primary",
                        onClick: function () {
                            var v = input.value.trim();
                            if (!v) {
                                hint.textContent = "内容不能为空";
                                input.focus();
                                return false;
                            }
                            resolve(v);
                        }
                    }
                ],
                onClose: function () { resolve(null); }
            });
            input.addEventListener("keydown", function (e) {
                if (e.key === "Enter") {
                    e.preventDefault();
                    d.buttons[d.buttons.length - 1].click();
                }
            });
        });
    }

    function field(label, node) {
        var f = el("div", "field");
        f.appendChild(el("label", "", L(label)));
        f.appendChild(node);
        return f;
    }

    function textInput(type, value) {
        var i = el("input");
        i.type = type || "text";
        if (value != null) i.value = value;
        return i;
    }

    // formModal 统一的"表单 + 提示 + 主按钮"弹层。onOk 返回错误文案时保持打开，
    // 返回空则视为通过；关不关由调用方在异步成功后自己决定。
    function formModal(opts) {
        var hint = el("div", "hint", "");
        var d = modal({
            title: opts.title,
            wide: opts.wide,
            body: opts.fields.concat([hint]),
            buttons: [
                { text: "取消" },
                {
                    text: opts.okText || "确定", cls: "primary", hidden: opts.hidden,
                    onClick: function (btn) {
                        var err = opts.onOk(btn);
                        if (err) hint.textContent = err;
                        return false;
                    }
                }
            ]
        });
        return { d: d, hint: hint, ok: d.buttons[d.buttons.length - 1] };
    }

    // ---------------------------------------------------------------- 复制

    function legacyCopy(text) {
        var ta = el("textarea");
        ta.value = text;
        ta.style.position = "fixed";
        ta.style.top = "-1000px";
        ta.setAttribute("readonly", "");
        document.body.appendChild(ta);
        ta.select();
        var ok = false;
        try { ok = document.execCommand("copy"); } catch (e) { ok = false; }
        document.body.removeChild(ta);
        return ok;
    }

    function copyText(text) {
        if (navigator.clipboard && window.isSecureContext) {
            return navigator.clipboard.writeText(text).then(function () { return true; }, function () {
                return legacyCopy(text);
            });
        }
        return Promise.resolve(legacyCopy(text));
    }

    // ---------------------------------------------------------------- 主题

    var THEME_KEY = "mhfs-theme";

    function applyTheme(t) {
        var theme = t === "light" ? "light" : "dark";
        document.documentElement.setAttribute("data-theme", theme);
        if (dom.themeBtn) {
            dom.themeBtn.textContent = "";
            dom.themeBtn.appendChild(icon(theme === "dark" ? "sun" : "moon"));
            dom.themeBtn.title = theme === "dark" ? "切换到白天模式" : "切换到暗黑模式";
        }
        return theme;
    }

    function initTheme() {
        var saved = null;
        try { saved = localStorage.getItem(THEME_KEY); } catch (e) { saved = null; }
        applyTheme(saved === "dark" ? "dark" : "light");
    }

    function toggleTheme() {
        var next = document.documentElement.getAttribute("data-theme") === "dark" ? "light" : "dark";
        try { localStorage.setItem(THEME_KEY, next); } catch (e) { /* 忽略 */ }
        applyTheme(next);
    }

    // ---------------------------------------------------------------- 状态

    var state = {
        segs: [],
        files: [],
        allFiles: [],
        mask: "",
        virtualRoot: 0,
        keyword: "",
        mode: 1,
        limit: 200,
        sel: {},
        sort: { col: 0, dir: 1 }
    };

    var dom = {};

    // ---------------------------------------------------------------- 列表

    function showLoading() {
        dom.tbody.textContent = "";
        var tr = el("tr");
        var td = el("td");
        td.colSpan = 4;
        var box = el("div", "loading");
        box.appendChild(el("div", "spinner"));
        td.appendChild(box);
        tr.appendChild(td);
        dom.tbody.appendChild(tr);
    }

    function showEmpty(text) {
        dom.tbody.textContent = "";
        var tr = el("tr");
        var td = el("td", "empty", text);
        td.colSpan = 4;
        tr.appendChild(td);
        dom.tbody.appendChild(tr);
    }

    function highlight(container, name, keyword) {
        if (!keyword) {
            container.appendChild(document.createTextNode(name));
            return;
        }
        var hay = name.toLowerCase();
        var needle = keyword.toLowerCase();
        var from = 0;
        while (needle) {
            var at = hay.indexOf(needle, from);
            if (at < 0) break;
            container.appendChild(document.createTextNode(name.slice(from, at)));
            container.appendChild(el("span", "hit", name.slice(at, at + needle.length)));
            from = at + needle.length;
        }
        container.appendChild(document.createTextNode(name.slice(from)));
    }

    function opButton(kind, iconName, title, act, target) {
        var b = el("button", "btn sm " + kind);
        b.type = "button";
        b.title = L(title);
        b.setAttribute("aria-label", L(title));
        b.setAttribute("data-act", act);
        b.setAttribute("data-target", target == null ? "" : target);
        b.appendChild(icon(iconName));
        return b;
    }

    function linkButton(href, title, iconName, download) {
        var a = el("a", "btn sm ok");
        a.href = href;
        a.title = L(title);
        if (download) a.setAttribute("download", "");
        a.appendChild(icon(iconName));
        return a;
    }

    function rowFor(f) {
        var fileSegs = f.path ? splitPath(f.path) : state.segs.concat([f.name]);
        var kind = previewKind(f);
        var pRaw = rawPath(fileSegs);
        var isLink = !!(f.link && f.url);
        var tr = el("tr");
        if (f.dir) tr.setAttribute("data-dir", "1");
        // 排序键挂在 tr 上：applySort 用 tr[data-sort-*] 选择行
        tr.setAttribute("data-sort-name", f.name.toLowerCase());
        tr.setAttribute("data-sort-size", f.dir ? "-1" : String(f.size));
        tr.setAttribute("data-sort-time", f.modified || "");
        if (isLink) tr.setAttribute("data-link", "1");

        // 文件名
        var tdName = el("td", "col-name");
        var key = iconKey(f.icon);
        tdName.setAttribute("data-icon", key);
        var cell = el("div", "namecell");
        cell.appendChild(icon(key, "ficon"));
        var a = el("a");
        if (isLink) {
            a.href = f.url;
            a.target = "_blank";
            a.rel = "noopener noreferrer";
            a.title = f.url;
        } else {
            a.href = f.dir ? "#" + encPath(fileSegs) : (kind ? previewURL(fileSegs) : sharePath(fileSegs));
            a.target = f.dir ? "_self" : "_blank";
            a.rel = "noopener";
            a.title = f.name;
        }
        if (!isLink && kind) {
            a.setAttribute("data-preview", kind);
            a.addEventListener("click", function (e) {
                e.preventDefault();
                openPreview(f, fileSegs);
            });
        }
        highlight(a, f.name, state.keyword);
        cell.appendChild(a);
        // 备注（hfs.comments.txt / descript.ion / *.comment）
        if (f.note) {
            var note = el("span", "fnote", f.note);
            note.title = f.note;
            cell.appendChild(note);
        }
        // 命中次数（下载/预览统计）
        if (!f.dir && f.hits > 0) {
            var hits = el("span", "fhits", f.hits + " 次");
            hits.title = "下载/预览次数";
            cell.appendChild(hits);
        }
        // 多选：放在 DOM 末尾、用 CSS order 提到最前，避免打乱既有结构；链接节点不可选
        if (!isLink) {
            var pick = el("input", "pick");
            pick.type = "checkbox";
            pick.checked = !!state.sel[pRaw];
            pick.setAttribute("data-pick", pRaw);
            pick.title = "选择";
            cell.appendChild(pick);
        }
        tdName.appendChild(cell);
        tr.appendChild(tdName);

        // 大小（目录可按需计算）
        var tdSize = el("td", "col-size");
        if (isLink) {
            tdSize.textContent = "链接";
        } else if (f.dir) {
            if (f._size != null) {
                tdSize.textContent = fmtSize(f._size) + " · " + f._files + " " + L("个文件") + (f._trunc ? "（" + L("部分统计") + "）" : "");
            } else {
                var calc = el("span", "sizecalc", "计算大小");
                calc.setAttribute("data-stat", pRaw);
                tdSize.appendChild(calc);
            }
        } else {
            tdSize.textContent = fmtSize(f.size);
        }
        tr.appendChild(tdSize);

        // 时间
        var tdTime = el("td", "col-time");
        tdTime.textContent = f.modified || "";
        tr.appendChild(tdTime);

        // 操作
        var tdOps = el("td", "col-ops");
        var ops = el("div", "ops");
        if (isLink) {
            tdOps.appendChild(ops);
            tr.appendChild(tdOps);
            return tr;
        }

        if (f.dir && FOLDER_ZIP) {
            ops.appendChild(linkButton("/mini-file/downloaddir" + encPath(fileSegs) + ".zip", "打包下载", "package", true));
        }
        if (!f.dir) {
            ops.appendChild(linkButton(sharePath(fileSegs), "下载", "download", true));
        }
        if (kind) {
            var pv = opButton("", kind === "video" ? "play" : (kind === "audio" ? "audio" : (kind === "pdf" ? "pdf" : "image")), "在线预览");
            pv.addEventListener("click", function () { openPreview(f, fileSegs); });
            ops.appendChild(pv);
        }
        if (!f.dir && f.guestMask && f.guestMask.indexOf("R") >= 0) {
            var share = opButton("", "link", "分享链接", "share", sharePath(fileSegs));
            share.setAttribute("data-path", pRaw);
            ops.appendChild(share);
        }
        var canRename = f.dir ? f.mask.indexOf("D") >= 0 : f.mask.indexOf("W") >= 0;
        if (canRename) {
            ops.appendChild(opButton("warn", "rename", "重命名", "rename", pRaw));
        }
        if (isEditable(f)) {
            ops.appendChild(opButton("warn", "edit", "在线编辑", "edit", pRaw));
        }
        if (f.mask.indexOf("D") >= 0) {
            var del = opButton("danger", "trash", "删除", "delete", pRaw);
            del.setAttribute("data-dir", f.dir ? "1" : "0");
            ops.appendChild(del);
        }
        tdOps.appendChild(ops);
        tr.appendChild(tdOps);
        return tr;
    }

    function compareRows(a, b) {
        var ad = a.getAttribute("data-dir") === "1";
        var bd = b.getAttribute("data-dir") === "1";
        if (ad !== bd) return ad ? -1 : 1;
        var dir = state.sort.dir;
        if (state.sort.col === 1) {
            return (Number(a.getAttribute("data-sort-size") || 0) -
                Number(b.getAttribute("data-sort-size") || 0)) * dir;
        }
        var key = state.sort.col === 2 ? "data-sort-time" : "data-sort-name";
        var av = (a.getAttribute(key) || "").toLowerCase();
        var bv = (b.getAttribute(key) || "").toLowerCase();
        return (av < bv ? -1 : av > bv ? 1 : 0) * dir;
    }

    function applySort() {
        var rows = Array.prototype.slice.call(dom.tbody.querySelectorAll("tr[data-sort-name], tr[data-sort-size]"));
        rows.sort(compareRows);
        rows.forEach(function (r) { dom.tbody.appendChild(r); });

        Array.prototype.forEach.call(dom.table.tHead.rows[0].cells, function (th, i) {
            var old = th.querySelector(".caret");
            if (old) old.parentNode.removeChild(old);
            if (th.getAttribute("data-col") === String(state.sort.col)) {
                var c = el("span", "caret");
                c.appendChild(icon(state.sort.dir === 1 ? "up" : "down"));
                th.appendChild(c);
            }
        });
        try {
            localStorage.setItem("sortColumn", String(state.sort.col + 1));
            localStorage.setItem("sortDirectionClass", state.sort.dir === 1 ? "sort_asc" : "sort_desc");
        } catch (e) { /* 忽略 */ }
    }

    function render(files) {
        dom.tbody.textContent = "";
        if (!files.length) {
            showEmpty(state.keyword ? "没有匹配的文件" : "这个目录还是空的");
        } else {
            var frag = document.createDocumentFragment();
            files.forEach(function (f) { frag.appendChild(rowFor(f)); });
            dom.tbody.appendChild(frag);
            applySort();
        }
        var writable = state.mask.indexOf("W") >= 0 && state.virtualRoot === 0;
        dom.tools.style.display = writable ? "" : "none";
    }

    // sortFiles 按当前表头排序整个结果集，renderPage 只画前 limit 条
    function sortFiles() {
        var col = state.sort.col, dir = state.sort.dir;
        state.files.sort(function (a, b) {
            if (!!a.dir !== !!b.dir) return a.dir ? -1 : 1;
            var av, bv;
            if (col === 1) {
                av = a.size || 0;
                bv = b.size || 0;
            } else if (col === 2) {
                av = a.modified || "";
                bv = b.modified || "";
            } else {
                av = a.name.toLowerCase();
                bv = b.name.toLowerCase();
            }
            return (av < bv ? -1 : av > bv ? 1 : 0) * dir;
        });
    }

    function renderPage() {
        render(state.files.slice(0, state.limit));
        if (state.files.length <= state.limit) return;
        var tr = el("tr", "loadmore");
        var td = el("td");
        td.colSpan = 4;
        var b = el("button", "btn sm", "加载更多（还有 " + (state.files.length - state.limit) + " 项）");
        b.type = "button";
        b.addEventListener("click", function () {
            state.limit += 200;
            renderPage();
        });
        td.appendChild(b);
        tr.appendChild(td);
        dom.tbody.appendChild(tr);
    }

    // ---------------------------------------------------------------- 面包屑

    function renderCrumb() {
        dom.crumb.textContent = "";
        var segs = state.segs;
        var root = el("a", "", "根目录");
        root.href = "#/";

        if (!segs.length) {
            var here = el("span", "here", "根目录");
            dom.crumb.appendChild(here);
            return;
        }

        var back = el("a", "");
        back.href = "#" + encPath(segs.slice(0, -1));
        back.appendChild(icon("up"));
        back.appendChild(document.createTextNode(" 上一级"));
        dom.crumb.appendChild(back);
        dom.crumb.appendChild(el("span", "sep", "|"));
        dom.crumb.appendChild(root);

        segs.forEach(function (name, i) {
            var sep = el("span", "sep", "/");
            dom.crumb.appendChild(sep);
            if (i === segs.length - 1) {
                dom.crumb.appendChild(el("span", "here", name));
            } else {
                var a = el("a", "", name);
                a.href = "#" + encPath(segs.slice(0, i + 1));
                dom.crumb.appendChild(a);
            }
        });

        if (state.keyword && state.mode === 2) {
            dom.crumb.appendChild(el("span", "sep", "|"));
            dom.crumb.appendChild(el("span", "muted", "搜索：" + state.keyword));
        }
    }

    // ---------------------------------------------------------------- 列表 / 搜索

    function list() {
        state.segs = segsFromHash(location.hash);
        state.keyword = "";
        if (dom.searchText) dom.searchText.value = "";
        renderCrumb();
        showLoading();

        request(API + "files?filepath=" + encodeURIComponent(rawPath(state.segs))).then(function (data) {
            state.files = data.files || [];
            state.allFiles = state.files.slice();
            state.mask = data.currentMask || "";
            state.virtualRoot = data.virtualRoot || 0;
            state.limit = 200;
            state.sel = {};
            updateBatch();
            sortFiles();
            renderPage();
        }).catch(function (err) {
            state.mask = "";
            dom.tools.style.display = "none";
            if (err.status === 401) {
                authLost();
            } else if (err.status === 403) {
                showEmpty("没有访问该目录的权限");
            } else {
                showEmpty("加载失败，请稍后重试");
            }
        });
    }

    function searchLocal() {
        var kw = dom.searchText.value.trim();
        state.keyword = kw;
        renderCrumb();
        if (!kw) {
            state.files = state.allFiles.slice();
            state.limit = 200;
            sortFiles();
            renderPage();
            return;
        }
        var needle = kw.toLowerCase();
        state.files = state.allFiles.filter(function (f) {
            return f.name.toLowerCase().indexOf(needle) >= 0;
        });
        state.limit = 200;
        sortFiles();
        renderPage();
    }

    function searchGlobal() {
        var kw = dom.searchText.value.trim();
        state.keyword = kw;
        if (!kw) {
            list();
            return;
        }
        renderCrumb();
        showLoading();
        request(API + "search?str=" + encodeURIComponent(kw)).then(function (data) {
            state.mask = data.currentMask || "";
            state.files = data.files || [];
            state.limit = 200;
            renderPage();
        }).catch(function (err) {
            dom.tools.style.display = "none";
            if (err.status === 401) authLost();
            else showEmpty(err.status === 403 ? "没有搜索权限" : "搜索失败，请缩小范围后重试");
        });
    }

    // ---------------------------------------------------------------- 登录

    function setUser(name) {
        dom.userBtn.textContent = "";
        if (name) {
            dom.userBtn.appendChild(icon("user"));
            dom.userBtn.appendChild(document.createTextNode(" " + name));
        } else {
            dom.userBtn.appendChild(icon("user"));
            dom.userBtn.appendChild(document.createTextNode(" " + L("登录")));
        }
    }

    function authLost() {
        setUser(null);
        alertBox("登录状态已过期，请重新登录").then(openLogin);
    }

    function openLogin() {
        var user = textInput("text");
        user.autocomplete = "username";
        var pwd = textInput("password");
        pwd.autocomplete = "current-password";

        var fm = formModal({
            title: "登录",
            fields: [field("用户名", user), field("密码（免密账户留空）", pwd)],
            okText: "登录",
            onOk: function () {
                var name = user.value.trim();
                if (!name) {
                    user.focus();
                    return "请填写用户名";
                }
                postForm(API + "session", { user: name, pwd: pwd.value }).then(function () {
                    fm.d.close();
                    // “管理”入口是服务端按登录身份渲染的，登录后整页刷新才出现
                    location.reload();
                }).catch(function (err) {
                    fm.hint.textContent = err.status === 429 ? "失败次数太多，请稍后再试" : "用户名或密码不正确";
                });
                return "";
            }
        });
        pwd.addEventListener("keydown", function (e) {
            if (e.key === "Enter") {
                e.preventDefault();
                fm.ok.click();
            }
        });
    }

    function doLogout() {
        request(API + "session", { method: "DELETE" }).then(function () {
            // 与登录同理：整页刷新才会撤掉服务端渲染的“管理”入口
            location.reload();
        }).catch(function () {
            alertBox("退出登录失败，请稍后重试");
        });
    }

    // ---------------------------------------------------------------- 文件操作

    function deletePath(pRaw, isDir) {
        var name = splitPath(pRaw).pop() || pRaw;
        confirmBox("确定删除" + (isDir ? "目录" : "文件") + ' "' + name + '" 吗？' + (IS_ADMIN ? "" : "删除后将移入回收站。"), { danger: true, okText: "删除" })
            .then(function (ok) {
                if (!ok) return;
                var fd = new FormData();
                fd.append("filepath", pRaw);
                request(API + "rmfiles", { method: "DELETE", body: fd }).then(function () {
                    list();
                }).catch(function (err) {
                    if (err.status === 401) authLost();
                    else if (err.status === 403) alertBox("没有删除权限，或该目录里有被保护的文件");
                    else alertBox("删除失败，请稍后重试");
                });
            });
    }

    function renamePath(pRaw) {
        var segs = splitPath(pRaw);
        var base = segs.pop();
        promptBox({
            title: "重命名",
            label: "原名称：" + base + "　新名称：",
            value: base,
            okText: "重命名"
        }).then(function (name) {
            if (!name || name === base) return;
            if (name.indexOf("/") >= 0 || name.indexOf("\\") >= 0) {
                alertBox("名称里不能包含路径分隔符");
                return;
            }
            postForm(API + "rename", { old: pRaw, new: rawPath(segs.concat([name])) }).then(function () {
                list();
            }).catch(function (err) {
                if (err.status === 401) authLost();
                else if (err.status === 403) alertBox("没有重命名权限，或目标位置不可写");
                else if (err.status === 409) alertBox("目标名称已存在");
                else alertBox("重命名失败");
            });
        });
    }

    function createDir() {
        promptBox({ title: "新建目录", label: "目录名称", okText: "创建" }).then(function (name) {
            if (!name) return;
            if (name.indexOf("/") >= 0 || name.indexOf("\\") >= 0) {
                alertBox("名称里不能包含路径分隔符");
                return;
            }
            postForm(API + "newdir", { filepath: rawPath(state.segs.concat([name])) }).then(function () {
                list();
            }).catch(function (err) {
                if (err.status === 401) authLost();
                else alertBox("创建失败");
            });
        });
    }

    function createText() {
        var title = textInput("text");
        title.maxLength = 200;
        var text = el("textarea");
        text.rows = 8;

        var fm = formModal({
            title: "新建文本",
            wide: true,
            okText: "创建",
            fields: [field("文件名", title), field("内容", text)],
            onOk: function () {
                var name = title.value.trim();
                if (!name) {
                    title.focus();
                    return "请填写文件名";
                }
                if (!text.value) {
                    text.focus();
                    return "内容不能为空";
                }
                postForm(API + "newtext", {
                    filepath: rawPath(state.segs),
                    title: name,
                    text: text.value
                }).then(function () {
                    fm.d.close();
                    list();
                }).catch(function (err) {
                    fm.hint.textContent = err.status === 403 ? "没有写入权限" : "创建失败，文件名可能已存在";
                });
                return "";
            }
        });
    }

    // ---------------------------------------------------------------- 在线编辑

    function editFile(pRaw) {
        var segs = splitPath(pRaw);
        var name = segs[segs.length - 1];
        var ta = el("textarea");
        ta.rows = 18;
        ta.spellcheck = false;
        ta.value = "加载中…";
        ta.disabled = true;

        var fm = formModal({
            title: name,
            wide: true,
            okText: "保存",
            hidden: true,
            fields: [ta],
            onOk: function (btn) {
                btn.disabled = true;
                postForm(API + "updatetext", {
                    filepath: rawPath(segs.slice(0, -1)),
                    filename: name,
                    text: ta.value
                }).then(function () {
                    btn.disabled = false;
                    fm.d.close();
                    list();
                }).catch(function (err) {
                    btn.disabled = false;
                    fm.hint.textContent = err.status === 403 ? "没有写入权限" : "保存失败";
                });
                return "";
            }
        });

        fetch(sharePath(segs) + "?t=" + Date.now(), { credentials: "same-origin" })
            .then(function (res) {
                if (!res.ok) {
                    var e = new Error("http " + res.status);
                    e.status = res.status;
                    throw e;
                }
                var ct = (res.headers.get("content-type") || "").toLowerCase();
                if (ct.indexOf("text/") !== 0) {
                    var e2 = new Error("not text");
                    e2.status = 415;
                    throw e2;
                }
                return res.text();
            })
            .then(function (text) {
                ta.value = text;
                ta.disabled = false;
                fm.ok.style.display = "";
                ta.focus();
            })
            .catch(function (err) {
                ta.value = "";
                fm.hint.textContent = err.status === 415 ? "该文件不是文本，无法在线编辑" : "读取失败";
            });
    }

    // ---------------------------------------------------------------- 页内预览

    // 图片/视频/音频/PDF 都在当前页面弹层里看，不跳新标签页
    function openPreview(f, segs) {
        var kind = previewKind(f);
        if (!kind) return null;
        var src = previewURL(segs);
        var media;
        if (kind === "image") {
            media = el("img", "preview-img");
            media.alt = f.name;
            media.src = src;
        } else if (kind === "video") {
            media = el("video", "preview-media");
            media.controls = true;
            media.autoplay = true;
            media.setAttribute("playsinline", "");
            media.src = src;
        } else if (kind === "audio") {
            media = el("audio", "preview-audio");
            media.controls = true;
            media.autoplay = true;
            media.src = src;
        } else {
            media = el("iframe", "preview-frame");
            media.title = f.name;
            media.src = src;
        }

        var hint = el("div", "hint", "");
        media.addEventListener("error", function () {
            hint.textContent = "无法预览该文件，可以直接下载后查看";
        });

        var meta = el("div", "preview-meta");
        var info = [];
        if (f.size) info.push(fmtSize(f.size));
        if (f.modified) info.push(f.modified);
        meta.appendChild(el("span", "muted", info.join(" · ")));
        var dl = el("a", "btn sm primary", "下载");
        dl.href = sharePath(segs);
        dl.setAttribute("download", "");
        meta.appendChild(dl);

        var box = el("div", "preview-box");
        box.appendChild(media);
        box.appendChild(hint);
        box.appendChild(meta);

        return modal({
            title: f.name,
            wide: true,
            preview: true,
            body: box,
            buttons: [{ text: "关闭" }],
            onClose: function () {
                if (media.pause) { try { media.pause(); } catch (e) { /* 忽略 */ } }
                media.removeAttribute("src");
                if (kind === "video" || kind === "audio") {
                    try { media.load(); } catch (e) { /* 忽略 */ }
                }
            }
        });
    }

    // ---------------------------------------------------------------- 分享链接

    function shareFile(url, pRaw) {
        var abs = url.indexOf("http") === 0 ? url : location.origin + url;
        var input = textInput("text", abs);
        input.readOnly = true;

        if (!authUser() || !pRaw) {
            showShareResult(abs, "");
            return;
        }

        var ttl = el("select");
        [["1", "1 小时"], ["24", "1 天"], ["168", "7 天"], ["0", "永久有效"]].forEach(function (o) {
            var op = el("option", "", o[1]);
            op.value = o[0];
            ttl.appendChild(op);
        });
        var code = textInput("text");
        code.placeholder = "可留空";
        code.maxLength = 8;

        var fm = formModal({
            title: "分享文件",
            fields: [field("有效期", ttl), field("提取码（选填）", code)],
            okText: "生成链接",
            onOk: function () {
                postForm(API + "share", {
                    filepath: pRaw,
                    ttl: ttl.value,
                    code: code.value.trim()
                }).then(function (d) {
                    fm.d.close();
                    showShareResult(d.url, code.value.trim());
                }).catch(function (err) {
                    fm.hint.textContent = err.status === 403 ? "没有该文件的分享权限" : "生成失败（" + err.status + "）";
                });
                return "";
            }
        });
    }

    function showShareResult(abs, code) {
        var input = textInput("text", abs);
        input.readOnly = true;
        var body = [
            field("任何人拿到这个链接都可以访问", input),
            el("div", "muted", code ? "提取码：" + code + "（链接里不含提取码，请单独告知对方）" : "无需提取码")
        ];
        var d = modal({
            title: "分享链接",
            body: body,
            buttons: [
                { text: "关闭" },
                {
                    text: "复制链接", cls: "primary", onClick: function () {
                        copyText(abs).then(function (ok) {
                            if (!ok) alertBox("复制失败，请手动选中地址");
                            d.close();
                        });
                        return false;
                    }
                }
            ]
        });
    }

    // ---------------------------------------------------------------- 账户

    function openAccount() {
        var user = authUser();
        var oldPwd = textInput("password");
        oldPwd.autocomplete = "current-password";
        var newPwd = textInput("password");
        newPwd.autocomplete = "new-password";

        var fm = formModal({
            title: "账户：" + user,
            fields: [field("当前密码", oldPwd), field("新密码（至少 4 位）", newPwd)],
            okText: "修改密码",
            onOk: function () {
                var np = newPwd.value;
                if (np.length < 4) return "新密码至少 4 位";
                postForm(API + "password", { old: oldPwd.value, new: np }).then(function () {
                    fm.d.close();
                    alertBox("密码已更新");
                }).catch(function (err) {
                    fm.hint.textContent = err.status === 403 ? "当前密码不正确" : "修改失败（" + err.status + "）";
                });
                return "";
            }
        });
        var extra = el("button", "btn sm danger", "退出登录");
        extra.type = "button";
        extra.style.marginRight = "auto";
        extra.addEventListener("click", function () {
            fm.d.close();
            confirmBox("确定退出登录吗？").then(function (ok) { if (ok) doLogout(); });
        });
        fm.d.footer.insertBefore(extra, fm.d.footer.firstChild);
    }

    // ---------------------------------------------------------------- 批量操作

    function updateBatch() {
        var n = Object.keys(state.sel).length;
        if (dom.batchCount) dom.batchCount.textContent = String(n);
        if (dom.batchbar) dom.batchbar.hidden = n === 0;
        if (dom.checkAll) {
            var boxes = dom.tbody.querySelectorAll ? dom.tbody.querySelectorAll("input[data-pick]") : [];
            var all = boxes.length > 0;
            Array.prototype.forEach.call(boxes, function (cb) { if (!cb.checked) all = false; });
            dom.checkAll.checked = all;
        }
    }

    function postDownloadZip(paths) {
        var form = el("form");
        form.method = "POST";
        form.action = API + "downloadzip";
        form.style.display = "none";
        paths.forEach(function (p) {
            var i = el("input");
            i.type = "hidden";
            i.name = "paths";
            i.value = p;
            form.appendChild(i);
        });
        document.body.appendChild(form);
        form.submit();
        setTimeout(function () { if (form.parentNode) form.parentNode.removeChild(form); }, 2000);
    }

    function deleteMany(paths) {
        var bad = 0;
        var chain = Promise.resolve();
        paths.forEach(function (p) {
            chain = chain.then(function () {
                var fd = new FormData();
                fd.append("filepath", p);
                return request(API + "rmfiles", { method: "DELETE", body: fd }).catch(function () { bad++; });
            });
        });
        chain.then(function () {
            state.sel = {};
            if (bad) alertBox(bad + " 项删除失败（可能没有权限或被保护）");
            list();
        });
    }

    function calcDirSize(node) {
        if (node.getAttribute("data-busy")) return;
        node.setAttribute("data-busy", "1");
        var p = node.getAttribute("data-stat");
        node.textContent = L("计算中…");
        request(API + "stat?filepath=" + encodeURIComponent(p)).then(function (d) {
            var f = null;
            state.files.forEach(function (x) { if (rawPath(x.path ? splitPath(x.path) : state.segs.concat([x.name])) === p) f = x; });
            if (f) {
                f._size = d.size || 0;
                f._files = d.files || 0;
                f._trunc = !!d.truncated;
            }
            node.textContent = fmtSize(d.size || 0) + " · " + (d.files || 0) + " " + L("个文件") + (d.truncated ? "（" + L("部分统计") + "）" : "");
        }).catch(function (err) {
            // 失败后恢复成可点击状态，否则这个格子就永久停在错误文案上
            node.removeAttribute("data-busy");
            node.textContent = err.status === 429 ? L("服务正忙，请稍后重试") : L("统计失败，点击重试");
        });
    }

    // ---------------------------------------------------------------- 上传

    var up = (function () {
        var xhrs = [];
        var dlg = null;
        var pending = 0;

        function ensure() {
            if (dlg) return;
            dlg = modal({
                title: "上传",
                wide: true,
                dismissible: false,
                body: [el("div", "muted", "正在上传，请稍候…")],
                buttons: [{ text: "取消上传", onClick: function () { abortAll(); } }]
            });
        }

        function addRow(name, size) {
            ensure();
            var row = el("div", "uprow");
            var line = el("div", "upline");
            line.appendChild(el("b", "", name));
            if (size) line.appendChild(el("span", "", size));
            var pct = el("em", "", "0%");
            line.appendChild(pct);
            row.appendChild(line);
            var track = el("div", "track");
            var bar = el("div", "bar");
            track.appendChild(bar);
            row.appendChild(track);
            dlg.body.appendChild(row);
            pending++;

            var settled = false;
            function finish(text, cls) {
                if (settled) return;
                settled = true;
                pending--;
                pct.textContent = text;
                bar.className = "bar " + (cls || "");
                bar.style.width = "100%";
                maybeClose();
            }
            return {
                set: function (ratio) {
                    if (settled) return;
                    var v = Math.max(0, Math.min(100, Math.round(ratio * 100)));
                    bar.style.width = v + "%";
                    pct.textContent = v + "%";
                },
                ok: function () { finish("完成", "ok"); },
                fail: function (msg) { finish(msg, "bad"); }
            };
        }

        function maybeClose() {
            if (pending > 0 || !dlg) return;
            setTimeout(function () {
                if (pending === 0 && dlg) {
                    dlg.close();
                    dlg = null;
                }
            }, 1200);
        }

        function track(xhr) { xhrs.push(xhr); return xhr; }

        function abortAll() {
            xhrs.forEach(function (x) { try { x.abort(); } catch (e) { /* 忽略 */ } });
            xhrs = [];
            if (dlg) {
                dlg.close();
                dlg = null;
            }
        }

        return { addRow: addRow, track: track, abortAll: abortAll };
    })();

    function exist(pathRaw) {
        return request(API + "exist?file=" + encodeURIComponent(pathRaw)).then(function () {
            return true;
        }).catch(function (err) {
            if (err.status === 404) return false;
            throw err;
        });
    }

    function uploadOne(file, folderSegs) {
        var folder = rawPath(folderSegs);
        var row = up.addRow(file.name, fmtSize(file.size));
        if (file.size > MAX_UPLOAD) {
            row.fail("超过大小上限（最大 " + uploadLimitText() + "）");
            return Promise.resolve("too-large");
        }
        return exist(folder + "/" + file.name).then(function (found) {
            if (found) {
                row.fail("已存在，已跳过");
                return "exist";
            }
            return new Promise(function (resolve) {
                function send(retriesLeft) {
                    var fd = new FormData();
                    fd.append("folder", folder);
                    fd.append("file", file, file.name);
                    var xhr = up.track(new XMLHttpRequest());
                    xhr.open("POST", API + "upload");
                    xhr.upload.onprogress = function (e) {
                        if (e.lengthComputable) row.set(e.loaded / e.total);
                    };
                    xhr.onload = function () {
                        if (xhr.status === 201) { row.ok(); resolve("ok"); }
                        else if (xhr.status === 403) { row.fail("没有上传权限"); resolve("denied"); }
                        else if (xhr.status === 413) {
                            var limit = uploadLimitText();
                            row.fail(limit ? "文件过大（上限 " + limit + "）" : "文件过大");
                            resolve("too-large");
                        }
                        else if (retriesLeft > 0) { row.set(0); send(retriesLeft - 1); }
                        else { row.fail("上传失败"); resolve("error"); }
                    };
                    xhr.onerror = function () {
                        if (retriesLeft > 0) { row.set(0); send(retriesLeft - 1); }
                        else { row.fail("上传失败"); resolve("error"); }
                    };
                    xhr.onabort = function () { row.fail("已取消"); resolve("abort"); };
                    xhr.send(fd);
                }
                send(1);
            });
        }).catch(function () {
            row.fail("上传失败");
            return "error";
        });
    }

    function uploadList(items) {
        if (!items.length) return;
        if (state.mask.indexOf("W") < 0) {
            alertBox("当前目录没有上传权限");
            return;
        }
        var folder = state.segs.slice();
        var idx = 0;
        var running = 0;
        // 并发 2 个，避免大批文件时排队过久，又不至于把连接打满
        return new Promise(function (done) {
            function next() {
                if (idx >= items.length && running === 0) { done(); return; }
                while (running < 2 && idx < items.length) {
                    start(items[idx++]);
                }
            }
            function start(item) {
                running++;
                uploadOne(item.file, folder.concat(item.dir)).then(function () {
                    running--;
                    next();
                });
            }
            next();
        }).then(list);
    }

    // 拖拽：优先用 webkitGetAsEntry 展开目录，拿不到就退化成普通文件列表
    function collectDrop(dt) {
        var items = dt.items;
        if (items && items.length && items[0].webkitGetAsEntry) {
            var roots = [];
            for (var i = 0; i < items.length; i++) {
                var en = items[i].webkitGetAsEntry && items[i].webkitGetAsEntry();
                if (en) roots.push(walkEntry(en, []));
            }
            if (roots.length) {
                return Promise.all(roots).then(function (chunks) {
                    var out = [];
                    chunks.forEach(function (c) { out = out.concat(c); });
                    return out;
                });
            }
        }
        var files = [];
        for (var j = 0; j < dt.files.length; j++) {
            files.push({ file: dt.files[j], dir: [] });
        }
        return Promise.resolve(files);
    }

    function walkEntry(entry, dirSegs) {
        if (!entry) return Promise.resolve([]);
        if (entry.isFile) {
            return new Promise(function (resolve) {
                entry.file(function (f) {
                    resolve([{ file: f, dir: dirSegs }]);
                }, function () { resolve([]); });
            });
        }
        return new Promise(function (resolve) {
            var reader = entry.createReader();
            var all = [];
            function readMore() {
                reader.readEntries(function (ents) {
                    if (!ents.length) {
                        Promise.all(all.map(function (e) {
                            return walkEntry(e, dirSegs.concat([entry.name]));
                        })).then(function (chunks) {
                            var out = [];
                            chunks.forEach(function (c) { out = out.concat(c); });
                            resolve(out);
                        });
                        return;
                    }
                    for (var i = 0; i < ents.length; i++) all.push(ents[i]);
                    readMore();
                }, function () { resolve([]); });
            }
            readMore();
        });
    }

    // ---------------------------------------------------------------- 事件

    function bind() {
        window.addEventListener("hashchange", list);

        dom.searchMode.addEventListener("change", function () {
            state.mode = this.value === "2" ? 2 : 1;
            if (state.keyword) {
                if (state.mode === 2) searchGlobal();
                else searchLocal();
            }
        });

        dom.searchText.addEventListener("input", function () {
            if (state.mode === 2) return; // 全站搜索按回车，避免每敲一个字就扫盘
            searchLocal();
        });

        dom.searchText.addEventListener("keydown", function (e) {
            if (e.key === "Enter") {
                e.preventDefault();
                searchGlobal();
            } else if (e.key === "Escape") {
                this.value = "";
                list();
            }
        });

        dom.uploadFileInput.addEventListener("change", function () {
            var files = Array.prototype.slice.call(this.files || []).map(function (f) {
                return { file: f, dir: [] };
            });
            this.value = "";
            uploadList(files);
        });

        dom.uploadDirInput.addEventListener("change", function () {
            var files = Array.prototype.slice.call(this.files || []).map(function (f) {
                var rel = splitPath(f.webkitRelativePath || f.name);
                rel.pop();
                return { file: f, dir: rel };
            });
            this.value = "";
            uploadList(files);
        });

        dom.createTextBtn.addEventListener("click", createText);
        dom.createDirBtn.addEventListener("click", createDir);
        dom.themeBtn.addEventListener("click", toggleTheme);

        dom.userBtn.addEventListener("click", function () {
            if (!authUser()) openLogin();
            else openAccount();
        });

        dom.table.tHead.addEventListener("click", function (e) {
            var th = e.target.closest("th");
            if (!th || th.className.indexOf("no-sort") >= 0) return;
            var col = Number(th.getAttribute("data-col"));
            if (state.sort.col === col) state.sort.dir = -state.sort.dir;
            else { state.sort.col = col; state.sort.dir = 1; }
            sortFiles();
            renderPage();
        });

        if (dom.checkAll) {
            dom.checkAll.addEventListener("change", function () {
                var on = dom.checkAll.checked;
                Array.prototype.forEach.call(dom.tbody.querySelectorAll("input[data-pick]"), function (cb) {
                    cb.checked = on;
                    var p = cb.getAttribute("data-pick");
                    if (on) state.sel[p] = true;
                    else delete state.sel[p];
                });
                updateBatch();
            });
        }

        dom.tbody.addEventListener("click", function (e) {
            var calc = e.target.closest("span[data-stat]");
            if (calc) {
                calcDirSize(calc);
                return;
            }
            var btn = e.target.closest("button[data-act]");
            if (!btn) return;
            e.preventDefault();
            var act = btn.getAttribute("data-act");
            var target = btn.getAttribute("data-target") || "";
            if (act === "delete") deletePath(target, btn.getAttribute("data-dir") === "1");
            else if (act === "rename") renamePath(target);
            else if (act === "edit") editFile(target);
            else if (act === "share") shareFile(target, btn.getAttribute("data-path") || "");
        });

        dom.tbody.addEventListener("change", function (e) {
            var cb = e.target.closest ? e.target.closest("input[data-pick]") : null;
            if (!cb) return;
            var p = cb.getAttribute("data-pick");
            if (cb.checked) state.sel[p] = true;
            else delete state.sel[p];
            updateBatch();
        });

        if (dom.batchDownload) {
            dom.batchDownload.addEventListener("click", function () {
                var paths = Object.keys(state.sel);
                if (!paths.length) return;
                if (!confirmBox || !dom.batchDownload) return;
                postDownloadZip(paths);
            });
        }
        if (dom.batchDelete) {
            dom.batchDelete.addEventListener("click", function () {
                var paths = Object.keys(state.sel);
                if (!paths.length) return;
                confirmBox("确定删除选中的 " + paths.length + " 项？" + (IS_ADMIN ? "此操作不可撤销。" : "删除后将移入回收站。")).then(function (ok) {
                    if (!ok) return;
                    deleteMany(paths);
                });
            });
        }
        if (dom.batchClear) {
            dom.batchClear.addEventListener("click", function () {
                state.sel = {};
                Array.prototype.forEach.call(dom.tbody.querySelectorAll("input[data-pick]"), function (cb) {
                    cb.checked = false;
                });
                if (dom.checkAll) dom.checkAll.checked = false;
                updateBatch();
            });
        }

        if (dom.welcomeClose) {
            dom.welcomeClose.addEventListener("click", function () {
                try { localStorage.setItem("welcomeClosed", "1"); } catch (e) { /* 忽略 */ }
                dom.welcome.parentNode.removeChild(dom.welcome);
            });
        }
        if (dom.welcomeCopy) {
            dom.welcomeCopy.addEventListener("click", function () {
                copyText(location.origin + location.pathname);
            });
        }

        // 粘贴上传：直接贴截图/文件
        document.addEventListener("paste", function (e) {
            var cd = e.clipboardData;
            if (!cd || !cd.files || !cd.files.length) return;
            if (state.mask.indexOf("W") < 0 || state.virtualRoot !== 0) return;
            e.preventDefault();
            uploadList(Array.prototype.slice.call(cd.files).map(function (f) {
                return { file: f, dir: [] };
            }));
        });

        // 拖拽上传
        ["dragenter", "dragover"].forEach(function (t) {
            document.addEventListener(t, function (e) {
                e.preventDefault();
                document.body.classList.add("dragging");
            });
        });
        ["dragleave", "drop"].forEach(function (t) {
            document.addEventListener(t, function (e) {
                e.preventDefault();
                if (t === "dragleave" && e.target !== document.documentElement) return;
                document.body.classList.remove("dragging");
            });
        });
        document.addEventListener("drop", function (e) {
            if (!e.dataTransfer) return;
            collectDrop(e.dataTransfer).then(uploadList);
        });
    }

    // ---------------------------------------------------------------- 启动

    var DOM_IDS = {
        tbody: "filelist", table: "table", crumb: "breadcrumb", tools: "tools",
        searchText: "searchText", searchMode: "searchMode", userBtn: "userBtn",
        themeBtn: "themeBtn", uploadFileInput: "uploadFileInput",
        uploadDirInput: "uploadDirInput", createTextBtn: "createTextBtn",
        createDirBtn: "createDirBtn",
        batchbar: "batchbar", batchCount: "batchCount", batchDownload: "batchDownload",
        batchDelete: "batchDelete", batchClear: "batchClear", checkAll: "checkAll",
        welcome: "welcome", welcomeClose: "welcomeClose", welcomeCopy: "welcomeCopy"
    };

    function boot() {
        Object.keys(DOM_IDS).forEach(function (k) { dom[k] = document.getElementById(DOM_IDS[k]); });

        // 欢迎卡只对首次使用展示，关掉后记住
        if (dom.welcome) {
            var closed = "";
            try { closed = localStorage.getItem("welcomeClosed") || ""; } catch (e) { closed = ""; }
            if (closed && dom.welcome.parentNode) dom.welcome.parentNode.removeChild(dom.welcome);
        }

        try {
            var col = parseInt(localStorage.getItem("sortColumn"), 10);
            if (col >= 1 && col <= 3) state.sort.col = col - 1;
            if (localStorage.getItem("sortDirectionClass") === "sort_desc") state.sort.dir = -1;
            state.mode = localStorage.getItem("searchMode") === "2" ? 2 : 1;
        } catch (e) { /* 忽略 */ }

        if (state.mode === 2) dom.searchMode.value = "2";

        if (!("webkitdirectory" in document.createElement("input"))) {
            var dirLabel = document.getElementById("uploadDirBtn");
            if (dirLabel) dirLabel.style.display = "none";
        }

        applyLang();
        initTheme();
        setUser(authUser());
        bind();
        list();
    }

    // 登录身份以服务端渲染为准：cookie 里的名字可能早已失效（重启/改密/删号），
    // 拿它当登录态会出现“显示 admin 但没有管理入口”的错觉
    function authUser() {
        var d = document.body && document.body.dataset;
        return (d && d.user) || "";
    }

    function readCookie(name) {
        var m = document.cookie.match(new RegExp("(?:^|; )" + name + "=([^;]*)"));
        return m ? m[1] : "";
    }

    if (document.readyState === "loading") {
        document.addEventListener("DOMContentLoaded", boot);
    } else {
        boot();
    }

    // 供测试使用（不影响页面行为）
    window.MHFS = {
        list: list,
        _internals: {
            fmtSize: fmtSize,
            uploadLimitText: uploadLimitText,
            extOf: extOf,
            splitPath: splitPath,
            rawPath: rawPath,
            encPath: encPath,
            segsFromHash: segsFromHash,
            isEditable: isEditable,
            isPlayable: isPlayable,
            previewKind: previewKind,
            previewURL: previewURL,
            openPreview: openPreview,
            iconKey: iconKey,
            rowFor: rowFor,
            render: render,
            uploadOne: uploadOne,
            editFile: editFile,
            applyTheme: applyTheme,
            state: state,
            __setDom: function (d) { dom = d; },
            __setState: function (s) {
                Object.keys(s).forEach(function (k) { state[k] = s[k]; });
            }
        }
    };
})();
