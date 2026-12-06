package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// confKind 决定 help 里怎么显示取值、以及 set 时怎么校验
type confKind int

const (
	kText   confKind = iota // 任意字符串
	kNumber                 // 整数
	kSwitch                 // true / false
	kList                   // 用 | 分隔的列表
	kEnum                   // enable / disable
)

// confKeySpec 是所有配置项的唯一登记处：
// help 的配置清单、show 的当前值、set 的校验与写回、Save 的落盘，全部从这张表生成，
// 避免出现"ini 里能写、控制台不认"或"控制台能改、保存时被丢掉"的情况。
type confKeySpec struct {
	Key     string
	Label   string
	Kind    confKind
	Restart bool // 改完需要 restart（或重启程序）才生效
	Usage   string
	get     func(*Config) string
	set     func(*Config, string) error
}

var confKeySpecs = []confKeySpec{
	{
		Key: "port", Label: "监听端口", Kind: kNumber, Restart: true,
		Usage: "1-65535；1024 以下在 Linux 需 root",
		get:   func(c *Config) string { return strconv.Itoa(c.Port) },
		set: func(c *Config, v string) error {
			n, err := atoiRange(v, 1, 65535)
			if err != nil {
				return err
			}
			c.Port = n
			return nil
		},
	},
	{
		Key: "path", Label: "共享目录", Kind: kList,
		Usage: `多个用 | 分隔，如 D:\share|E:\pub`,
		get:   func(c *Config) string { return strings.Join(c.RootPaths, "|") },
		set: func(c *Config, v string) error {
			if strings.TrimSpace(v) == "" {
				return fmt.Errorf("值不能为空")
			}
			paths := splitPaths(v)
			for _, p := range paths {
				if st, err := os.Stat(p); err != nil || !st.IsDir() {
					return fmt.Errorf("目录不存在: %s", p)
				}
			}
			c.RootPaths = paths
			return nil
		},
	},
	{
		Key: "allow", Label: "IP 白名单", Kind: kList, Restart: true,
		Usage: "留空=不限制；支持 192.168.1.0/24 与单个 IP",
		get:   func(c *Config) string { return strings.Join(c.Allow, "|") },
		set: func(c *Config, v string) error {
			c.Allow = splitList(v)
			return nil
		},
	},
	{
		Key: "log", Label: "操作日志目录", Kind: kText, Restart: true,
		Usage: "留空=不记日志；改动需重启程序才生效",
		get:   func(c *Config) string { return c.LogDir },
		set: func(c *Config, v string) error {
			c.LogDir = strings.TrimSpace(v)
			return nil
		},
	},
	{
		Key: "html.title", Label: "页面标题", Kind: kText,
		Usage: "浏览器标签与页面头部显示的文字",
		get:   func(c *Config) string { return c.HTMLTitle },
		set: func(c *Config, v string) error {
			if strings.TrimSpace(v) == "" {
				return fmt.Errorf("值不能为空")
			}
			c.HTMLTitle = v
			return nil
		},
	},
	{
		Key: "html.notice", Label: "页面公告", Kind: kText,
		Usage: "显示在页面顶部的提示条；留空=不显示",
		get:   func(c *Config) string { return c.HTMLNotice },
		set: func(c *Config, v string) error {
			c.HTMLNotice = strings.TrimSpace(v)
			return nil
		},
	},
	{
		Key: "image.preview", Label: "图片预览", Kind: kSwitch,
		Usage: "false=图片不再内联预览，点击直接下载",
		get:   func(c *Config) string { return boolStr(c.ImagePreview) },
		set: func(c *Config, v string) error {
			b, err := parseSwitch(v)
			if err != nil {
				return err
			}
			c.ImagePreview = b
			return nil
		},
	},
	{
		Key: "folder.download", Label: "目录打包下载", Kind: kEnum,
		Usage: "enable=允许下载整个目录 zip；disable=关闭",
		get:   func(c *Config) string { return c.FolderDownload },
		set: func(c *Config, v string) error {
			b, err := parseSwitch(v)
			if err != nil {
				return err
			}
			if b {
				c.FolderDownload = "enable"
			} else {
				c.FolderDownload = "disable"
			}
			return nil
		},
	},
	{
		Key: "file.remove", Label: "允许网页删除", Kind: kSwitch,
		Usage: "false=禁止通过网页删除文件与目录",
		get:   func(c *Config) string { return boolStr(c.FileRemove != 0) },
		set: func(c *Config, v string) error {
			b, err := parseSwitch(v)
			if err != nil {
				return err
			}
			if b {
				c.FileRemove = 1
			} else {
				c.FileRemove = 0
			}
			return nil
		},
	},
	{
		Key: "max.upload", Label: "单次上传上限", Kind: kNumber,
		Usage: "单位 MB；0=不限制",
		get:   func(c *Config) string { return strconv.Itoa(c.MaxUpload) },
		set: func(c *Config, v string) error {
			n, err := atoiRange(v, 0, 1<<20)
			if err != nil {
				return err
			}
			c.MaxUpload = n
			return nil
		},
	},
	{
		Key: "session.timeout", Label: "会话超时", Kind: kNumber,
		Usage: "单位分钟，登录后多久需要重新登录",
		get:   func(c *Config) string { return strconv.Itoa(c.SessionTimeout) },
		set: func(c *Config, v string) error {
			n, err := atoiRange(v, 1, 100000)
			if err != nil {
				return err
			}
			c.SessionTimeout = n
			return nil
		},
	},
	{
		Key: "hidden", Label: "隐藏规则", Kind: kList,
		Usage: "名称通配符，用 | 分隔，如 *.log|secret*",
		get:   func(c *Config) string { return strings.Join(c.Hidden, "|") },
		set: func(c *Config, v string) error {
			c.Hidden = splitList(v)
			return nil
		},
	},
	{
		Key: "expose.ini", Label: "共享 .ini 文件", Kind: kSwitch,
		Usage: "true=允许列出/下载 ini；配置文件本体始终屏蔽",
		get:   func(c *Config) string { return boolStr(c.ExposeINI) },
		set: func(c *Config, v string) error {
			b, err := parseSwitch(v)
			if err != nil {
				return err
			}
			c.ExposeINI = b
			return nil
		},
	},
	{
		Key: "ssl.cert", Label: "SSL 证书", Kind: kText, Restart: true,
		Usage: "证书文件路径；与 ssl.key 同时给出才启用 HTTPS",
		get:   func(c *Config) string { return c.SSLCert },
		set: func(c *Config, v string) error {
			v = strings.TrimSpace(v)
			if v != "" {
				if _, err := os.Stat(v); err != nil {
					return fmt.Errorf("文件不存在: %s", v)
				}
			}
			c.SSLCert = v
			return nil
		},
	},
	{
		Key: "ssl.key", Label: "SSL 私钥", Kind: kText, Restart: true,
		Usage: "私钥文件路径；与 ssl.cert 同时给出才启用 HTTPS",
		get:   func(c *Config) string { return c.SSLKey },
		set: func(c *Config, v string) error {
			v = strings.TrimSpace(v)
			if v != "" {
				if _, err := os.Stat(v); err != nil {
					return fmt.Errorf("文件不存在: %s", v)
				}
			}
			c.SSLKey = v
			return nil
		},
	},
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func atoiRange(v string, lo, hi int) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0, fmt.Errorf("需要整数")
	}
	if n < lo || n > hi {
		return 0, fmt.Errorf("取值范围 %d-%d", lo, hi)
	}
	return n, nil
}

