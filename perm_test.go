package main

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 权限收口的回归测试：直接驱动 handler，不经过网络
func newPermServer(t *testing.T) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	cfg := defaultConfig()
	cfg.RootPaths = []string{root}
	cfg.Accounts = map[string]*Account{}
	s := &Server{cfg: cfg, Roots: cfg.RootPaths, guard: newLoginGuard()}
	return s, root
}

func formReq(method, target string, fields map[string]string) *http.Request {
	body := url.Values{}
	for k, v := range fields {
		body.Set(k, v)
	}
	r := httptest.NewRequest(method, target, strings.NewReader(body.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

// 前端删文件用的是 DELETE + multipart 体，这里照同样格式构造
func deleteReq(t *testing.T, filepathVal string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("filepath", filepathVal)
	mw.Close()
	r := httptest.NewRequest(http.MethodDelete, "/mini-file/rmfiles", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return r
}

func uploadReq(t *testing.T, folder, name, content string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("folder", folder)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	fw.Write([]byte(content))
	mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/mini-file/upload", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return r
}

func call(fn func(http.ResponseWriter, *http.Request), r *http.Request) int {
	w := httptest.NewRecorder()
	fn(w, r)
	return w.Code
}

func mustWrite(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func addUser(cfg *Config, name string, rules map[string][]string) {
	cfg.Accounts[name] = &Account{Name: name, Rules: rules}
}

// 配了管理员之后，匿名只能读：上传、新建、改名、删除全部 403
func TestAnonymousReadOnlyWhenAdminExists(t *testing.T) {
	s, root := newPermServer(t)
	addUser(s.cfg, "admin", map[string][]string{"default": {"d"}})
	mustWrite(t, filepath.Join(root, "keep.txt"), "x")

	cases := []struct {
		name string
		code int
		fn   func(http.ResponseWriter, *http.Request)
		req  *http.Request
	}{
		{"上传新文件", http.StatusForbidden, func(w http.ResponseWriter, r *http.Request) { s.apiUpload(w, r, false) }, uploadReq(t, "/", "new.txt", "hi")},
		{"新建文本", http.StatusForbidden, s.apiNewText, formReq(http.MethodPost, "/mini-file/newtext", map[string]string{"filepath": "/", "title": "a.txt", "text": "hi"})},
		{"新建目录", http.StatusForbidden, s.apiNewDir, formReq(http.MethodPost, "/mini-file/newdir", map[string]string{"filepath": "/d"})},
		{"改名", http.StatusForbidden, s.apiRename, formReq(http.MethodPost, "/mini-file/rename", map[string]string{"old": "/keep.txt", "new": "/moved.txt"})},
		{"删除", http.StatusForbidden, s.apiRemove, deleteReq(t, "/keep.txt")},
		{"改文本", http.StatusForbidden, s.apiUpdateText, formReq(http.MethodPost, "/mini-file/updatetext", map[string]string{"filepath": "/", "filename": "keep.txt", "text": "x"})},
	}
	for _, c := range cases {
		if got := call(c.fn, c.req); got != c.code {
			t.Errorf("%s: 期望 %d，实际 %d", c.name, c.code, got)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "keep.txt")); err != nil {
		t.Error("只读请求不应动到文件")
	}
}

// 没配任何账户（双击临时分享）时，匿名保持全权
func TestAnonymousFullWithoutAccounts(t *testing.T) {
	s, root := newPermServer(t)

	if got := call(func(w http.ResponseWriter, r *http.Request) { s.apiUpload(w, r, false) }, uploadReq(t, "/", "a.txt", "hi")); got != http.StatusCreated {
		t.Errorf("无账户时匿名上传应 201，实际 %d", got)
	}
	mustWrite(t, filepath.Join(root, "b.txt"), "x")
	if got := call(s.apiRemove, deleteReq(t, "/b.txt")); got != http.StatusNoContent {
		t.Errorf("无账户时匿名删除应 204，实际 %d", got)
	}
}

// [guest] 给了 d 时匿名可写，但被 rule.none 单独保护的文件不能被顶掉
func TestGuestCannotOverwriteExplicitNone(t *testing.T) {
	s, root := newPermServer(t)
	addUser(s.cfg, "admin", map[string][]string{"default": {"d"}})
	addUser(s.cfg, "guest", map[string][]string{
		"default": {"d"},
		"none":    {filepath.Join(root, "secret.txt")},
	})
	mustWrite(t, filepath.Join(root, "secret.txt"), "secret")
	mustWrite(t, filepath.Join(root, "normal.txt"), "normal")

	if got := call(func(w http.ResponseWriter, r *http.Request) { s.apiUpload(w, r, false) }, uploadReq(t, "/", "fresh.txt", "hi")); got != http.StatusCreated {
		t.Errorf("换成新文件应 201，实际 %d", got)
	}
	if got := call(func(w http.ResponseWriter, r *http.Request) { s.apiUpload(w, r, false) }, uploadReq(t, "/", "secret.txt", "overwrite")); got != http.StatusForbidden {
		t.Errorf("上传覆盖 none 文件应 403，实际 %d", got)
	}
	if got := call(s.apiNewText, formReq(http.MethodPost, "/mini-file/newtext", map[string]string{"filepath": "/", "title": "secret.txt", "text": "overwrite"})); got != http.StatusForbidden {
		t.Errorf("新建同名文本应 403，实际 %d", got)
	}
	if got := call(s.apiUpdateText, formReq(http.MethodPost, "/mini-file/updatetext", map[string]string{"filepath": "/", "filename": "secret.txt", "text": "overwrite"})); got != http.StatusForbidden {
		t.Errorf("在线改写 none 文件应 403，实际 %d", got)
	}
	if got := call(s.apiRename, formReq(http.MethodPost, "/mini-file/rename", map[string]string{"old": "/normal.txt", "new": "/secret.txt"})); got != http.StatusForbidden {
		t.Errorf("改名覆盖 none 文件应 403，实际 %d", got)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "secret.txt")); string(b) != "secret" {
		t.Errorf("受保护文件被改写了: %q", string(b))
	}
}

// 删除目录时，里面有 rule.none 的子项要整体拒绝
func TestRemoveDirBlockedByNoneChild(t *testing.T) {
	s, root := newPermServer(t)
	addUser(s.cfg, "admin", map[string][]string{"default": {"d"}})
	addUser(s.cfg, "guest", map[string][]string{
		"default": {"d"},
		"none":    {filepath.Join(root, "sub", "inner.txt")},
	})
	mustWrite(t, filepath.Join(root, "sub", "inner.txt"), "keep")
	mustWrite(t, filepath.Join(root, "sub", "other.txt"), "x")

	if got := call(s.apiRemove, deleteReq(t, "/sub")); got != http.StatusForbidden {
		t.Errorf("删除含 none 子项的目录应 403，实际 %d", got)
	}
	if _, err := os.Stat(filepath.Join(root, "sub", "inner.txt")); err != nil {
		t.Error("受保护文件被连带删除了")
	}

	// 普通目录仍然可以删
	mustWrite(t, filepath.Join(root, "plain", "a.txt"), "x")
	if got := call(s.apiRemove, deleteReq(t, "/plain")); got != http.StatusNoContent {
		t.Errorf("普通目录应 204，实际 %d", got)
	}
}

// 账户名大小写不敏感；不存在的账户不能被当成匿名
func TestFindAccountCaseInsensitive(t *testing.T) {
	s, _ := newPermServer(t)
	addUser(s.cfg, "Admin", map[string][]string{"default": {"d"}})

	if a, ok := s.cfg.findAccount("admin"); !ok || a == nil || a.Name != "Admin" {
		t.Errorf("大小写不同的账户应命中，实际 %v %v", a, ok)
	}
	if _, ok := s.cfg.findAccount("ghost"); ok {
		t.Error("不存在的账户应返回 ok=false")
	}
	if _, ok := s.cfg.findAccount(""); !ok {
		t.Error("匿名应返回 ok=true")
	}
}

// 规则名校验：none / n 都要接受，n 归一成 none
func TestRuleNames(t *testing.T) {
	for _, v := range []string{"r", "w", "d", "none", "n", "rw", "rwd", "RW"} {
		if !validRule(v) {
			t.Errorf("%q 应是合法规则", v)
		}
	}
	for _, v := range []string{"", "x", "rdw q", "0"} {
		if validRule(v) {
			t.Errorf("%q 应是非法规则", v)
		}
	}
	if got := normalizeRule("n"); got != "none" {
		t.Errorf("n 应归一成 none，实际 %q", got)
	}
	if got := normalizeRule("D"); got != "d" {
		t.Errorf("D 应归一成 d，实际 %q", got)
	}
	if got := normalizeRule("none"); got != "none" {
		t.Errorf("none 应保持不变，实际 %q", got)
	}
}
