package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"workorder/internal/store"
)

type newOrderPayload struct {
	OrderID  string `json:"order_id"`
	Customer string `json:"customer"`
	Items    int    `json:"items"`
	Due      string `json:"due"`
}

// FormatOutbox 把 outbox 记录转成发给员工群的文本。
func (b *Bot) FormatOutbox(item store.OutboxItem) string {
	switch item.Kind {
	case "new_order":
		var payload newOrderPayload
		if err := json.Unmarshal([]byte(item.PayloadJSON), &payload); err != nil || payload.OrderID == "" {
			return ""
		}
		lines := []string{"🧾 新订单 " + payload.OrderID, "客户：" + payload.Customer}
		if order, err := b.Store.GetByID(payload.OrderID); err == nil {
			quote := "待报价"
			if order.Quoted() {
				quote = formatYuan(order.TotalCents)
			}
			lines = append(lines, fmt.Sprintf("共 %d 项 · %s", len(order.Items), quote))
			if order.DueDate != "" {
				lines = append(lines, "期望交期："+order.DueDate)
			}
		}
		lines = append(lines, "报价：报价 "+payload.OrderID+" 金额")
		return strings.Join(lines, "\n")
	case "handoff", "visitor_msg":
		conv, err := b.Store.ConversationByID(item.ConversationID)
		if err != nil {
			return ""
		}
		snippet, _ := b.Store.LastVisitorMessage(conv.ID)
		header := "🆕 客服会话"
		if item.Kind == "visitor_msg" {
			header = "💬 客服会话"
		}
		lines := []string{fmt.Sprintf("%s #%d（%s）", header, conv.ID, convStatusLabel(conv.Status))}
		if snippet != "" {
			lines = append(lines, "访客："+clip(snippet, 120))
		}
		lines = append(lines, fmt.Sprintf("接入：接 %d ｜ 回复：回 %d 内容", conv.ID, conv.ID))
		return strings.Join(lines, "\n")
	default:
		return ""
	}
}

// ProcessOutboxOnce 发送一批待发通知；返回 (成功数, 失败数)。
func (b *Bot) ProcessOutboxOnce(ctx context.Context) (int, int) {
	items, err := b.Store.PendingOutbox(20)
	if err != nil {
		b.Logger.Printf("读取 outbox 失败: %v", err)
		return 0, 0
	}
	sent, failed := 0, 0
	for _, item := range items {
		text := b.FormatOutbox(item)
		if text == "" {
			_ = b.Store.MarkOutboxSent(item.ID)
			continue
		}
		sendErr := b.sendOutbox(ctx, clip(text, 1800))
		if sendErr != nil {
			failed++
			_ = b.Store.MarkOutboxFailed(item.ID, sendErr.Error())
			if item.Attempts+1 >= 5 {
				_ = b.Store.MarkOutboxSent(item.ID)
				b.Logger.Printf("outbox %d 放弃（已重试 %d 次）: %v", item.ID, item.Attempts+1, sendErr)
			}
		} else {
			sent++
			_ = b.Store.MarkOutboxSent(item.ID)
		}
		select {
		case <-ctx.Done():
			return sent, failed
		case <-time.After(60 * time.Millisecond):
		}
	}
	return sent, failed
}

// sendOutbox 优先发员工群；没配群时逐个私聊员工。
func (b *Bot) sendOutbox(ctx context.Context, text string) error {
	if b.StaffGroup != "" {
		_, err := b.API.SendGroupText(ctx, b.StaffGroup, text, "", 0)
		return err
	}
	if len(b.StaffOpenIDs) == 0 {
		return fmt.Errorf("没有可发送的目标：请配置 WORKORDER_STAFF_GROUP 或 WORKORDER_STAFF_OPENIDS")
	}
	var lastErr error
	sent := 0
	for openid := range b.StaffOpenIDs {
		if _, err := b.API.SendC2CText(ctx, openid, text, "", 0); err != nil {
			lastErr = err
			continue
		}
		sent++
	}
	if sent == 0 {
		if lastErr != nil {
			return lastErr
		}
		return fmt.Errorf("员工私聊发送失败")
	}
	return nil
}

// RunOutbox 周期性消费 outbox，直到 ctx 结束。
func (b *Bot) RunOutbox(ctx context.Context, interval time.Duration) {
	if interval < time.Second {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.ProcessOutboxOnce(ctx)
		}
	}
}

func convStatusLabel(status string) string {
	switch status {
	case "ai":
		return "智能助手"
	case "waiting":
		return "等待接入"
	case "assigned":
		return "已接入"
	case "closed":
		return "已结束"
	default:
		return status
	}
}
