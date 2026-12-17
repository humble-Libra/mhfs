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

// 下面四个构造器把"读字段 / 校验 / 写字段"的样板收敛到一处，表里只留声明
func intSpec(key, label, usage string, restart bool, p func(*Config) *int, lo, hi int) confKeySpec {
	return confKeySpec{Key: key, Label: label, Kind: kNumber, Restart: restart, Usage: usage,
		get: func(c *Config) string { return strconv.Itoa(*p(c)) },
		set: func(c *Config, v string) error {
			n, err := atoiRange(v, lo, hi)
			if err != nil {
				return err
			}
			*p(c) = n
			return nil
		}}
}

func boolSpec(key, label, usage string, restart bool, p func(*Config) *bool) confKeySpec {
	return confKeySpec{Key: key, Label: label, Kind: kSwitch, Restart: restart, Usage: usage,
		get: func(c *Config) string { return boolStr(*p(c)) },
		set: func(c *Config, v string) error {
			b, err := parseSwitch(v)
			if err != nil {
				return err
			}
			*p(c) = b
			return nil
		}}
}

// switchIntSpec 给 file.remove 这类"开关但内部存 0/1"的项用
func switchIntSpec(key, label, usage string, restart bool, p func(*Config) *int) confKeySpec {
	return confKeySpec{Key: key, Label: label, Kind: kSwitch, Restart: restart, Usage: usage,
		get: func(c *Config) string { return boolStr(*p(c) != 0) },
		set: func(c *Config, v string) error {
			b, err := parseSwitch(v)
			if err != nil {
				return err
			}
			if b {
				*p(c) = 1
			} else {
				*p(c) = 0
			}
			return nil
		}}
}

func textSpec(key, label, usage string, restart bool, p func(*Config) *string, required, mustExist bool) confKeySpec {
	return confKeySpec{Key: key, Label: label, Kind: kText, Restart: restart, Usage: usage,
		get: func(c *Config) string { return *p(c) },
		set: func(c *Config, v string) error {
			v = strings.TrimSpace(v)
			if required && v == "" {
				return fmt.Errorf("值不能为空")
			}
			if mustExist && v != "" {
				if _, err := os.Stat(v); err != nil {
					return fmt.Errorf("文件不存在: %s", v)
				}
			}
			*p(c) = v
			return nil
		}}
}

func listSpec(key, label, usage string, restart bool, p func(*Config) *[]string) confKeySpec {
	return confKeySpec{Key: key, Label: label, Kind: kList, Restart: restart, Usage: usage,
		get: func(c *Config) string { return strings.Join(*p(c), "|") },
		set: func(c *Config, v string) error {
			*p(c) = splitList(v)
			return nil
		}}
}

func enumSpec(key, label, usage string, restart bool, p func(*Config) *string) confKeySpec {
	return confKeySpec{Key: key, Label: label, Kind: kEnum, Restart: restart, Usage: usage,
		get: func(c *Config) string { return *p(c) },
		set: func(c *Config, v string) error {
			b, err := parseSwitch(v)
			if err != nil {
				return err
			}
			if b {
				*p(c) = "enable"
			} else {
				*p(c) = "disable"
			}
			return nil
		}}
}

