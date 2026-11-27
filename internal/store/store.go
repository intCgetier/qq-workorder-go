// Package store 负责 SQLite 持久化：订单、附件、客服会话、QQ 通知队列。
package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store 包装 SQLite 连接。
type Store struct {
	db *sql.DB
	tz *time.Location
}

// Open 打开（必要时创建）数据库并执行 schema。
func Open(path string, tz *time.Location) (*Store, error) {
	if tz == nil {
		tz = time.Local
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.ToSlash(path) +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// 单连接：写入串行化，避免 SQLITE_BUSY；本站流量小，足够。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化数据库失败: %w", err)
	}
	return &Store{db: db, tz: tz}, nil
}

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

// Ping 健康检查。
func (s *Store) Ping() error { return s.db.Ping() }

// DB 暴露底层连接，供测试/运维做只读诊断查询。
func (s *Store) DB() *sql.DB { return s.db }

// Now 返回本地时间字符串（与 Python 版一致：YYYY-MM-DD HH:MM:SS）。
func (s *Store) Now() string {
	return time.Now().In(s.tz).Format("2006-01-02 15:04:05")
}

// Today 返回本地日期。
func (s *Store) Today() string {
	return time.Now().In(s.tz).Format("2006-01-02")
}

// Location 返回时区。
func (s *Store) Location() *time.Location { return s.tz }

func randomToken(bytesLen int) (string, error) {
	buf := make([]byte, bytesLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// randomCode 生成订单号里的随机段，去掉容易看错的 0/O/1/I。
func randomCode(n int) (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	for i, b := range buf {
		buf[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(buf), nil
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}
