package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ---------------------------------------------------------------- IP 黑名单

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return strings.Trim(host, "[]")
}

func parseIPRules(list []string) (ips []net.IP, nets []*net.IPNet) {
	for _, a := range list {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if strings.Contains(a, "/") {
			if _, n, err := net.ParseCIDR(a); err == nil {
				nets = append(nets, n)
			}
		} else if ip := net.ParseIP(a); ip != nil {
			ips = append(ips, ip)
		}
	}
	return
}

// banFilter 命中 ban.list 的客户端直接 403（在 allow 白名单之前判断）
func (s *Server) banFilter(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.cfg.mu.RLock()
		list := append([]string(nil), s.cfg.BanList...)
		s.cfg.mu.RUnlock()
		if len(list) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		ip := net.ParseIP(clientIP(r))
		ips, nets := parseIPRules(list)
		banned := false
		for _, x := range ips {
			if ip != nil && x.Equal(ip) {
				banned = true
			}
		}
		for _, n := range nets {
			if ip != nil && n.Contains(ip) {
				banned = true
			}
		}
		if banned {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------- 每 IP 并发上限

// connLimit 限制同一 IP 同时进行中的请求数，超过返回 429；不区分接口
func (s *Server) connLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.cfg.mu.RLock()
		max := s.cfg.MaxConn
		s.cfg.mu.RUnlock()
		if max <= 0 {
			next.ServeHTTP(w, r)
			return
		}
		ip := clientIP(r)
		s.connMu.Lock()
		if s.conns == nil {
			s.conns = map[string]int{}
		}
		if s.conns[ip] >= max {
			s.connMu.Unlock()
			w.Header().Set("Retry-After", "1")
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			return
		}
		s.conns[ip]++
		s.connMu.Unlock()
		defer func() {
			s.connMu.Lock()
			if s.conns[ip] > 0 {
				s.conns[ip]--
			}
			if s.conns[ip] == 0 {
				delete(s.conns, ip)
			}
			s.connMu.Unlock()
		}()
		next.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------- robots.txt

const robotsBody = "User-agent: *\nDisallow: /\n"

func (s *Server) serveRobots(w http.ResponseWriter, r *http.Request) {
	s.cfg.mu.RLock()
	on := s.cfg.Robots
	s.cfg.mu.RUnlock()
	if !on {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		fmt.Fprint(w, robotsBody)
	}
}

// ---------------------------------------------------------------- 限速输出

// rateWriter 给响应输出按字节限速（令牌桶的朴素实现：写完一段就按平均速率补睡）
type rateWriter struct {
	http.ResponseWriter
	bps   int64
	start time.Time
	sent  int64
}

func newRateWriter(w http.ResponseWriter, kbps int) http.ResponseWriter {
	if kbps <= 0 {
		return w
	}
	return &rateWriter{ResponseWriter: w, bps: int64(kbps) << 10, start: time.Now()}
}

func (rw *rateWriter) Write(p []byte) (int, error) {
	n, err := rw.ResponseWriter.Write(p)
	if n > 0 && rw.bps > 0 {
		rw.sent += int64(n)
		want := time.Duration(float64(rw.sent) / float64(rw.bps) * float64(time.Second))
		if d := want - time.Since(rw.start); d > 0 {
			time.Sleep(d)
		}
	}
	return n, err
}

func (rw *rateWriter) Flush() {
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// ---------------------------------------------------------------- 事件钩子

// loadEventHooks 解析 hfs.events：每行 "事件=命令"，#/; 开头为注释。
// 支持事件：upload / delete / rename / mkdir / text（不区分大小写）。
func loadEventHooks(path string) map[string][]string {
	out := map[string][]string{}
	if path == "" {
		return out
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	if len(raw) > 256<<10 {
		raw = raw[:256<<10]
	}
	txt := strings.TrimPrefix(string(raw), "\ufeff")
	for _, line := range strings.Split(txt, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		ev, cmd, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		ev = strings.ToLower(strings.TrimSpace(ev))
		cmd = strings.TrimSpace(cmd)
		if ev == "" || cmd == "" {
			continue
		}
		out[ev] = append(out[ev], cmd)
	}
	return out
}

// expandEventCmd 替换命令里的占位符：
// %event% %path% %url% %os% %name% %user% %ip%
func expandEventCmd(cmd string, vars map[string]string) string {
	pairs := []string{}
	for _, k := range []string{"event", "path", "url", "os", "name", "user", "ip"} {
		pairs = append(pairs, "%"+k+"%", vars[k])
	}
	return strings.NewReplacer(pairs...).Replace(cmd)
}

func (s *Server) eventsPath() string {
	s.cfg.mu.RLock()
	ef := strings.TrimSpace(s.cfg.EventsFile)
	s.cfg.mu.RUnlock()
	if ef != "" {
		if abs, err := filepath.Abs(ef); err == nil {
			return abs
		}
		return ef
	}
	if s.cfg.ConfFile != "" {
		return filepath.Join(filepath.Dir(s.cfg.confPath()), "hfs.events")
	}
	return ""
}

// runEventCommand 执行单条事件钩子命令（平台差异见 eventcmd_*.go）
func runEventCommand(cmdline string, env []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := newEventCmd(ctx, cmdline)
	c.Env = append(os.Environ(), env...)
	_ = c.Run()
}

// fireEvent 异步执行事件钩子，不阻塞请求；单个钩子超时 10 秒
func (s *Server) fireEvent(r *http.Request, event, urlPath, osPath, name string) {
	if s == nil || s.cfg == nil {
		return
	}
	hooks := loadEventHooks(s.eventsPath())[strings.ToLower(event)]
	if len(hooks) == 0 {
		return
	}
	ip := ""
	if r != nil {
		ip = clientIP(r)
	}
	user := ""
	if r != nil {
		user = userName(r)
	}
	vars := map[string]string{
		"event": strings.ToLower(event),
		"path":  urlPath,
		"url":   urlPath,
		"os":    osPath,
		"name":  name,
		"user":  user,
		"ip":    ip,
	}
	for _, h := range hooks {
		cmdline := expandEventCmd(h, vars)
		env := append([]string(nil),
			"MHFS_EVENT="+vars["event"], "MHFS_PATH="+urlPath, "MHFS_OS_PATH="+osPath,
			"MHFS_NAME="+name, "MHFS_USER="+user, "MHFS_IP="+ip)
		go runEventCommand(cmdline, env)
	}
}
