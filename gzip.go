package main

import (
	"compress/gzip"
	"net/http"
	"strings"
)

// gzipResponseWriter 延迟决定是否压缩：等到处理器写好 Content-Type / 状态码，
// 在 WriteHeader 时判断类型与长度，再决定是否套 gzip.Writer。
type gzipResponseWriter struct {
	http.ResponseWriter
	gz       *gzip.Writer
	decided  bool
	compress bool
	wrote    bool
}

func (g *gzipResponseWriter) decide(code int) {
	if g.decided {
		return
	}
	g.decided = true
	h := g.Header()
	ct := h.Get("Content-Type")
	// http.FileServer 有时把类型放在 Content-Type 之前不设置，靠首包嗅探；
	// 这种情况不做压缩，保证下载/预览不出现长度不一致。
	if code != http.StatusOK || !compressibleType(ct) || h.Get("Content-Encoding") != "" {
		return
	}
	if h.Get("Content-Disposition") != "" && !strings.HasPrefix(strings.ToLower(h.Get("Content-Disposition")), "inline") {
		return
	}
	if h.Get("Content-Length") != "" && strings.TrimSpace(h.Get("Content-Length")) == "0" {
		return
	}
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	h.Add("Vary", "Accept-Encoding")
	g.compress = true
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wrote {
		return
	}
	g.wrote = true
	g.decide(code)
	g.ResponseWriter.WriteHeader(code)
	if g.compress {
		g.gz = gzip.NewWriter(g.ResponseWriter)
	}
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wrote {
		g.WriteHeader(http.StatusOK)
	}
	if g.gz != nil {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

// finish 结束 gzip 流；必须在处理器返回后调用
func (g *gzipResponseWriter) finish() {
	if g.gz != nil {
		g.gz.Close()
		g.gz = nil
	}
}

func (g *gzipResponseWriter) Flush() {
	if g.gz != nil {
		g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
