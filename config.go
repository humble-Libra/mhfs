package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Account 对应 ini 中的 [name] 段
type Account struct {
	Name     string
	Password string
	Rules    map[string][]string // default / none / r / w / d
	// Ver 密码版本：改一次密码就 +1，签出的 JWT 里带着它，
	// 对不上即视为失效——否则改完密码，旧 cookie 还能用到过期
	Ver int
}

// Config 汇总命令行与 ini 配置（可由管理控制台并发修改，读取需持锁）
type Config struct {
	mu             sync.RWMutex
	Port           int
	RootPaths      []string
	Allow          []string
	LogDir         string
	HTMLTitle      string
	HTMLNotice     string
	ImagePreview   bool
	FolderDownload string
	SSLCert        string
	SSLKey         string
	SessionTimeout int
	FileRemove     int
	MaxUpload      int      // 单请求上传上限（MB），0 表示不限制
	Hidden         []string // 列表中隐藏的名称/通配符
	ExposeINI      bool     // 允许共享 .ini 文件（默认关闭，防止配置里的口令泄露）
	Accounts       map[string]*Account
	Order          []string
	ConfFile       string
}

func defaultConfig() *Config {
	return &Config{
		Port:           80,
		RootPaths:      []string{"."},
		FolderDownload: "enable",
		ImagePreview:   true,
		SessionTimeout: 30,
		FileRemove:     1,
		MaxUpload:      2048,
		Accounts:       map[string]*Account{},
		HTMLTitle:      "Mini File",
	}
}

func splitPaths(s string) []string {
	var out []string
	for _, p := range strings.Split(s, "|") {
		p = strings.TrimSpace(p)
		p = strings.Trim(p, "\"")
		if p == "" {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil {
			out = append(out, abs)
		}
	}
	if len(out) == 0 {
		out = []string{"."}
	}
	return out
}

func trimQuotes(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

// loadConfig 解析 ini：全局键 + [账户] 段，同一键可重复出现（rule.*）
func loadConfig(path string, cfg *Config) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	txt := strings.TrimPrefix(string(raw), "\ufeff")
	section := ""
	skipSection := false
	for _, line := range strings.Split(txt, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			skipSection = false
			if _, ok := cfg.Accounts[section]; !ok {
				// [guest] 和 [Guest] 并存时，后者整体忽略：原来两个都建进 map，
				// 匿名命中了哪个取决于遍历顺序，等于规则随机
				if prev, dup := cfg.findNameFold(section); dup {
					fmt.Printf("[警告] 账户段 [%s] 与已出现的 [%s] 重名（仅大小写不同），后者整段忽略\n", section, prev)
					skipSection = true
					continue
				}
				cfg.Accounts[section] = &Account{Name: section, Rules: map[string][]string{}}
				cfg.Order = append(cfg.Order, section)
			}
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := trimQuotes(v)

		// expose.ini 是全局开关，写在哪个位置都认（常见做法是直接追加到文件末尾，
		// 若按段解析会被当成账户键而静默失效）
		if key == "expose.ini" {
			if b, err := parseSwitch(val); err == nil {
				cfg.ExposeINI = b
			}
			continue
		}

		if skipSection {
			continue
		}

		if section == "" {
			switch key {
			case "port":
				fmt.Sscanf(val, "%d", &cfg.Port)
			case "path":
				if val != "" {
					cfg.RootPaths = splitPaths(val)
				}
			case "allow":
				cfg.Allow = append(cfg.Allow, splitList(val)...)
			case "log":
				cfg.LogDir = val
			case "html.title":
				if val != "" {
					cfg.HTMLTitle = val
				}
			case "html.notice":
				cfg.HTMLNotice = val
			case "image.preview":
				// 兼容 true/1/on/enable，写错时保持默认，不静默变成 false
				if b, err := parseSwitch(val); err == nil {
					cfg.ImagePreview = b
				}
			case "folder.download":
				if b, err := parseSwitch(val); err == nil {
					if b {
						cfg.FolderDownload = "enable"
					} else {
						cfg.FolderDownload = "disable"
					}
				}
			case "ssl.cert":
				cfg.SSLCert = val
			case "ssl.key":
				cfg.SSLKey = val
			case "session.timeout":
				fmt.Sscanf(val, "%d", &cfg.SessionTimeout)
			case "file.remove":
				// 兼容 1/0 与 true/false
				if b, err := parseSwitch(val); err == nil {
					if b {
						cfg.FileRemove = 1
					} else {
						cfg.FileRemove = 0
					}
				}
			case "max.upload":
				fmt.Sscanf(val, "%d", &cfg.MaxUpload)
			case "hidden":
				cfg.Hidden = append(cfg.Hidden, splitList(val)...)
			}
			continue
		}

		acc := cfg.Accounts[section]
		switch {
		case key == "password":
			acc.Password = val
		case strings.HasPrefix(key, "rule."):
			name := strings.TrimPrefix(key, "rule.")
			acc.Rules[name] = append(acc.Rules[name], splitList(val)...)
		}
	}
	return nil
}

func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, "|") {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
