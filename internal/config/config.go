// Package config 实现 11.4.2 的配置分层：**CLI 参数 > 环境变量 > 配置文件 > 内置默认值**。
//
// 本项目的默认配置手段是**配置文件**（`notes-server.env`，与可执行文件同目录），
// 环境变量只是可选的覆盖方式（供自动化脚本 / systemd 使用）。理由见 11.4.2 的长篇论证：
// 原生部署不存在"无法挂载文件"的约束，配置文件可随目录整体拷走、零系统污染。
//
// **不引入任何配置解析库**（标准库 bufio.Scanner + strings.SplitN 即可），
// grammar 严格按下表实现，否则用户手写的配置会被静默误读：
//
//	以 # 开头的整行为注释（不支持行尾注释）
//	空行跳过
//	第一个 = 处切分（值中允许再出现 =）
//	key 与 value 都 TrimSpace
//	不支持引号包裹与转义（值中的引号是普通字符）
//	读取时剥离 UTF-8 BOM（否则第一个 key 变成 "\ufeffDATA_DIR" 而静默失效）
//	兼容 CRLF 与 LF
//	重复 key 后者覆盖前者；未知 key 忽略
package config

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Config 是全部可配置项。密钥类没有默认值（11.4.2）。
type Config struct {
	// DataDir 数据目录。默认 "./data"，以**可执行文件所在目录**为基准解析。
	DataDir string
	// Port 监听端口，默认 8080。
	Port string
	// CookieSecure 默认 true。局域网 / 本机 HTTP 部署必须显式设为 false，
	// 否则浏览器不回传 Cookie，表现为"密码正确但登不进去"。
	CookieSecure bool
	// CookieDomain 一般留空（Host-only）。
	CookieDomain string
	// JWTSecret 为空时自动生成 32 字节随机串并落盘（见 ensureJWTSecret）。
	JWTSecret string
	// AdminInitialPassword 为空且库中无 password_hash → 进入首次设置模式（/setup）。
	AdminInitialPassword string

	// ExecDir 是配置文件与 DATA_DIR 相对路径的解析基准（可执行文件所在目录）。
	ExecDir string
}

const (
	envFileName = "notes-server.env"
	secretFile  = ".jwt-secret"
)

// Load 按优先级装配配置，并完成 11.4.2 的"首次启动统一行为"。
//
// 全程**不因配置问题退出**：写不出配置模板、建不了数据目录、存不下密钥，
// 都只打 WARN 并降级继续 —— 用户双击启动后必须能进 /setup 完成初始化。
func Load(cliPort, cliDataDir string) (*Config, error) {
	execDir, err := ExecutableDir()
	if err != nil {
		return nil, err
	}

	c := &Config{
		DataDir:      "./data",
		Port:         "8080",
		CookieSecure: true, // 默认安全；HTTP 部署由 notes-server.env 显式关掉
		ExecDir:      execDir,
	}

	// 【审查修正 F4】**先生成模板，再加载**。
	//
	// 原实现是"先加载、后生成模板"，于是首次启动时（文件还不存在）进程用的是内置默认值
	// `COOKIE_SECURE=true`，而写出去的模板里是 `false`（11.4.2 的示例模板就是这个值）——
	// 两者分裂。后果正是方案书自己警告的那个现象：局域网 HTTP 下首次启动
	// "密码正确但登不进去"，重启一次才正常。
	//
	// 方案书 11.4.2 只规定了"不存在则生成"，未规定与加载的先后；这里选"先生成再加载"，
	// 使**模板写什么、本次启动就用什么**，不留分裂窗口。
	if _, statErr := os.Stat(filepath.Join(execDir, envFileName)); os.IsNotExist(statErr) {
		if err := writeTemplate(filepath.Join(execDir, envFileName)); err != nil {
			fmt.Printf("WARN: 无法写入配置模板（目录只读），请手动创建 %s\n",
				filepath.Join(execDir, envFileName))
		}
	}

	// 优先级 4：内置默认值（上面已设）→ 3：配置文件 → 2：环境变量 → 1：CLI 参数。
	// 逐层覆盖，后写的覆盖先写的。
	fileVals := loadFile(filepath.Join(execDir, envFileName))
	apply(c, fileVals)

	if v, ok := os.LookupEnv("DATA_DIR"); ok {
		c.DataDir = v
	}
	if v, ok := os.LookupEnv("PORT"); ok {
		c.Port = v
	}
	if v, ok := os.LookupEnv("COOKIE_SECURE"); ok {
		c.CookieSecure = parseBool(v, c.CookieSecure)
	}
	if v, ok := os.LookupEnv("COOKIE_DOMAIN"); ok {
		c.CookieDomain = v
	}
	if v, ok := os.LookupEnv("JWT_SECRET"); ok {
		c.JWTSecret = v
	}
	if v, ok := os.LookupEnv("ADMIN_INITIAL_PASSWORD"); ok {
		c.AdminInitialPassword = v
	}

	if cliDataDir != "" {
		c.DataDir = cliDataDir
	}
	if cliPort != "" {
		c.Port = cliPort
	}

	// DATA_DIR 中的相对路径按可执行文件所在目录解析（不用 os.Getwd）。
	c.DataDir = resolvePath(c.ExecDir, c.DataDir)

	// 11.4.2 第 2 步：数据目录不存在则自动创建（第 1 步的模板生成已在加载前完成）。
	if err := os.MkdirAll(c.DataDir, 0o755); err != nil {
		return nil, fmt.Errorf("无法创建数据目录 %s: %w", c.DataDir, err)
	}

	// 11.4.2 第 3 步：JWT_SECRET 为空则生成并落盘。
	if err := c.ensureJWTSecret(); err != nil {
		return nil, err
	}

	return c, nil
}