// parseSwitch 接受 true/false、1/0、on/off、enable/disable、y/n
func parseSwitch(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "on", "enable", "enabled", "y", "yes", "是":
		return true, nil
	case "false", "0", "off", "disable", "disabled", "n", "no", "否":
		return false, nil
	}
	return false, fmt.Errorf("需要 true/false（也接受 1/0、on/off、enable/disable）")
}

func findConfKey(key string) *confKeySpec {
	key = strings.ToLower(strings.TrimSpace(key))
	for i := range confKeySpecs {
		if confKeySpecs[i].Key == key {
			return &confKeySpecs[i]
		}
	}
	return nil
}

// confGet 读取某个配置项的当前值
func (cfg *Config) confGet(key string) (string, bool) {
	spec := findConfKey(key)
	if spec == nil {
		return "", false
	}
	cfg.mu.RLock()
	defer cfg.mu.RUnlock()
	return spec.get(cfg), true
}

// confSet 校验并写入某个配置项；返回是否需要 restart 才生效
func (cfg *Config) confSet(key, val string) (restart bool, err error) {
	spec := findConfKey(key)
	if spec == nil {
		return false, fmt.Errorf("不支持的配置项: %s", key)
	}
	cfg.mu.Lock()
	defer cfg.mu.Unlock()
	if err := spec.set(cfg, val); err != nil {
		return false, err
	}
	return spec.Restart, nil
}

// padRight 按终端显示宽度补空格（CJK 算 2 格），让 help/show 对齐
func padRight(s string, w int) string {
	width := 0
	for _, r := range s {
		if r > 0x2E7F {
			width += 2
		} else {
			width++
		}
	}
	if width >= w {
		return s
	}
	return s + strings.Repeat(" ", w-width)
}
