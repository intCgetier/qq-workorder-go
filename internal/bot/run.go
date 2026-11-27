package bot

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/tencent-connect/botgo/token"

	"workorder/internal/config"
	"workorder/internal/qqapi"
	"workorder/internal/qqws"
	"workorder/internal/store"
)

const groupIntent = 1 << 25 // GROUP_AND_C2C_EVENT

// Run 启动 QQ 机器人：自建 WS 长连接（已验证可收群消息）+ 指令处理 + outbox 消费。
func Run(ctx context.Context, cfg config.Config, st *store.Store, logger *log.Logger) error {
	if logger == nil {
		logger = log.Default()
	}
	if cfg.QQAppID == "" || cfg.QQAppSecret == "" {
		return errors.New("缺少 QQ_APP_ID / QQ_APP_SECRET")
	}
	if cfg.StaffGroup == "" && !(cfg.BotAllowC2C && len(cfg.StaffOpenIDs) > 0) {
		return errors.New("缺少 WORKORDER_STAFF_GROUP；或开启 C2C（WORKORDER_BOT_ALLOW_C2C=true + WORKORDER_STAFF_OPENIDS）")
	}

	tokenSource := token.NewQQBotTokenSource(&token.QQBotCredentials{
		AppID:     cfg.QQAppID,
		AppSecret: cfg.QQAppSecret,
	})
	if err := token.StartRefreshAccessToken(ctx, tokenSource); err != nil {
		return fmt.Errorf("获取 access_token 失败: %w", err)
	}

	api := qqapi.NewClient(cfg.QQAppID, tokenSource)
	worker := New(st, api, cfg.StaffGroup, cfg.StaffOpenIDs, cfg.BaseURL, cfg.BotAllowC2C, logger)
	go worker.RunOutbox(ctx, time.Duration(cfg.OutboxSeconds)*time.Second)

	target := "员工群 " + cfg.StaffGroup
	if cfg.StaffGroup == "" {
		target = fmt.Sprintf("C2C 员工 %d 人", len(cfg.StaffOpenIDs))
	}
	logger.Printf("QQ 机器人启动：%s，outbox 每 %ds", target, cfg.OutboxSeconds)

	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return nil
		}
		tok, err := tokenSource.Token()
		if err != nil {
			logger.Printf("获取 token 失败：%v，%s 后重试", err, backoff)
			if !sleepCtx(ctx, backoff) {
				return nil
			}
			continue
		}
		gateway, err := api.GatewayURL(ctx)
		if err != nil {
			logger.Printf("获取网关失败：%v，%s 后重试", err, backoff)
			if !sleepCtx(ctx, backoff) {
				return nil
			}
			backoff = nextBackoff(backoff)
			continue
		}
		logger.Printf("WS 连接：%s", gateway)
		err = qqws.Listen(ctx, gateway, tok.AccessToken, groupIntent,
			func() { logger.Printf("✅ WS READY") },
			func(ev qqws.Event) {
				if handleErr := worker.HandleEvent(ctx, ev.Type, ev.Data); handleErr != nil {
					logger.Printf("处理事件失败 %s：%v", ev.Type, handleErr)
				}
			})
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			logger.Printf("WS 断开：%v，%s 后重连", err, backoff)
		}
		if !sleepCtx(ctx, backoff) {
			return nil
		}
		backoff = nextBackoff(backoff)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func nextBackoff(current time.Duration) time.Duration {
	next := current * 2
	if next > 30*time.Second {
		return 30 * time.Second
	}
	return next
}
