package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 分享链接：/s?p=<路径>&e=<到期时间戳，0=永久>&s=<签名>
// 签名覆盖路径、到期时间和提取码，提取码本身不出现在链接里；
// 访问时用用户提交的提取码重算签名比对，因此不需要在服务端存任何记录。

func (s *Server) shareSecret() string {
	s.cfg.mu.RLock()
	sec := s.cfg.ShareSecret
	s.cfg.mu.RUnlock()
	if sec != "" {
		return sec
	}
	s.cfg.mu.Lock()
	if s.cfg.ShareSecret == "" {
		b := make([]byte, 32)
		rand.Read(b)
		s.cfg.ShareSecret = hex.EncodeToString(b)
	}
	sec = s.cfg.ShareSecret
	s.cfg.mu.Unlock()
	// 密钥必须跨重启保留，否则已发出的链接全部失效
	s.cfg.Save(s.cfg.confPath())
	return sec
}

func (s *Server) shareSign(p string, exp int64, code string) string {
	m := hmac.New(sha256.New, []byte(s.shareSecret()))
	fmt.Fprintf(m, "%s\n%d\n%s", p, exp, code)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// shareSignRoot 带根名的签名：用户有自己的根时，链接要指明在哪个根下解析，
// 否则多根用户之间同一个相对路径会指向不同目录。
func (s *Server) shareSignRoot(p string, exp int64, code, root string) string {
	if root == "" {
		return s.shareSign(p, exp, code)
	}
	m := hmac.New(sha256.New, []byte(s.shareSecret()))
	fmt.Fprintf(m, "%s\n%d\n%s\n%s", p, exp, code, root)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func shareEqual(a, b string) bool {
	return hmac.Equal([]byte(a), []byte(b))
}

// apiShare 登录用户为自己的可读文件生成带有效期/提取码的链接
func (s *Server) apiShare(w http.ResponseWriter, r *http.Request) {
	parseFormAny(r, 4<<20)
	acc, ok := s.accountOf(r)
	if !ok || acc == nil || strings.EqualFold(acc.Name, "guest") {
		s.deny(w)
		return
	}
	urlPath := normalizeURLPath(formVal(r, "filepath"))
	osPath, ok := s.resolveFor(r, urlPath)
	if !ok || s.hasHiddenSegment(urlPath) || s.isDeniedPath(osPath) || !s.can(r, osPath, PermR) {
		s.deny(w)
		return
	}
	ttl, _ := strconv.Atoi(formVal(r, "ttl")) // 小时；0=永久
	code := strings.TrimSpace(formVal(r, "code"))
	// 记录链接落在哪个根里，访问时按根标识解析，避免多根用户之间歧义。
	// 标识在全局根集合上计算，同名根会带路径哈希，不会被另一个同名根顶替
	rootTagName := ""
	all := s.allRoots()
	for _, root := range s.rootsOf(r) {
		if insideRoot(root, osPath) {
			rootTagName = rootTag(root, all)
			break
		}
	}
	var exp int64
	if ttl > 0 {
		exp = time.Now().Add(time.Duration(ttl) * time.Hour).Unix()
	}
	q := url.Values{}
	q.Set("p", urlPath)
	q.Set("e", strconv.FormatInt(exp, 10))
	q.Set("s", s.shareSignRoot(urlPath, exp, code, rootTagName))
	if rootTagName != "" {
		q.Set("r", rootTagName)
	}
	scheme := "http"
	if s.cfg.SSLCert != "" && s.cfg.SSLKey != "" {
		scheme = "https"
	}
	s.opsLog(r, acc.Name, "shared", urlPath)
	jsonOK(w, http.StatusOK, map[string]interface{}{
		"url":     scheme + "://" + r.Host + "/s?" + q.Encode(),
		"expires": exp,
		"code":    code != "",
	})
}

func (s *Server) shareForm(w http.ResponseWriter, p string, exp int64, wrong bool, name string) {
	msg := ""
	if wrong {
		msg = `<p style="color:#e5484d">提取码不正确</p>`
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	io.WriteString(w, `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>提取文件</title></head>
<body style="font-family:system-ui,sans-serif;background:#111;color:#eee;display:flex;min-height:100vh;align-items:center;justify-content:center">
<form method="post" style="background:#1b1b1b;padding:24px 28px;border-radius:12px;min-width:280px">
<h3 style="margin:0 0 12px">`+html.EscapeString(name)+`</h3>`+msg+`
<label style="display:block;margin-bottom:8px">提取码</label>
<input name="code" autocomplete="off" autofocus style="width:100%;padding:8px;border-radius:8px;border:1px solid #444;background:#0d0d0d;color:#eee">
<button style="margin-top:14px;width:100%;padding:9px;border:0;border-radius:8px;background:#3b82f6;color:#fff">提取</button>
</form></body></html>`)
	_ = p
	_ = exp
}

// handleShare 校验签名 → 校验提取码 → 直接输出文件（不再走权限判断）
func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	p := normalizeURLPath(q.Get("p"))
	exp, _ := strconv.ParseInt(q.Get("e"), 10, 64)
	sig := q.Get("s")
	rootKey := strings.TrimSpace(q.Get("r"))
	if p == "/" || sig == "" {
		http.Error(w, "无效的分享链接", http.StatusBadRequest)
		return
	}
	// 先用空提取码验一次：能对上说明是免提取码链接
	codeOK := shareEqual(sig, s.shareSignRoot(p, exp, "", rootKey))
	if !codeOK {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if s.shareGuard.blocked(host) {
			http.Error(w, "尝试次数过多，请稍后再试", http.StatusTooManyRequests)
			return
		}
		if r.Method == http.MethodPost {
			parseFormAny(r, 1<<20)
			code := formVal(r, "code")
			if shareEqual(sig, s.shareSignRoot(p, exp, code, rootKey)) {
				codeOK = true
				s.shareGuard.reset(host)
			} else {
				s.shareGuard.fail(host)
			}
		}
		if !codeOK {
			s.shareForm(w, p, exp, r.Method == http.MethodPost, filepathBase(p))
			return
		}
	}
	if exp > 0 && time.Now().Unix() > exp {
		http.Error(w, "链接已过期", http.StatusGone)
		return
	}
	// 分享链接由签名授权，可能指向用户的私有根；有根标识就只在该根内解析。
	// 先按唯一标识（可能带哈希）匹配，再兼容旧链接的纯根名
	roots := s.allRoots()
	if rootKey != "" {
		roots = nil
		all := s.allRoots()
		for _, root := range all {
			if strings.EqualFold(rootTag(root, all), rootKey) {
				roots = []string{root}
				break
			}
		}
		if roots == nil {
			// 旧链接：r 里只有根名，且这个名字必须只对应一个根
			for _, root := range all {
				if strings.EqualFold(rootName(root), rootKey) {
					if roots != nil {
						roots = nil
						break
					}
					roots = []string{root}
				}
			}
		}
		if roots == nil {
			http.NotFound(w, r)
			return
		}
	}
	s.servePathIn(w, r, p, false, roots)
}

func filepathBase(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}
