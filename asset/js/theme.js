/* 明暗主题切换：默认暗色，选择记在 localStorage */
(function () {
    var KEY = "chfs-theme";
    var root = document.documentElement;

    function apply(t) {
        root.setAttribute("data-theme", t);
        var b = document.getElementById("themeBtn");
        if (b) {
            b.innerHTML = t === "dark" ? "☀️" : "🌙";
            b.title = t === "dark" ? "切换到白天模式" : "切换到暗黑模式";
        }
    }

    var saved = localStorage.getItem(KEY) || "dark";
    apply(saved);

    window.toggleTheme = function () {
        var now = root.getAttribute("data-theme") === "dark" ? "light" : "dark";
        localStorage.setItem(KEY, now);
        apply(now);
    };

    document.addEventListener("DOMContentLoaded", function () {
        apply(root.getAttribute("data-theme") || "dark");
    });
})();
