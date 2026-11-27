// Package bot 是 QQ 官方机器人：订单指令 + 客服指令 + 网站通知消费。
package bot

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Author 是消息发送者。
type Author struct {
	MemberOpenID   string `json:"member_openid"`
	UserOpenID     string `json:"user_openid"`
	Username       string `json:"username"`
	MemberNickname string `json:"member_nickname"`
	MemberRole     string `json:"member_role"`
	Bot            bool   `json:"bot"`
}

// Attachment 是消息附件。
type Attachment struct {
	URL         string `json:"url"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

// GroupEvent 是群 @机器人 或 C2C 消息事件。
type GroupEvent struct {
	ID          string       `json:"id"`
	Content     string       `json:"content"`
	GroupOpenID string       `json:"group_openid"`
	Timestamp   string       `json:"timestamp"`
	Author      Author       `json:"author"`
	Attachments []Attachment `json:"attachments"`
}

// ChatID 返回回复目标（群 openid 或单聊 user_openid）。
func (e GroupEvent) ChatID() string {
	if e.GroupOpenID != "" {
		return e.GroupOpenID
	}
	return e.Author.UserOpenID
}

// OpenID 返回发送者 openid（群用 member_openid，单聊用 user_openid）。
func (e GroupEvent) OpenID() string {
	if e.Author.MemberOpenID != "" {
		return e.Author.MemberOpenID
	}
	return e.Author.UserOpenID
}

// DisplayName 是员工昵称。
func (e GroupEvent) DisplayName() string {
	if e.Author.MemberNickname != "" {
		return e.Author.MemberNickname
	}
	if e.Author.Username != "" {
		return e.Author.Username
	}
	return "员工"
}

// ParseEvent 解析 botgo 传进来的原始 payload（含外层 d）。
func ParseEvent(raw []byte) (*GroupEvent, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("空事件")
	}
	body := raw
	var envelope struct {
		D json.RawMessage `json:"d"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && len(envelope.D) > 0 {
		body = envelope.D
	}
	var event GroupEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return nil, fmt.Errorf("解析事件失败: %w", err)
	}
	if event.ID == "" {
		return nil, fmt.Errorf("事件缺少消息 id")
	}
	return &event, nil
}

// stripMentions 去掉开头的 @ 标记：
//   - "<@OPENID> 待办"（真 mention）
//   - "@小舞 待办"（纯文本 @）
func stripMentions(text string) string {
	for {
		text = strings.TrimSpace(text)
		switch {
		case strings.HasPrefix(text, "<@"):
			end := strings.Index(text, ">")
			if end < 0 {
				return text
			}
			text = text[end+1:]
		case strings.HasPrefix(text, "@"):
			rest := text[1:]
			idx := strings.IndexAny(rest, " \t\r\n")
			if idx < 0 {
				return ""
			}
			text = rest[idx+1:]
		default:
			return text
		}
	}
}

// splitCommand 拆出命令词与参数，兼容中英文别名。
func splitCommand(content string) (string, string) {
	fields := strings.Fields(strings.TrimSpace(content))
	if len(fields) == 0 {
		return "", ""
	}
	head := strings.ToLower(fields[0])
	head = strings.Trim(head, "，。！？!?：:、")
	return aliases[head], strings.Join(fields[1:], " ")
}

var aliases = map[string]string{
	"帮助": "help", "help": "help", "?": "help",
	"待办": "todo", "待处理": "todo", "todo": "todo",
	"列表": "list", "订单": "list", "订单列表": "list", "最近": "list", "list": "list",
	"详情": "detail", "查": "detail", "查看": "detail", "单": "detail", "detail": "detail",
	"报价": "quote", "quote": "quote",
	"收款": "pay", "pay": "pay",
	"完成": "done", "done": "done",
	"客服": "support", "support": "support",
	"接": "take", "take": "take",
	"看": "show", "show": "show",
	"回": "reply", "reply": "reply",
	"结": "close", "close": "close",
	"ai": "ai", "AI": "ai",
}

func parseYuan(text string) (int64, error) {
	text = strings.NewReplacer("¥", "", "￥", "", "元", "", ",", "", "，", "").Replace(strings.TrimSpace(text))
	value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || value <= 0 || value > 100_000_000 {
		return 0, fmt.Errorf("金额格式不对：%s", text)
	}
	return int64(value*100 + 0.5), nil
}

func formatYuan(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	whole := cents / 100
	frac := cents % 100
	digits := strconv.FormatInt(whole, 10)
	var parts []string
	for len(digits) > 3 {
		parts = append([]string{digits[len(digits)-3:]}, parts...)
		digits = digits[:len(digits)-3]
	}
	parts = append([]string{digits}, parts...)
	return fmt.Sprintf("%s¥%s.%02d", sign, strings.Join(parts, ","), frac)
}

func clip(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit-1]) + "…"
}
