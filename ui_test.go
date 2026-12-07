package main

import (
	"bytes"
	"io/fs"
	"regexp"
	"strings"
	"testing"
	"text/template"
)

// 验证模板能渲染、配置注入正确、静态资源只剩自有文件、没有内联脚本
func TestIndexTemplateAndAssets(t *testing.T) {
	tpl, err := template.ParseFS(webFS, "web/index.html")
	if err != nil {
		t.Fatalf("模板解析失败: %v", err)
	}
	var buf bytes.Buffer
	err = tpl.Execute(&buf, map[string]interface{}{
		"Title": "测试标题", "Notice": "", "Version": "v9.9.9",
		"FolderZip": true, "MaxUpload": 100,
	})
	if err != nil {
		t.Fatalf("模板渲染失败: %v", err)
	}
	html := buf.String()

	for _, want := range []string{
		"<title>测试标题</title>",
		`<body data-folder-zip="true" data-max-upload="100">`,
		`src="/asset/app.js"`,
		`href="/asset/app.css"`,
		`href="#i-folder"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("页面缺少 %q", want)
		}
	}

	// 不能残留下游依赖：内联脚本、内联事件、第三方库、旧文件名
	for _, bad := range []string{
		"onclick=", "javascript:", "window.MHFS_", "<script>",
		"jquery", "bootstrap", "jconfirm", "glyphicon", "clipboard.min.js",
		"qrcode", "uppie", "in18", "mini-file.min.js", "mini-file.min.css", "theme.js",
	} {
		if strings.Contains(strings.ToLower(html), bad) {
			t.Errorf("页面仍在引用 %q", bad)
		}
	}

	sub, err := fs.Sub(assetFS, "asset")
	if err != nil {
		t.Fatal(err)
	}

	// 只允许自有静态资源
	allowed := map[string]bool{"app.css": true, "app.js": true, "favicon.svg": true}
	fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !allowed[p] {
			t.Errorf("出现未预期的静态资源: %s", p)
		}
		return nil
	})

	for _, p := range []string{"app.js", "app.css", "favicon.svg"} {
		b, err := fs.ReadFile(sub, p)
		if err != nil {
			t.Errorf("资源缺失 %s: %v", p, err)
			continue
		}
		if len(b) < 200 {
			t.Errorf("资源 %s 内容过短（%d 字节）", p, len(b))
		}
	}

	js, _ := fs.ReadFile(sub, "app.js")
	for _, bad := range []string{"innerHTML", "eval(", "new Function(", "document.write(", "jQuery", "$("} {
		if strings.Contains(string(js), bad) {
			t.Errorf("前端出现危险或第三方写法: %s", bad)
		}
	}

	// 前端引用的元素 id 必须真的在页面里
	for _, m := range regexp.MustCompile(`getElementById\("([^"]+)"\)`).FindAllStringSubmatch(string(js), -1) {
		if !strings.Contains(html, `id="`+m[1]+`"`) {
			t.Errorf("页面缺少前端引用的元素 id=%s", m[1])
		}
	}
}