var confKeySpecs = []confKeySpec{
	intSpec("port", "监听端口", "1-65535；1024 以下在 Linux 需 root", true,
		func(c *Config) *int { return &c.Port }, 1, 65535),
	{ // path 要多做一步：拆开后逐个确认目录存在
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
	listSpec("allow", "IP 白名单", "留空=不限制；支持 192.168.1.0/24 与单个 IP", true,
		func(c *Config) *[]string { return &c.Allow }),
	textSpec("log", "操作日志目录", "留空=不记日志；改动需重启程序才生效", true,
		func(c *Config) *string { return &c.LogDir }, false, false),
	textSpec("html.title", "页面标题", "浏览器标签与页面头部显示的文字", false,
		func(c *Config) *string { return &c.HTMLTitle }, true, false),
	textSpec("html.notice", "页面公告", "显示在页面顶部的提示条；留空=不显示", false,
		func(c *Config) *string { return &c.HTMLNotice }, false, false),
	boolSpec("image.preview", "图片预览", "false=图片不再内联预览，点击直接下载", false,
		func(c *Config) *bool { return &c.ImagePreview }),
	enumSpec("folder.download", "目录打包下载", "enable=允许下载整个目录 zip；disable=关闭", false,
		func(c *Config) *string { return &c.FolderDownload }),
	switchIntSpec("file.remove", "允许网页删除", "false=禁止通过网页删除文件与目录", false,
		func(c *Config) *int { return &c.FileRemove }),
	intSpec("max.upload", "单次上传上限", "单位 MB；0=不限制", false,
		func(c *Config) *int { return &c.MaxUpload }, 0, 1<<20),
	intSpec("session.timeout", "会话超时", "单位分钟，登录后多久需要重新登录", false,
		func(c *Config) *int { return &c.SessionTimeout }, 1, 100000),
	listSpec("hidden", "隐藏规则", "名称通配符，用 | 分隔，如 *.log|secret*", false,
		func(c *Config) *[]string { return &c.Hidden }),
	boolSpec("expose.ini", "共享 .ini 文件", "true=允许列出/下载 ini；配置文件本体始终屏蔽", false,
		func(c *Config) *bool { return &c.ExposeINI }),
	textSpec("ssl.cert", "SSL 证书", "证书文件路径；与 ssl.key 同时给出才启用 HTTPS", true,
		func(c *Config) *string { return &c.SSLCert }, false, true),
	textSpec("ssl.key", "SSL 私钥", "私钥文件路径；与 ssl.cert 同时给出才启用 HTTPS", true,
		func(c *Config) *string { return &c.SSLKey }, false, true),
	textSpec("lang", "界面语言", "zh=中文 en=英文 auto=跟随浏览器", false,
		func(c *Config) *string { return &c.Lang }, false, false),
	listSpec("default.docs", "目录默认文档", "访问目录时自动打开的文件名，用 | 分隔；留空=不启用；URL 末尾加 ~nodefault 可跳过", false,
		func(c *Config) *[]string { return &c.DefaultDocs }),
	boolSpec("html.gzip", "HTML gzip 压缩", "true=对 HTML/JSON/CSS/JS 等文本响应做 gzip 压缩（需浏览器支持）", false,
		func(c *Config) *bool { return &c.HTMLGzip }),
	boolSpec("upload.autonumber", "上传同名自动编号", "true=上传同名文件时自动改名为 name (1).ext，不覆盖", false,
		func(c *Config) *bool { return &c.UploadAutoNum }),
	intSpec("min.free.space", "最小磁盘余量", "单位 MB；上传前可用空间低于该值则拒绝，0=不检查", false,
		func(c *Config) *int { return &c.MinFreeSpace }, 0, 1<<20),
	listSpec("upload.filter", "上传过滤掩码", "文件名通配符，用 | 分隔，命中即拒绝上传；*.lnk 始终拒绝", false,
		func(c *Config) *[]string { return &c.UploadFilter }),
	textSpec("vfs.file", "虚拟目录定义文件", "hfs.vfs 格式；留空=配置文件同目录下的 hfs.vfs（不存在则不启用），改动需重启", true,
		func(c *Config) *string { return &c.VFSFile }, false, true),
	listSpec("ban.list", "IP 黑名单", "IP 或 CIDR，用 | 分隔，命中直接 403；改动立即生效", false,
		func(c *Config) *[]string { return &c.BanList }),
	listSpec("referer.allow", "防盗链来源白名单", "允许的来源主机（含子域），用 | 分隔；留空=不检查；空 Referer 与同站请求放行", false,
		func(c *Config) *[]string { return &c.RefererAllow }),
	boolSpec("robots", "禁止爬虫（robots.txt）", "true=提供 /robots.txt 并写 Disallow: /（HFS 的 Stop spiders）", false,
		func(c *Config) *bool { return &c.Robots }),
	intSpec("max.conn", "每 IP 并发上限", "同一 IP 同时进行的请求数上限；0=不限制", false,
		func(c *Config) *int { return &c.MaxConn }, 0, 1<<20),
	intSpec("max.speed", "单连接限速", "单位 KB/s；文件下载/预览按该速度节流；0=不限制", false,
		func(c *Config) *int { return &c.MaxSpeed }, 0, 1<<30),
	textSpec("events.file", "事件钩子文件", "hfs.events 格式，每行“事件=命令”；留空=配置目录下的 hfs.events（不存在则不启用）", true,
		func(c *Config) *string { return &c.EventsFile }, false, true),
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
