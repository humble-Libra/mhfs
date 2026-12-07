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
    var body = document.body;
    var maxMB = Number(body.getAttribute("data-max-upload"));
    var MAX_UPLOAD = (maxMB > 0 ? maxMB : 2048) * 1024 * 1024;
    var FOLDER_ZIP = body.getAttribute("data-folder-zip") !== "false";
    var IMAGE_PREVIEW = body.getAttribute("data-image-preview") !== "false";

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
            head.appendChild(el("span", "", opts.title));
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
                var b = el("button", "btn " + (spec.cls || ""), spec.text);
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

    function alertBox(msg, title) {
        return new Promise(function (resolve) {
            modal({
                title: title || "提示",
                body: el("p", "", msg),
                buttons: [{ text: "知道了", cls: "primary", onClick: function () { resolve(true); } }],
                onClose: function () { resolve(false); }
            });
        });
    }

    function confirmBox(msg, opts) {
        opts = opts || {};
        return new Promise(function (resolve) {
            modal({
                title: opts.title || "请确认",
                body: el("p", "", msg),
                buttons: [
                    { text: "取消", onClick: function () { resolve(false); } },
                    { text: opts.okText || "确定", cls: opts.danger ? "danger" : "primary", onClick: function () { resolve(true); } }
                ],
                onClose: function () { resolve(false); }
            });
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
        applyTheme(saved === "light" ? "light" : "dark");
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
        mask: "",
        virtualRoot: 0,
        keyword: "",
        mode: 1,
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
        b.title = title;
        b.setAttribute("aria-label", title);
        b.setAttribute("data-act", act);
        b.setAttribute("data-target", target == null ? "" : target);
        b.appendChild(icon(iconName));
        return b;
    }

    function rowFor(f) {
        var fileSegs = f.path ? splitPath(f.path) : state.segs.concat([f.name]);
        var kind = previewKind(f);
        var tr = el("tr");
        if (f.dir) tr.setAttribute("data-dir", "1");
        // 排序键挂在 tr 上：applySort 用 tr[data-sort-*] 选择行
        tr.setAttribute("data-sort-name", f.name.toLowerCase());
        tr.setAttribute("data-sort-size", f.dir ? "-1" : String(f.size));
        tr.setAttribute("data-sort-time", f.modified || "");

        // 文件名
        var tdName = el("td", "col-name");
        var key = iconKey(f.icon);
        tdName.setAttribute("data-icon", key);
        var cell = el("div", "namecell");
        cell.appendChild(icon(key, "ficon"));
        var a = el("a");
        a.href = f.dir ? "#" + encPath(fileSegs) : (kind ? previewURL(fileSegs) : sharePath(fileSegs));
        a.target = f.dir ? "_self" : "_blank";
        a.rel = "noopener";
        a.title = f.name;
        if (kind) {
            a.setAttribute("data-preview", kind);
            a.addEventListener("click", function (e) {
                e.preventDefault();
                openPreview(f, fileSegs);
            });
        }
        highlight(a, f.name, state.keyword);
        cell.appendChild(a);
        tdName.appendChild(cell);
        tr.appendChild(tdName);

        // 大小
        var tdSize = el("td", "col-size");
        tdSize.textContent = f.dir ? "—" : fmtSize(f.size);
        tr.appendChild(tdSize);

        // 时间
        var tdTime = el("td", "col-time");
        tdTime.textContent = f.modified || "";
        tr.appendChild(tdTime);

        // 操作
        var tdOps = el("td", "col-ops");
        var ops = el("div", "ops");
        var pRaw = rawPath(fileSegs);

        if (f.dir && FOLDER_ZIP) {
            var zip = el("a", "btn sm ok");
            zip.href = "/mini-file/downloaddir" + encPath(fileSegs) + ".zip";
            zip.title = "打包下载";
            zip.setAttribute("download", "");
            zip.appendChild(icon("package"));
            ops.appendChild(zip);
        }
        if (!f.dir) {
            var dl = el("a", "btn sm ok");
            dl.href = sharePath(fileSegs);
            dl.title = "下载";
            dl.setAttribute("download", "");
            dl.appendChild(icon("download"));
            ops.appendChild(dl);
        }
        if (kind) {
            var pv = opButton("", kind === "video" ? "play" : (kind === "audio" ? "audio" : (kind === "pdf" ? "pdf" : "image")), "在线预览");
            pv.addEventListener("click", function () { openPreview(f, fileSegs); });
            ops.appendChild(pv);
        }
        if (!f.dir && f.guestMask && f.guestMask.indexOf("R") >= 0) {
            ops.appendChild(opButton("", "link", "复制分享链接", "share", sharePath(fileSegs)));
        }
        if (!f.dir && f.mask.indexOf("W") >= 0) {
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
            state.mask = data.currentMask || "";
            state.virtualRoot = data.virtualRoot || 0;
            render(state.files);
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
            render(state.files);
            return;
        }
        var needle = kw.toLowerCase();
        render(state.files.filter(function (f) {
            return f.name.toLowerCase().indexOf(needle) >= 0;
        }));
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
            render(data.files || []);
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
            dom.userBtn.appendChild(document.createTextNode(" 登录"));
        }
    }

    function authLost() {
        setUser(null);
        alertBox("登录状态已过期，请重新登录").then(openLogin);
    }

    function openLogin() {
        var user = el("input");
        user.type = "text";
        user.autocomplete = "username";
        var pwd = el("input");
        pwd.type = "password";
        pwd.autocomplete = "current-password";
        var hint = el("div", "hint", "");

        var fu = el("div", "field");
        fu.appendChild(el("label", "", "用户名"));
        fu.appendChild(user);
        var fp = el("div", "field");
        fp.appendChild(el("label", "", "密码（免密账户留空）"));
        fp.appendChild(pwd);

        var d = modal({
            title: "登录",
            body: [fu, fp, hint],
            buttons: [
                { text: "取消" },
                {
                    text: "登录", cls: "primary",
                    onClick: function () {
                        var name = user.value.trim();
                        if (!name) {
                            hint.textContent = "请填写用户名";
                            user.focus();
                            return false;
                        }
                        hint.textContent = "";
                        postForm(API + "session", { user: name, pwd: pwd.value }).then(function () {
                            d.close();
                            setUser(name);
                            list();
                        }).catch(function (err) {
                            hint.textContent = err.status === 429 ? "失败次数太多，请稍后再试" : "用户名或密码不正确";
                        });
                        return false;
                    }
                }
            ]
        });
        pwd.addEventListener("keydown", function (e) {
            if (e.key === "Enter") {
                e.preventDefault();
                d.buttons[d.buttons.length - 1].click();
            }
        });
    }

    function doLogout() {
        request(API + "session", { method: "DELETE" }).then(function () {
            setUser(null);
            list();
        }).catch(function () {
            alertBox("退出登录失败，请稍后重试");
        });
    }

    // ---------------------------------------------------------------- 文件操作

    function deletePath(pRaw, isDir) {
        var name = splitPath(pRaw).pop() || pRaw;
        confirmBox("确定删除" + (isDir ? "目录" : "文件") + ' "' + name + '" 吗？', { danger: true, okText: "删除" })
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
        var title = el("input");
        title.type = "text";
        title.maxLength = 200;
        var text = el("textarea");
        text.rows = 8;
        var hint = el("div", "hint", "");

        var f1 = el("div", "field");
        f1.appendChild(el("label", "", "文件名"));
        f1.appendChild(title);
        var f2 = el("div", "field");
        f2.appendChild(el("label", "", "内容"));
        f2.appendChild(text);

        var d = modal({
            title: "新建文本",
            wide: true,
            body: [f1, f2, hint],
            buttons: [
                { text: "取消" },
                {
                    text: "创建", cls: "primary",
                    onClick: function () {
                        var name = title.value.trim();
                        if (!name) {
                            hint.textContent = "请填写文件名";
                            title.focus();
                            return false;
                        }
                        if (!text.value) {
                            hint.textContent = "内容不能为空";
                            text.focus();
                            return false;
                        }
                        postForm(API + "newtext", {
                            filepath: rawPath(state.segs),
                            title: name,
                            text: text.value
                        }).then(function () {
                            d.close();
                            list();
                        }).catch(function (err) {
                            hint.textContent = err.status === 403 ? "没有写入权限" : "创建失败，文件名可能已存在";
                        });
                        return false;
                    }
                }
            ]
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
        var hint = el("div", "hint", "");

        var saveBtn = null;
        var d = modal({
            title: name,
            wide: true,
            body: [ta, hint],
            buttons: [
                { text: "关闭" },
                {
                    text: "保存", cls: "primary", hidden: true,
                    onClick: function (btn) {
                        saveBtn = btn;
                        btn.disabled = true;
                        postForm(API + "updatetext", {
                            filepath: rawPath(segs.slice(0, -1)),
                            filename: name,
                            text: ta.value
                        }).then(function () {
                            btn.disabled = false;
                            d.close();
                            list();
                        }).catch(function (err) {
                            btn.disabled = false;
                            hint.textContent = err.status === 403 ? "没有写入权限" : "保存失败";
                        });
                        return false;
                    }
                }
            ]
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
                if (d.buttons.length > 1) d.buttons[1].style.display = "";
                ta.focus();
            })
            .catch(function (err) {
                ta.value = "";
                hint.textContent = err.status === 415 ? "该文件不是文本，无法在线编辑" : "读取失败";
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

    function shareFile(url) {
        var abs = url.indexOf("http") === 0 ? url : location.origin + url;
        var input = el("input");
        input.type = "text";
        input.value = abs;
        input.readOnly = true;
        var f = el("div", "field");
        f.appendChild(el("label", "", "任何人拿到这个链接都可以下载"));
        f.appendChild(input);
        var hint = el("div", "hint", "");

        var d = modal({
            title: "分享链接",
            body: [f, hint],
            buttons: [
                { text: "关闭" },
                {
                    text: "复制", cls: "primary",
                    onClick: function () {
                        copyText(abs).then(function (ok) {
                            if (ok) {
                                hint.textContent = "";
                                input.select();
                                d.close();
                            } else {
                                hint.textContent = "复制失败，请手动选中上面的地址";
                            }
                        });
                        return false;
                    }
                }
            ]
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
            row.fail("超过 " + fmtSize(MAX_UPLOAD) + " 上限");
            return Promise.resolve("too-large");
        }
        return exist(folder + "/" + file.name).then(function (found) {
            if (found) {
                row.fail("已存在，已跳过");
                return "exist";
            }
            return new Promise(function (resolve) {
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
                    else if (xhr.status === 413) { row.fail("文件过大"); resolve("too-large"); }
                    else { row.fail("上传失败"); resolve("error"); }
                };
                xhr.onerror = function () { row.fail("上传失败"); resolve("error"); };
                xhr.onabort = function () { row.fail("已取消"); resolve("abort"); };
                xhr.send(fd);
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
        var chain = Promise.resolve();
        items.forEach(function (item) {
            chain = chain.then(function () { return uploadOne(item.file, folder.concat(item.dir)); });
        });
        chain.then(list);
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
            if (dom.userBtn.textContent.indexOf("登录") >= 0) openLogin();
            else {
                confirmBox("确定退出登录吗？").then(function (ok) { if (ok) doLogout(); });
            }
        });

        dom.table.tHead.addEventListener("click", function (e) {
            var th = e.target.closest("th");
            if (!th || th.className.indexOf("no-sort") >= 0) return;
            var col = Number(th.getAttribute("data-col"));
            if (state.sort.col === col) state.sort.dir = -state.sort.dir;
            else { state.sort.col = col; state.sort.dir = 1; }
            applySort();
        });

        dom.tbody.addEventListener("click", function (e) {
            var btn = e.target.closest("button[data-act]");
            if (!btn) return;
            e.preventDefault();
            var act = btn.getAttribute("data-act");
            var target = btn.getAttribute("data-target") || "";
            if (act === "delete") deletePath(target, btn.getAttribute("data-dir") === "1");
            else if (act === "rename") renamePath(target);
            else if (act === "edit") editFile(target);
            else if (act === "share") shareFile(target);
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

    function boot() {
        dom.tbody = document.getElementById("filelist");
        dom.table = document.getElementById("table");
        dom.crumb = document.getElementById("breadcrumb");
        dom.tools = document.getElementById("tools");
        dom.searchText = document.getElementById("searchText");
        dom.searchMode = document.getElementById("searchMode");
        dom.userBtn = document.getElementById("userBtn");
        dom.themeBtn = document.getElementById("themeBtn");
        dom.uploadFileInput = document.getElementById("uploadFileInput");
        dom.uploadDirInput = document.getElementById("uploadDirInput");
        dom.createTextBtn = document.getElementById("createTextBtn");
        dom.createDirBtn = document.getElementById("createDirBtn");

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

        initTheme();
        setUser(readCookie("user"));
        bind();
        list();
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
