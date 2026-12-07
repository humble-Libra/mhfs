package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

var jwtSecret = func() []byte {
	b := make([]byte, 32)
	rand.Read(b)
	return b
}()

type jwtClaims struct {
	Acc string `json:"acc"`
	Exp int64  `json:"exp"`
	Ver int    `json:"v,omitempty"`
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func signJWTExp(acc string, ver int, exp time.Time) string {
	header := b64([]byte(`{"alg":"HS256","typ":"JWT"}`))
	claims := jwtClaims{Acc: acc, Exp: exp.Unix(), Ver: ver}
	cb, _ := json.Marshal(claims)
	payload := b64(cb)
	mac := hmac.New(sha256.New, jwtSecret)
	mac.Write([]byte(header + "." + payload))
	return header + "." + payload + "." + b64(mac.Sum(nil))
}

// verifyJWT 返回账户名、密码版本与是否有效；版本由调用方与账户当前值比对
func verifyJWT(tok string) (string, int, bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return "", 0, false
	}
	mac := hmac.New(sha256.New, jwtSecret)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	want := b64(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(want), []byte(parts[2])) != 1 {
		return "", 0, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", 0, false
	}
	var c jwtClaims
	if json.Unmarshal(raw, &c) != nil {
		return "", 0, false
	}
	if c.Exp > 0 && time.Now().Unix() > c.Exp {
		return "", 0, false
	}
	return c.Acc, c.Ver, true
}

func safeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// loginGuard 简单的登录失败限速：同一来源 5 分钟内失败 5 次即暂时锁定
type loginGuard struct {
	mu    sync.Mutex
	fails map[string][]time.Time
}

func newLoginGuard() *loginGuard {
	return &loginGuard{fails: map[string][]time.Time{}}
}

const (
	guardWindow = 5 * time.Minute
	guardLimit  = 5
)

func (g *loginGuard) blocked(ip string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	var keep []time.Time
	for _, t := range g.fails[ip] {
		if now.Sub(t) < guardWindow {
			keep = append(keep, t)
		}
	}
	g.fails[ip] = keep
	return len(keep) >= guardLimit
}

func (g *loginGuard) fail(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fails[ip] = append(g.fails[ip], time.Now())
}

func (g *loginGuard) reset(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.fails, ip)
}
