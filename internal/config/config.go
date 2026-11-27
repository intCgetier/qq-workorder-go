// Package config 读取环境变量，生成网站运行配置。
package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config 是网站运行所需的全部配置。
type Config struct {
	Host              string
	Port              int
	BaseURL           string
	DataDir           string
	SiteJSON          string
	TrackSalt         string
	Timezone          string
	MaxUploadMB       int
	MaxFiles          int
	TrustProxy        bool
	AdminPassword     string
	AdminSessionHours int
	AIBaseURL         string
	AIModel           string
	AIKey             string
	AITimeout         time.Duration

	// QQ 官方机器人
	QQAppID       string
	QQAppSecret   string
	StaffGroup    string
	StaffOpenIDs  map[string]bool
	BotAllowC2C   bool
	OutboxSeconds int
}

// Addr 返回监听地址。
func (c Config) Addr() string {
	return fmt.Sprintf("%s:%d", c.Host, c.Port)
}

// MaxUploadBytes 是单文件上限。
func (c Config) MaxUploadBytes() int64 {
	return int64(c.MaxUploadMB) * 1024 * 1024
}

// Load 读取配置并确保数据目录存在。
func Load() (Config, error) {
	c := Config{
		Host:        env("WORKORDER_HOST", "127.0.0.1"),
		Port:        envInt("WORKORDER_PORT", 8080),
		BaseURL:     strings.TrimRight(env("WORKORDER_BASE_URL", "http://127.0.0.1:8080"), "/"),
		DataDir:     env("WORKORDER_DATA_DIR", "./data"),
		SiteJSON:    env("WORKORDER_SITE_JSON", ""),
		TrackSalt:   env("WORKORDER_TRACK_SALT", ""),
		Timezone:    env("WORKORDER_TZ", "Asia/Shanghai"),
		MaxUploadMB: envInt("WORKORDER_MAX_UPLOAD_MB", 20),
		MaxFiles:    envInt("WORKORDER_MAX_FILES", 5),
		TrustProxy:  envBool("WORKORDER_TRUST_PROXY", false),

		AdminPassword:     env("WORKORDER_ADMIN_PASSWORD", ""),
		AdminSessionHours: envInt("WORKORDER_ADMIN_SESSION_HOURS", 12),

		AIBaseURL: strings.TrimRight(env("WORKORDER_AI_BASE_URL", ""), "/"),
		AIModel:   env("WORKORDER_AI_MODEL", ""),
		AIKey:     env("WORKORDER_AI_API_KEY", ""),
		AITimeout: time.Duration(envInt("WORKORDER_AI_TIMEOUT_SEC", 20)) * time.Second,

		QQAppID:       env("QQ_APP_ID", ""),
		QQAppSecret:   env("QQ_APP_SECRET", ""),
		StaffGroup:    env("WORKORDER_STAFF_GROUP", ""),
		StaffOpenIDs:  envSet("WORKORDER_STAFF_OPENIDS"),
		BotAllowC2C:   envBool("WORKORDER_BOT_ALLOW_C2C", false),
		OutboxSeconds: envInt("WORKORDER_OUTBOX_SECONDS", 2),
	}
	if c.Port < 1 || c.Port > 65535 {
		return c, fmt.Errorf("WORKORDER_PORT 不合法：%d", c.Port)
	}
	if c.MaxUploadMB < 1 || c.MaxUploadMB > 200 {
		return c, fmt.Errorf("WORKORDER_MAX_UPLOAD_MB 需在 1~200 之间")
	}
	if c.MaxFiles < 1 || c.MaxFiles > 9 {
		return c, fmt.Errorf("WORKORDER_MAX_FILES 需在 1~9 之间")
	}
	if c.AdminSessionHours < 1 || c.AdminSessionHours > 72 {
		return c, fmt.Errorf("WORKORDER_ADMIN_SESSION_HOURS 需在 1~72 之间")
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil {
		return c, fmt.Errorf("WORKORDER_TZ 不合法：%w", err)
	}
	if c.SiteJSON == "" {
		c.SiteJSON = filepath.Join(c.DataDir, "site.json")
	}
	if err := os.MkdirAll(filepath.Join(c.DataDir, "attachments"), 0o755); err != nil {
		return c, err
	}
	if err := os.MkdirAll(filepath.Join(c.DataDir, "chat"), 0o755); err != nil {
		return c, err
	}
	if err := os.MkdirAll(filepath.Join(c.DataDir, "site"), 0o755); err != nil {
		return c, err
	}
	if c.TrackSalt == "" {
		salt, err := loadOrCreateSalt(filepath.Join(c.DataDir, "track_salt"))
		if err != nil {
			return c, err
		}
		c.TrackSalt = salt
	}
	return c, nil
}

func loadOrCreateSalt(path string) (string, error) {
	if data, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(data))) >= 32 {
		return strings.TrimSpace(string(data)), nil
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	salt := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(salt), 0o600); err != nil {
		return "", err
	}
	return salt, nil
}

// IsStaff 判断某个 QQ 用户是否是员工（配置名单或群主/管理员）。
func (c Config) IsStaff(openid, role string) bool {
	if openid != "" && c.StaffOpenIDs[openid] {
		return true
	}
	return role == "owner" || role == "admin"
}

func envSet(key string) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Split(env(key, ""), ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out[part] = true
		}
	}
	return out
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func envInt(key string, def int) int {
	v, ok := os.LookupEnv(key)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	return n
}

func envBool(key string, def bool) bool {
	v, ok := os.LookupEnv(key)
	if !ok {
		return def
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}
