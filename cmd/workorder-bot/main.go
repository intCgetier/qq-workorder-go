// Command workorder-bot 启动 QQ 官方机器人：订单指令、客服指令、网站通知消费。
package main

import (
	"context"
	"log"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/tencent-connect/botgo"

	"workorder/internal/bot"
	"workorder/internal/config"
	"workorder/internal/qqlog"
	"workorder/internal/store"
)

func main() {
	botgo.SetLogger(qqlog.New(nil))
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("配置错误: %v", err)
	}
	tz, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		log.Fatalf("时区错误: %v", err)
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "workorder.db"), tz)
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := bot.Run(ctx, cfg, st, log.Default()); err != nil {
		log.Fatalf("机器人退出: %v", err)
	}
	log.Println("已退出")
}
