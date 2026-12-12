/* 管理后台：用户、目录树、权限四档、匿名策略。无框架，ES5 写法。 */
(function () {
    "use strict";

    var API = "/mini-file/admin/";
    var state = {
        me: null,
        users: [],
        target: "",
        tree: {},        // path -> { nodes: [], loaded: bool }
        expanded: {},    // path -> true
        selected: null,  // node 对象
        theme: "dark"
    };

    function $(id) { return document.getElementById(id); }

    function api(path, opts) {
        opts = opts || {};
        var init = { method: opts.method || "GET", credentials: "same-origin", headers: {} };
        if (opts.form) {
            init.body = new URLSearchParams(opts.form);
            init.headers["Content-Type"] = "application/x-www-form-urlencoded";
        }
        return fetch(API + path, init).then(function (res) {
            if (res.status === 401) {
                location.href = "/";
                throw new Error("login required");
            }
            var ct = res.headers.get("Content-Type") || "";
            var body = ct.indexOf("json") >= 0 ? res.json() : res.text();
            return body.then(function (data) {
                if (!res.ok) {
                    var msg = data && data.error ? data.error : ("HTTP " + res.status);
                    throw new Error(msg);
                }
                return data;
            });
        });
    }

    // ---------------------------------------------------------------- 主题

    function applyTheme(t) {
        state.theme = t;
        document.documentElement.setAttribute("data-theme", t);
        $("themeBtn").textContent = t === "light" ? "☾" : "☀";
        try { localStorage.setItem("theme", t); } catch (e) { /* 忽略 */ }
    }

    function initTheme() {
        var t = "dark";
        try {
            var saved = localStorage.getItem("theme");
            if (saved) t = saved;
            else if (window.matchMedia && window.matchMedia("(prefers-color-scheme: light)").matches) t = "light";
        } catch (e) { /* 忽略 */ }
        applyTheme(t);
    }

    // ---------------------------------------------------------------- 用户

    function loadMe() {
        return api("me").then(function (me) { state.me = me; });
    }

    function loadUsers() {
        return api("users").then(function (data) {
            state.users = data.users || [];
            if (!state.target) {
                state.target = state.me.name;
            }
        });
    }

    function renderUsers() {
        var list = $("userList");
        list.innerHTML = "";
        state.users.forEach(function (u) {
            var li = document.createElement("li");
            li.className = u.name === state.target ? "active" : "";

            var nm = document.createElement("span");
            nm.className = "uname";
            nm.textContent = u.name;
            var tips = [];
            if (u.roots && u.roots.length) tips.push("根目录：" + u.roots.join("、"));
            if (u.manage && u.manage.length) tips.push("管理目录：" + u.manage.join("、"));
            nm.title = tips.length ? tips.join("\n") : u.name;
            li.appendChild(nm);

            if (state.me.admin) {
                var rt = document.createElement("button");
                rt.className = "iconbtn";
                rt.type = "button";
                rt.title = "根目录";
                rt.textContent = "根";
                rt.addEventListener("click", function (e) { e.stopPropagation(); editRoots(u); });
                li.appendChild(rt);
            }

            var tag = document.createElement("span");
            tag.className = "tag" + (u.role === "admin" ? " admin" : "");
            tag.textContent = u.role === "admin" ? "管理员" : "用户";
            li.appendChild(tag);

            if (state.me.admin) {
                var pw = document.createElement("button");
                pw.className = "iconbtn";
                pw.type = "button";
                pw.title = "重置密码";
                pw.textContent = "密码";
                pw.addEventListener("click", function (e) { e.stopPropagation(); resetPassword(u); });
                li.appendChild(pw);

                if (!u.builtin && u.name !== state.me.name) {
                    var del = document.createElement("button");
                    del.className = "iconbtn";
                    del.type = "button";
                    del.title = "删除用户";
                    del.textContent = "删";
                    del.addEventListener("click", function (e) { e.stopPropagation(); deleteUser(u); });
                    li.appendChild(del);
                }
            }

            li.addEventListener("click", function () {
                if (state.target === u.name) return;
                state.target = u.name;
                state.tree = {};
                state.expanded = {};
                state.selected = null;
                renderUsers();
                renderTargets();
                renderEditor();
                loadTree("/", true);
            });
            list.appendChild(li);
        });
        $("addUserBtn").style.display = state.me.admin ? "" : "none";
        $("anonBox").style.display = state.me.admin ? "" : "none";
    }

    function renderTargets() {
        var sel = $("targetUser");
        sel.innerHTML = "";
        state.users.forEach(function (u) {
            var o = document.createElement("option");
            o.value = u.name;
            o.textContent = u.name + (u.role === "admin" ? "（管理员）" : "");
            if (u.name === state.target) o.selected = true;
            sel.appendChild(o);
        });
    }

    function reloadUsers() {
        return loadUsers().then(function () {
            renderUsers();
            renderTargets();
            state.tree = {};
            state.expanded = {};
            state.selected = null;
            renderEditor();
            return loadTree("/", true);
        });
    }

    function editRoots(u) {
        var html = '<div class="muted small">该用户登录后只在这些目录内浏览；为空表示沿用全局共享目录。可手输、调系统选择框，或用服务器浏览。</div><ul class="roots">';
        if (!u.roots || !u.roots.length) {
            html += '<li class="muted small">（未设置，沿用全局共享目录）</li>';
        }
        (u.roots || []).forEach(function (r) {
            html += '<li><code>' + esc(r) + '</code><button type="button" class="iconbtn txt" data-delroot="' + esc(r) + '" title="移除">✕</button></li>';
        });
        html += "</ul>";
        openModal({
            title: "根目录 · " + u.name,
            html: html,
            fields: [{ key: "newroot", label: "新增根目录（绝对路径，如 D:\\ 或 /box1）", type: "text" }],
            okText: "添加",
            onOk: function (vals) {
                var p = (vals.newroot || "").trim();
                if (!p) { closeModal(); return; }
                return api("users/update", { method: "POST", form: { name: u.name, root_add: p } })
                    .then(function () { closeModal(); return reloadUsers(); });
            },
            after: function () { rootPicker(u); }
        });
        Array.prototype.forEach.call($("modalBody").querySelectorAll("[data-delroot]"), function (b) {
            b.addEventListener("click", function () {
                api("users/update", { method: "POST", form: { name: u.name, root_remove: b.getAttribute("data-delroot") } })
                    .then(function () { closeModal(); return reloadUsers(); })
                    .catch(function (err) { $("modalErr").textContent = err.message; });
            });
        });
    }

    // 根目录输入框旁的“系统选择/浏览”，两种方式都要能在无 GUI 环境下退回浏览
    function rootPicker() {
        var input = $("f_newroot");
        var row = document.createElement("div");
        row.className = "pickrow";

        var native = document.createElement("button");
        native.type = "button";
        native.className = "btn sm";
        native.textContent = "系统选择…";
        native.addEventListener("click", function () {
            native.disabled = true;
            api("pickdir", { method: "POST" }).then(function (d) {
                if (d && d.path) input.value = d.path;
            }).catch(function () {
                showBrowse(input);
            }).then(function () { native.disabled = false; });
        });
        row.appendChild(native);

        var br = document.createElement("button");
        br.type = "button";
        br.className = "btn sm";
        br.textContent = "浏览服务器…";
        br.addEventListener("click", function () { showBrowse(input); });
        row.appendChild(br);

        input.parentNode.appendChild(row);
    }

    function showBrowse(input) {
        var box = $("browseBox");
        if (!box) {
            box = document.createElement("div");
            box.id = "browseBox";
            box.className = "browsebox";
            $("modalBody").appendChild(box);
        }
        loadBrowse(box, input, input.value || "");
    }

    function loadBrowse(box, input, path) {
        api("browse?path=" + encodeURIComponent(path || "")).then(function (d) {
            box.innerHTML = "";
            var head = document.createElement("div");
            head.className = "browsehead";
            var up = document.createElement("button");
            up.type = "button";
            up.className = "btn ghost sm";
            up.textContent = "↑ 上级";
            up.disabled = !d.parent;
            up.addEventListener("click", function () { loadBrowse(box, input, d.parent || ""); });
            head.appendChild(up);
            var cur = document.createElement("code");
            cur.textContent = d.path || "选择磁盘";
            head.appendChild(cur);
            box.appendChild(head);

            var list = document.createElement("div");
            list.className = "browselist";
            (d.dirs || []).forEach(function (x) {
                var b = document.createElement("button");
                b.type = "button";
                b.className = "btn ghost sm";
                b.textContent = "▸ " + x.name;
                b.addEventListener("click", function () { loadBrowse(box, input, x.path); });
                list.appendChild(b);
            });
            if (!d.dirs || !d.dirs.length) {
                var none = document.createElement("span");
                none.className = "muted small";
                none.textContent = "没有子目录";
                list.appendChild(none);
            }
            box.appendChild(list);

            if (d.path) {
                var use = document.createElement("button");
                use.type = "button";
                use.className = "btn primary sm";
                use.textContent = "选用 " + d.path;
                use.addEventListener("click", function () {
                    input.value = d.path;
                    box.parentNode.removeChild(box);
                });
                box.appendChild(use);
            }
        }).catch(function (err) {
            $("modalErr").textContent = err.message;
        });
    }

    function resetPassword(u) {
        openModal({
            title: "重置密码 · " + u.name,
            fields: [{ key: "password", label: "新密码（留空表示免密）", type: "password" }],
            okText: "保存",
            onOk: function (vals) {
                return api("users/update", { method: "POST", form: { name: u.name, password: vals.password } })
                    .then(function () { closeModal(); return loadUsers().then(renderUsers); });
            }
        });
    }

    function deleteUser(u) {
        openModal({
            title: "删除用户 · " + u.name,
            text: "该用户的目录权限会一并删除，操作立即生效。",
            okText: "删除",
            danger: true,
            onOk: function () {
                return api("users?name=" + encodeURIComponent(u.name), { method: "DELETE" })
                    .then(function () {
                        closeModal();
                        if (state.target === u.name) state.target = state.me.name;
                        return loadUsers().then(function () {
                            renderUsers(); renderTargets();
                            state.tree = {}; state.expanded = {}; state.selected = null;
                            renderEditor(); loadTree("/", true);
                        });
                    });
            }
        });
    }

    function addUser() {
        openModal({
            title: "新建用户",
            fields: [
                { key: "name", label: "用户名", type: "text" },
                { key: "password", label: "密码（留空表示免密）", type: "password" },
                {
                    key: "role", label: "角色", type: "select", options: [
                        { value: "user", text: "普通用户" },
                        { value: "admin", text: "管理员" }
                    ]
                }
            ],
            okText: "创建",
            onOk: function (vals) {
                return api("users", { method: "POST", form: vals }).then(function () {
                    closeModal();
                    return loadUsers().then(renderUsers);
                });
            }
        });
    }

    // ---------------------------------------------------------------- 目录树

    function loadTree(path, reset) {
        if (reset) {
            state.tree = {};
        }
        var q = "?user=" + encodeURIComponent(state.target) + "&path=" + encodeURIComponent(path);
        return api("tree" + q).then(function (data) {
            state.tree[path] = { nodes: data.nodes || [], self: data.self || null, loaded: true };
            renderTree();
        }).catch(function (err) {
            $("tree").innerHTML = '<p class="muted pad">' + esc(err.message) + "</p>";
        });
    }

    function maskClass(mask) {
        var m = (mask || "").toUpperCase();
        if (m.indexOf("D") >= 0) return "d";
        if (m.indexOf("W") >= 0) return "w";
        if (m.indexOf("R") >= 0) return "r";
        return "none";
    }

    function maskText(mask) {
        var m = maskClass(mask);
        if (m === "d") return "可写可删";
        if (m === "w") return "可写";
        if (m === "r") return "只读";
        return "无权限";
    }

    function renderTree() {
        var box = $("tree");
        box.innerHTML = "";
        renderLevel(box, "/");
    }

    function renderLevel(parent, path) {
        var entry = state.tree[path];
        if (!entry || !entry.loaded) return;
        // 单根用户：先渲染“根目录”这一行，再把根下的目录挂在它下面
        if (entry.self) {
            appendNode(parent, entry.self, entry.nodes);
            return;
        }
        renderNodes(parent, entry.nodes);
    }

    function renderNodes(parent, nodes) {
        (nodes || []).forEach(function (node) { appendNode(parent, node); });
    }

    function appendNode(parent, node, kidsNodes) {
        var wrap = document.createElement("div");

        var row = document.createElement("div");
        row.className = "tnode" + (state.selected && state.selected.path === node.path ? " sel" : "");

        var caret = document.createElement("span");
        caret.className = "caret";
        caret.textContent = (kidsNodes || state.expanded[node.path]) ? "▾" : "▸";
        caret.addEventListener("click", function (e) {
            e.stopPropagation();
            toggle(node);
        });
        row.appendChild(caret);

        var dot = document.createElement("span");
        dot.className = "dot" + (node.explicit ? "" : " inherit");
        dot.title = node.explicit ? "显式规则"
            : (node.rule === "admin" ? "管理员恒为全权"
                : (node.rule === "default" ? "继承默认权限" : "继承上级"));
        row.appendChild(dot);

        var nm = document.createElement("span");
        nm.className = "nm";
        nm.textContent = node.name;
        row.appendChild(nm);

        if (node.osPath) {
            var ph = document.createElement("span");
            ph.className = "pathhint";
            ph.textContent = node.osPath;
            ph.title = node.osPath;
            row.appendChild(ph);
        }

        var chip = document.createElement("span");
        chip.className = "chip " + maskClass(node.mask);
        chip.textContent = maskText(node.mask);
        row.appendChild(chip);

        if (node.manage) {
            var mt = document.createElement("span");
            mt.className = "chip";
            mt.textContent = "管理";
            row.appendChild(mt);
        }
        if (node.root) {
            var rt2 = document.createElement("span");
            rt2.className = "chip";
            rt2.textContent = "根";
            row.appendChild(rt2);
        }

        row.addEventListener("click", function () {
            state.selected = node;
            renderTree();
            renderEditor();
        });
        wrap.appendChild(row);

        var kids = document.createElement("div");
        kids.className = "tchildren";
        var shown = kidsNodes ? (state.expanded["__roots__"] === false ? false : true) : !!state.expanded[node.path];
        if (!shown) kids.style.display = "none";
        wrap.appendChild(kids);
        parent.appendChild(wrap);

        if (!shown) return;
        if (kidsNodes) {
            renderNodes(kids, kidsNodes);
        } else if (!state.tree[node.path]) {
            kids.innerHTML = '<div class="muted pad small">加载中…</div>';
            loadTree(node.path);
        } else {
            renderLevel(kids, node.path);
        }
    }

    function toggle(node) {
        if (node.path === "/" && state.tree["/"] && state.tree["/"].self) {
            state.expanded["__roots__"] = state.expanded["__roots__"] === false;
            renderTree();
            return;
        }
        if (state.expanded[node.path]) {
            delete state.expanded[node.path];
        } else {
            state.expanded[node.path] = true;
            if (!state.tree[node.path]) loadTree(node.path);
        }
        renderTree();
    }

    // ---------------------------------------------------------------- 权限编辑

    function renderEditor() {
        var ed = $("editor");
        ed.innerHTML = "";
        if (!state.selected) {
            ed.innerHTML = '<div class="etitle muted">选择左侧目录进行权限配置</div>';
            return;
        }
        var node = state.selected;
        var title = document.createElement("div");
        title.className = "etitle";
        title.innerHTML = "选中：<b>" + esc(node.path) + "</b> · 对象：<b>" + esc(state.target) +
            "</b> · 当前：" + maskText(node.mask) + (node.explicit ? "（显式）" : "（继承）");
        ed.appendChild(title);
        if (node.osPath) {
            var pp = document.createElement("div");
            pp.className = "hint";
            pp.textContent = "实际路径：" + node.osPath;
            ed.appendChild(pp);
        }

        if (!node.editable) {
            var hint = document.createElement("div");
            hint.className = "hint";
            var tu = state.users.filter(function (u) { return u.name === state.target; })[0];
            if (tu && tu.role === "admin") hint.textContent = "管理员恒为全权，目录规则对其不生效。";
            else if (node.denied) hint.textContent = "该路径在内置保护名单里，不能对外授权。";
            else hint.textContent = "你没有该目录的管理权限，只能查看。";
            ed.appendChild(hint);
            return;
        }

        var perms = document.createElement("div");
        perms.className = "perms";
        [
            { k: "none", t: "无权限" },
            { k: "r", t: "只读" },
            { k: "w", t: "可写" },
            { k: "d", t: "可写可删" }
        ].forEach(function (p) {
            var b = document.createElement("button");
            b.type = "button";
            b.className = "perm" + (maskClass(node.mask) === maskClass(p.k) && node.explicit ? " on" : "");
            b.textContent = p.t;
            b.addEventListener("click", function () { setPerm(node, p.k); });
            perms.appendChild(b);
        });
        ed.appendChild(perms);

        var actions = document.createElement("div");
        actions.className = "eactions";

        if (node.explicit) {
            var clr = document.createElement("button");
            clr.className = "btn sm";
            clr.type = "button";
            clr.textContent = "清除显式规则（回到继承）";
            clr.addEventListener("click", function () { setPerm(node, ""); });
            actions.appendChild(clr);
        }

        if (state.me.admin) {
            var mg = document.createElement("button");
            mg.className = "btn sm";
            mg.type = "button";
            mg.textContent = node.manage ? "撤销该用户的管理权" : "设为该用户的管理目录";
            mg.addEventListener("click", function () { setManage(node, !node.manage); });
            actions.appendChild(mg);

            var rb = document.createElement("button");
            rb.className = "btn sm";
            rb.type = "button";
            rb.textContent = node.root ? "移除该用户的根目录" : "设为该用户根目录";
            rb.addEventListener("click", function () { setRoot(node, !node.root); });
            actions.appendChild(rb);
        }
        ed.appendChild(actions);

        var h = document.createElement("div");
        h.className = "hint";
        h.textContent = "改为显式规则后立即生效；父目录的规则会被子目录的显式规则覆盖。";
        ed.appendChild(h);
    }

    function setPerm(node, rule) {
        var form = { user: state.target, path: node.path, rule: rule };
        api("perm", { method: "POST", form: form }).then(function () {
            refreshPath(node.path);
        }).catch(function (err) {
            alert("设置失败：" + err.message);
        });
    }

    function setManage(node, on) {
        var form = { name: state.target };
        if (on) form.manage_add = node.path;
        else form.manage_remove = node.path;
        api("users/update", { method: "POST", form: form }).then(function () {
            return reloadUsers();
        }).catch(function (err) {
            alert("操作失败：" + err.message);
        });
    }

    function setRoot(node, on) {
        var form = { name: state.target };
        if (on) form.root_add = node.path;
        else form.root_remove = node.path;
        api("users/update", { method: "POST", form: form }).then(function () {
            return reloadUsers();
        }).catch(function (err) {
            alert("操作失败：" + err.message);
        });
    }

    // 重新取当前层，刷新该节点的继承状态
    function refreshPath(path) {
        var parent = path === "/" ? "/" : path.replace(/\/[^/]+$/, "") || "/";
        if (!state.tree[parent]) {
            state.tree = {};
            state.expanded = {};
            return loadTree("/", true);
        }
        return loadTree(parent).then(function () {
            var entry = state.tree[parent] || {};
            if (path === "/" && entry.self) {
                state.selected = entry.self;
                renderEditor();
                return;
            }
            var nodes = entry.nodes || [];
            for (var i = 0; i < nodes.length; i++) {
                if (nodes[i].path === path) state.selected = nodes[i];
            }
            renderEditor();
        });
    }

    // ---------------------------------------------------------------- 匿名策略

    function loadAnon() {
        if (!state.me.admin) return Promise.resolve();
        return api("anon").then(function (data) {
            var mode = (data.mode || "none").toLowerCase();
            if (mode === "rw") mode = "rwd";
            if (mode === "rwd" || mode === "d") mode = "rwd";
            setAnonButtons(mode);
        });
    }

    function setAnonButtons(mode) {
        var btns = $("anonSeg").getElementsByTagName("button");
        for (var i = 0; i < btns.length; i++) {
            btns[i].className = btns[i].getAttribute("data-mode") === mode ? "on" : "";
        }
    }

    function initAnon() {
        var btns = $("anonSeg").getElementsByTagName("button");
        for (var i = 0; i < btns.length; i++) {
            btns[i].addEventListener("click", function () {
                var mode = this.getAttribute("data-mode");
                api("anon", { method: "POST", form: { mode: mode } }).then(function () {
                    setAnonButtons(mode);
                }).catch(function (err) { alert("设置失败：" + err.message); });
            });
        }
    }

    // ---------------------------------------------------------------- 服务器设置（对应 CLI 的 show / set / save / port / restart）

    function openSettings() {
        api("settings").then(function (data) {
            var list = data.settings || [];
            var html = '<div class="muted small">与命令行 set 完全同一套配置项；标“需重启”的保存后要重启服务才生效。</div><div class="settings">';
            list.forEach(function (s) {
                html += '<div class="setrow"><span class="setlabel">' + esc(s.label) +
                    ' <code>' + esc(s.key) + '</code>' + (s.restart ? ' <em class="needrestart">需重启</em>' : '') + '</span>';
                if (s.kind === 2 || s.kind === 4) {
                    html += '<input type="checkbox" data-key="' + esc(s.key) + '"' + (s.value === "true" ? " checked" : "") + '>';
                } else {
                    html += '<input type="text" data-key="' + esc(s.key) + '" value="' + esc(s.value) + '">';
                }
                html += '<span class="muted small">' + esc(s.usage) + '</span></div>';
            });
            html += "</div>";
            var origin = {};
            list.forEach(function (s) { origin[s.key] = s.value; });

            openModal({
                title: "服务器设置",
                html: html,
                okText: "保存",
                wide: true,
                onOk: function () {
                    var items = [];
                    Array.prototype.forEach.call($("modalBody").querySelectorAll("[data-key]"), function (el) {
                        var k = el.getAttribute("data-key");
                        var v = el.type === "checkbox" ? (el.checked ? "true" : "false") : el.value;
                        if (v !== origin[k]) items.push({ key: k, value: v });
                    });
                    if (!items.length) { closeModal(); return; }
                    return fetch(API + "settings", {
                        method: "POST",
                        credentials: "same-origin",
                        headers: { "Content-Type": "application/json" },
                        body: JSON.stringify({ items: items })
                    }).then(function (res) {
                        return res.json().then(function (d) {
                            if (!res.ok) throw new Error(d.error || ("HTTP " + res.status));
                            return d;
                        });
                    }).then(function (d) {
                        closeModal();
                        if (d.needsRestart && confirm("已保存，部分设置需重启生效。现在重启服务吗？")) {
                            return api("restart", { method: "POST" }).catch(function (err) {
                                alert("重启失败：" + err.message);
                            });
                        }
                    });
                }
            });
        }).catch(function (err) { alert("读取设置失败：" + err.message); });
    }

    // ---------------------------------------------------------------- 弹窗

    var modalOk = null;

    function openModal(cfg) {
        $("modalTitle").textContent = cfg.title || "";
        $("modalErr").textContent = "";
        var body = $("modalBody");
        body.innerHTML = "";
        if (cfg.html) {
            body.innerHTML = cfg.html;
        }
        if (cfg.text) {
            var p = document.createElement("div");
            p.className = "muted";
            p.textContent = cfg.text;
            body.appendChild(p);
        }
        (cfg.fields || []).forEach(function (f) {
            var lab = document.createElement("label");
            lab.textContent = f.label;
            var el;
            if (f.type === "select") {
                el = document.createElement("select");
                (f.options || []).forEach(function (o) {
                    var op = document.createElement("option");
                    op.value = o.value;
                    op.textContent = o.text;
                    el.appendChild(op);
                });
            } else {
                el = document.createElement("input");
                el.type = f.type || "text";
                el.autocomplete = "new-password";
            }
            el.id = "f_" + f.key;
            lab.appendChild(el);
            body.appendChild(lab);
        });
        $("modalOk").textContent = cfg.okText || "确定";
        $("modalOk").className = "btn " + (cfg.danger ? "danger" : "primary");
        var box = $("modal").querySelector(".mbox");
        if (box) box.className = "mbox panel" + (cfg.wide ? " wide" : "");
        modalOk = function () {
            var vals = {};
            (cfg.fields || []).forEach(function (f) {
                vals[f.key] = $("f_" + f.key).value;
            });
            $("modalErr").textContent = "";
            Promise.resolve(cfg.onOk(vals)).catch(function (err) {
                $("modalErr").textContent = err.message || String(err);
            });
        };
        $("modal").classList.remove("hidden");
        if (cfg.after) cfg.after();
    }

    function closeModal() {
        $("modal").classList.add("hidden");
        modalOk = null;
    }

    function esc(s) {
        return String(s).replace(/[&<>"']/g, function (c) {
            return ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c];
        });
    }

    // ---------------------------------------------------------------- 启动

    function boot() {
        initTheme();
        $("themeBtn").addEventListener("click", function () {
            applyTheme(state.theme === "light" ? "dark" : "light");
        });
        $("logoutBtn").addEventListener("click", function () {
            fetch("/mini-file/session", { method: "DELETE", credentials: "same-origin" })
                .then(function () { location.href = "/"; });
        });
        $("addUserBtn").addEventListener("click", addUser);
        $("settingsBtn").addEventListener("click", openSettings);
        $("targetUser").addEventListener("change", function () {
            state.target = this.value;
            state.tree = {};
            state.expanded = {};
            state.selected = null;
            renderUsers();
            renderEditor();
            loadTree("/", true);
        });
        $("modalClose").addEventListener("click", closeModal);
        $("modalCancel").addEventListener("click", closeModal);
        $("modalOk").addEventListener("click", function () { if (modalOk) modalOk(); });
        initAnon();

        loadMe().then(function () {
            $("who").textContent = state.me.name + " · " + (state.me.admin ? "管理员" : "用户");
            $("settingsBtn").style.display = state.me.admin ? "" : "none";
            return loadUsers();
        }).then(function () {
            renderUsers();
            renderTargets();
            renderEditor();
            return Promise.all([loadAnon(), loadTree("/", true)]);
        }).catch(function (err) {
            $("tree").innerHTML = '<p class="muted pad">' + esc(err.message) + "</p>";
        });
    }

    if (document.readyState === "loading") {
        document.addEventListener("DOMContentLoaded", boot);
    } else {
        boot();
    }
})();