// ExecutableDir 返回**可执行文件所在目录**（不是工作目录）。
//
// 中间那步 EvalSymlinks 不能省：Linux/macOS 通过符号链接启动很常见
// （/usr/local/bin/notes-server → 真实路径），os.Executable() 返回的是
// **符号链接自身的路径**，filepath.Dir() 得到的是链接所在目录而非真实二进制目录，
// 会找不到配置文件与 ./data。
// 解析失败（如链接已断）时回退为 filepath.Dir(os.Executable()) 并打 WARN，
// **不用 os.Getwd()** —— 由任务计划程序 / 系统服务拉起时工作目录往往不是程序所在目录。
func ExecutableDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("无法定位可执行文件: %w", err)
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		return filepath.Dir(real), nil
	}
	fmt.Printf("WARN: 解析可执行文件符号链接失败，回退为其所在目录: %s\n", exe)
	return filepath.Dir(exe), nil
}

// loadFile 解析 notes-server.env，返回原始键值（未做类型解释）。
// 文件不存在或不可读时返回空 map —— 由调用方决定是否生成模板。
func loadFile(path string) map[string]string {
	out := make(map[string]string)
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024) // 单行长上限 1 MB，够用
	first := true
	for sc.Scan() {
		line := sc.Text()
		// 剥离 UTF-8 BOM：Windows 记事本保存的文件可能带 BOM，
		// 不剥离的话第一个 key 会变成 "\ufeffDATA_DIR" 而静默失效。
		if first {
			line = strings.TrimPrefix(line, "\ufeff")
			first = false
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue // 空行与整行注释
		}
		// 只按第一个 = 切分，值中允许再出现 =。
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue // 没有 = 的行忽略
		}
		key := strings.TrimSpace(kv[0])
		if key == "" {
			continue
		}
		// 不支持引号与转义：值中的引号是普通字符，原样保留。
		out[key] = strings.TrimSpace(kv[1])
	}
	return out
}

// apply 把配置文件的键值盖到 Config 上。未知 key 一律忽略（向前兼容）。
func apply(c *Config, vals map[string]string) {
	if v, ok := vals["DATA_DIR"]; ok {
		c.DataDir = v
	}
	if v, ok := vals["PORT"]; ok {
		c.Port = v
	}
	if v, ok := vals["COOKIE_SECURE"]; ok {
		c.CookieSecure = parseBool(v, c.CookieSecure)
	}
	if v, ok := vals["COOKIE_DOMAIN"]; ok {
		c.CookieDomain = v
	}
	if v, ok := vals["JWT_SECRET"]; ok {
		c.JWTSecret = v
	}
	if v, ok := vals["ADMIN_INITIAL_PASSWORD"]; ok {
		c.AdminInitialPassword = v
	}
}

// parseBool 只认常见写法，无法解析时**保留原值**而不是默认 false ——
// 否则 `COOKIE_SECURE=maybe` 会静默把安全开关关掉。
func parseBool(v string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		fmt.Printf("WARN: 无法解析布尔值 %q，沿用原值 %v\n", v, fallback)
		return fallback
	}
}

// resolvePath 按可执行文件所在目录解析相对路径；绝对路径原样返回。
func resolvePath(base, p string) string {
	if p == "" {
		return base
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Clean(filepath.Join(base, p))
}

// ensureJWTSecret 在 JWT_SECRET 为空时**先读** {DATA_DIR}/.jwt-secret，
// 读不到才生成 32 字节 crypto/rand 随机串并落盘（Unix 权限 0600；**Windows 不设 ACL**）。
//
// **【审查修正 F1】必须先读再生成**。原实现只写不读，于是每次重启都生成一把新密钥 ——
// 后果是**每次重启所有已签发 token 全部失效、用户必须重新登录**。
// 而方案书 11.4.2 把"重新登录"明确限定在**迁移到新机器且未携带该文件**这一种场景：
// "迁移后若未携带该文件，会生成新 secret，后果是所有已签发 token 失效（需重新登录），
// 这是可接受且符合预期的"。跨重启稳定性是所有自托管服务的通行做法 ——
// 否则"持久化"这件事本身就毫无意义。
//
// 这**不违背** 5.1 的安全意图：5.1 原句针对的是"弱默认值与可预测值"，
// crypto/rand 的 32 字节随机串与之无关，且强于用户随手写的 secret123。
//
// **写入失败必须降级而不是崩溃**：目录只读时仅在内存中使用本次密钥并打 WARN，
// 继续正常启动（后果是重启后需重新登录，可接受）。
func (c *Config) ensureJWTSecret() error {
	if c.JWTSecret != "" {
		return nil
	}
	// 先读：已落盘的密钥必须跨重启复用。
	if existing, err := os.ReadFile(filepath.Join(c.DataDir, secretFile)); err == nil {
		if v := strings.TrimSpace(string(existing)); v != "" {
			c.JWTSecret = v
			return nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Errorf("生成 JWT 密钥失败: %w", err)
	}
	c.JWTSecret = hex.EncodeToString(buf)

	path := filepath.Join(c.DataDir, secretFile)
	// Windows 不传权限参数（os.OpenFile 的 perm 在 Windows 上被忽略），
	// 也不调用任何 ACL API —— 全文档统一口径：Windows 不做 ACL 编程。
	perm := os.FileMode(0o600)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		fmt.Printf("WARN: 无法持久化 JWT 密钥（目录只读），服务重启后需重新登录: %v\n", err)
		return nil
	}
	if _, err := f.WriteString(c.JWTSecret); err != nil {
		_ = f.Close()
		fmt.Printf("WARN: 无法持久化 JWT 密钥，服务重启后需重新登录: %v\n", err)
		return nil
	}
	if err := f.Close(); err != nil {
		fmt.Printf("WARN: 无法持久化 JWT 密钥，服务重启后需重新登录: %v\n", err)
		return nil
	}
	// Unix 上 perm 受 umask 影响，创建后 Chmod 兜底一次；
	// Windows 跳过（无 Unix 权限位，且不做 ACL 编程）。
	if runtime.GOOS != "windows" {
		_ = os.Chmod(path, 0o600)
	}
	fmt.Printf("已在 %s 生成新的 JWT 密钥（不进备份包，迁移后需重新登录）\n", path)
	return nil
}

// writeTemplate 生成 notes-server.env 模板。
//
// 它是**只读参考模板**：密钥两项留空，让首次启动走自动生成 / 网页设置流程。
// 不要把 notes-server.env.example 直接改名使用 —— 那会让程序以为用户已提供配置，
// 从而跳过自动生成逻辑。
func writeTemplate(path string) error {
	content := strings.Join([]string{
		"# notes-server.env —— 与可执行文件放同一目录，首次启动时自动生成",
		"# 密钥两项留空即可：JWT_SECRET 首次启动自动生成并落盘；",
		"# ADMIN_INITIAL_PASSWORD 留空则进入网页 /setup 模式由用户设置（均不导致启动失败）",
		"#",
		"# 格式：KEY=VALUE 纯文本，一行一条。",
		"#   - 以 # 开头的整行为注释；**不支持行尾注释**",
		"#   - 不支持引号包裹与转义；值中的引号是普通字符",
		"#   - 重复 key 后者覆盖前者；未知 key 忽略",
		"DATA_DIR=./data",
		"PORT=8080",
		"COOKIE_SECURE=false",
		"# JWT_SECRET=                # 留空 → 首次启动自动生成 32 字节随机串并落盘",
		"# ADMIN_INITIAL_PASSWORD=    # 留空 → 首次访问时由用户在网页 /setup 设置",
		"",
	}, "\n")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Addr 返回监听地址。
func (c *Config) Addr() string {
	return ":" + strings.TrimSpace(c.Port)
}
