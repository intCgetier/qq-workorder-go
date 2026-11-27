package bot

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"

	"workorder/internal/qqapi"
	"workorder/internal/store"
)

// Messenger 是机器人需要的 QQ 发送能力（方便测试替换）。
type Messenger interface {
	SendGroupText(ctx context.Context, groupOpenID, content, msgID string, seq int) (*qqapi.Message, error)
	SendC2CText(ctx context.Context, userOpenID, content, msgID string, seq int) (*qqapi.Message, error)
}

// Bot 处理员工在 QQ 群里的指令。
type Bot struct {
	Store        *store.Store
	API          Messenger
	StaffGroup   string
	StaffOpenIDs map[string]bool
	BaseURL      string
	AllowC2C     bool
	Logger       *log.Logger
}

// New 构造机器人。
func New(st *store.Store, api Messenger, staffGroup string, staff map[string]bool,
	baseURL string, allowC2C bool, logger *log.Logger,
) *Bot {
	if logger == nil {
		logger = log.Default()
	}
	return &Bot{
		Store:        st,
		API:          api,
		StaffGroup:   staffGroup,
		StaffOpenIDs: staff,
		BaseURL:      baseURL,
		AllowC2C:     allowC2C,
		Logger:       logger,
	}
}

// HandleEvent 处理一条原始事件（botgo 的 payload）。
func (b *Bot) HandleEvent(ctx context.Context, eventType string, raw []byte) error {
	ev, err := ParseEvent(raw)
	if err != nil {
		b.Logger.Printf("解析事件失败: %v", err)
		return nil
	}
	b.Logger.Printf("事件 %s chat=%s openid=%s role=%s bot=%v content=%q",
		eventType, ev.ChatID(), ev.OpenID(), ev.Author.MemberRole, ev.Author.Bot, clip(ev.Content, 120))
	if ev.Author.Bot {
		return nil
	}
	isGroup := ev.GroupOpenID != ""
	if isGroup {
		if b.StaffGroup != "" && ev.GroupOpenID != b.StaffGroup {
			return nil
		}
	} else if !b.AllowC2C {
		return nil
	}
	if eventType == "GROUP_MESSAGE_CREATE" {
		// 全量模式：只在 @ 机器人（<@...> 或 @昵称）时处理，避免抢话
		trimmed := strings.TrimSpace(ev.Content)
		if !strings.HasPrefix(trimmed, "<@") && !strings.HasPrefix(trimmed, "@") {
			b.Logger.Printf("全量消息未 @，忽略")
			return nil
		}
	}
	ev.Content = stripMentions(ev.Content)
	if eventType == "GROUP_MESSAGE_CREATE" {
		// 只有 @、没有指令时回帮助；未知指令仍静默，避免抢话。
		if cmd, _ := splitCommand(ev.Content); cmd == "" && strings.TrimSpace(ev.Content) != "" {
			b.Logger.Printf("全量消息不是已知指令，忽略：%q", clip(ev.Content, 40))
			return nil
		}
	}
	if !b.isStaff(ev.OpenID(), ev.Author.MemberRole) {
		b.Logger.Printf("非员工，忽略：openid=%s role=%s", ev.OpenID(), ev.Author.MemberRole)
		return nil
	}
	key := "qq:" + ev.ID
	if !b.Store.MarkSeen(key) {
		b.Logger.Printf("重复消息，跳过：%s", ev.ID)
		return nil
	}
	var reply string
	if strings.TrimSpace(ev.Content) == "" {
		reply = helpText()
	} else {
		reply = b.dispatch(ev)
	}
	if strings.TrimSpace(reply) == "" {
		return nil
	}
	reply = clip(reply, 1800)
	var sendErr error
	if isGroup {
		_, sendErr = b.API.SendGroupText(ctx, ev.ChatID(), reply, ev.ID, 1)
	} else {
		_, sendErr = b.API.SendC2CText(ctx, ev.ChatID(), reply, ev.ID, 1)
	}
	if sendErr != nil {
		b.Logger.Printf("回复失败 chat=%s msg=%s: %v", ev.ChatID(), ev.ID, sendErr)
	} else {
		b.Logger.Printf("已回复 chat=%s msg=%s", ev.ChatID(), ev.ID)
	}
	return sendErr
}

func (b *Bot) isStaff(openid, role string) bool {
	if openid != "" && b.StaffOpenIDs[openid] {
		return true
	}
	return role == "owner" || role == "admin"
}

func (b *Bot) dispatch(ev *GroupEvent) string {
	cmd, rest := splitCommand(ev.Content)
	switch cmd {
	case "help":
		return helpText()
	case "todo":
		return b.todo()
	case "list":
		return b.list(rest)
	case "detail":
		return b.detail(rest)
	case "quote":
		return b.quote(rest)
	case "pay":
		return b.pay(rest)
	case "done":
		return b.done(rest)
	case "support":
		return b.support(ev)
	case "take":
		return b.take(rest, ev)
	case "show":
		return b.show(rest)
	case "reply":
		return b.reply(rest, ev)
	case "close":
		return b.close(rest)
	case "ai":
		return b.handoverToAI(rest)
	default:
		if strings.TrimSpace(ev.Content) == "" {
			return ""
		}
		return "不认识这条指令。\n\n" + helpText()
	}
}

func helpText() string {
	return strings.Join([]string{
		"🤖 工单机器人",
		"直接 @我 看帮助；单号形如 0001-20261126-7K3Q。",
		"",
		"订单：",
		"  待办                  未完成（按交期，标逾期）",
		"  列表 [N]              最近订单，默认 10",
		"  详情 <单号>           可只写编号 0001 或「编号-日期」",
		"  报价 <单号> <金额>     金额可写 1200 / ¥1200 / 1200元",
		"  收款 <单号> <金额> [方式]",
		"  完成 <单号>",
		"",
		"客服：",
		"  客服                  待接入 / 我接入的会话",
		"  接 <会话号>           认领会话",
		"  看 <会话号>           最近消息",
		"  回 <会话号> 内容      回复访客（网站 2 秒内可见）",
		"  结 <会话号>           结束会话",
		"  AI <会话号>           交还智能助手",
	}, "\n")
}

func (b *Bot) todo() string {
	orders, err := b.Store.OpenOrders(50)
	if err != nil {
		return "⚠️ 读取订单失败：" + err.Error()
	}
	if len(orders) == 0 {
		return "🎉 没有未完成订单。"
	}
	today := b.Store.Today()
	var overdue int
	for _, order := range orders {
		if order.DueDate != "" && order.DueDate < today && order.Status != "done" {
			overdue++
		}
	}
	lines := []string{fmt.Sprintf("🗂 待办（%d 单，逾期 %d）", len(orders), overdue)}
	shown := 0
	for _, order := range orders {
		if shown >= 12 {
			break
		}
		lines = append(lines, formatOrderLine(order))
		shown++
	}
	if len(orders) > shown {
		lines = append(lines, fmt.Sprintf("…还有 %d 单，发「列表」看最近。", len(orders)-shown))
	}
	return strings.Join(lines, "\n")
}

// formatOrderLine 列表只展示：单号 · 内容 · 材质 · 附件数。
// 客户、金额、交期、状态等放到「详情 <单号>」。
func formatOrderLine(order store.Order) string {
	var contents, materials []string
	for _, item := range order.Items {
		contents = append(contents, item.Name)
		if item.Spec != "" {
			materials = append(materials, item.Spec)
		}
	}
	content := strings.Join(contents, "；")
	if content == "" {
		content = "—"
	}
	material := strings.Join(materials, "；")
	if material == "" {
		material = "—"
	}
	return fmt.Sprintf("%s · %s · %s · 附件%d",
		order.ID, clip(content, 28), clip(material, 18), len(order.Attachments))
}

func (b *Bot) list(rest string) string {
	limit := 10
	if fields := strings.Fields(rest); len(fields) > 0 {
		if n, err := strconv.Atoi(fields[0]); err == nil && n > 0 && n <= 20 {
			limit = n
		}
	}
	orders, err := b.Store.RecentOrders(limit)
	if err != nil {
		return "⚠️ 读取订单失败：" + err.Error()
	}
	if len(orders) == 0 {
		return "还没有订单。"
	}
	lines := []string{fmt.Sprintf("最近 %d 单：", len(orders))}
	for _, order := range orders {
		lines = append(lines, formatOrderLine(order))
	}
	return strings.Join(lines, "\n")
}

func (b *Bot) detail(rest string) string {
	order, err := b.resolve(rest)
	if err != nil {
		return err.Error()
	}
	lines := []string{fmt.Sprintf("📋 %s  %s", order.ID, order.StatusLabel())}
	var contents, materials []string
	for _, item := range order.Items {
		contents = append(contents, item.Name)
		if item.Spec != "" {
			materials = append(materials, item.Spec)
		}
	}
	lines = append(lines, "内容："+strings.Join(contents, "；"))
	if len(materials) > 0 {
		lines = append(lines, "材质："+strings.Join(materials, "；"))
	}
	if len(order.Attachments) > 0 {
		var names []string
		for _, attachment := range order.Attachments {
			names = append(names, attachment.Filename)
		}
		lines = append(lines, fmt.Sprintf("附件（%d）：%s", len(names), strings.Join(names, "；")))
	} else {
		lines = append(lines, "附件：0")
	}
	contact := ""
	if order.Contact != "" {
		contact = "（" + order.Contact + "）"
	}
	lines = append(lines, fmt.Sprintf("客户：%s%s", order.CustomerName, contact))
	if order.Quoted() {
		lines = append(lines, fmt.Sprintf("金额：%s  已收：%s  待付：%s",
			formatYuan(order.TotalCents), formatYuan(order.PaidCents),
			formatYuan(order.OutstandingCents())))
	} else {
		lines = append(lines, "金额：待报价")
	}
	if len(order.Items) > 0 {
		var items []string
		for _, item := range order.Items {
			label := item.Name
			if item.Spec != "" {
				label += "（" + item.Spec + "）"
			}
			items = append(items, label+" x"+formatQty(item.Qty))
		}
		lines = append(lines, "明细："+strings.Join(items, "；"))
	}
	if order.CustomerNote != "" {
		lines = append(lines, "客户备注："+order.CustomerNote)
	}
	if order.DueDate != "" {
		lines = append(lines, "交期："+order.DueDate)
	}
	if order.Assignee != "" {
		lines = append(lines, "负责人："+order.Assignee)
	}
	lines = append(lines, fmt.Sprintf("下一步：报价 %s 金额 / 收款 %s 金额 / 完成 %s",
		order.ID, order.ID, order.ID))
	return strings.Join(lines, "\n")
}

func (b *Bot) quote(rest string) string {
	fields := strings.Fields(rest)
	if len(fields) < 2 {
		return "用法：报价 <单号> <金额>，例如 报价 0001 1200"
	}
	order, err := b.resolveArg(fields[0])
	if err != nil {
		return err.Error()
	}
	cents, convErr := parseYuan(fields[1])
	if convErr != nil {
		return "⚠️ " + convErr.Error()
	}
	if err := b.Store.SetQuote(order.ID, cents, "qq"); err != nil {
		return "⚠️ 报价失败：" + err.Error()
	}
	return fmt.Sprintf("✅ %s 已报价 %s\n客户刷新查询页即可看到；确认后回复「收款 %s 金额」。",
		order.ID, formatYuan(cents), order.ID)
}

func (b *Bot) pay(rest string) string {
	fields := strings.Fields(rest)
	if len(fields) < 2 {
		return "用法：收款 <单号> <金额> [方式]，例如 收款 0001 500 微信"
	}
	order, err := b.resolveArg(fields[0])
	if err != nil {
		return err.Error()
	}
	cents, convErr := parseYuan(fields[1])
	if convErr != nil {
		return "⚠️ " + convErr.Error()
	}
	method := strings.Join(fields[2:], " ")
	if err := b.Store.AddPayment(order.ID, cents, method, "", "qq"); err != nil {
		return "⚠️ 收款失败：" + err.Error()
	}
	updated, err := b.Store.GetByID(order.ID)
	if err != nil {
		return "✅ 已记录收款，但读取失败，请用「详情」确认。"
	}
	outstanding := updated.OutstandingCents()
	tail := "已收齐 ✅"
	if outstanding > 0 {
		tail = "还欠 " + formatYuan(outstanding)
	} else if outstanding < 0 {
		tail = "多收 " + formatYuan(-outstanding)
	}
	return fmt.Sprintf("💰 %s 收款 %s %s\n累计已收 %s / 应收 %s，%s",
		order.ID, formatYuan(cents), method,
		formatYuan(updated.PaidCents), formatYuan(updated.TotalCents), tail)
}

func (b *Bot) done(rest string) string {
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "用法：完成 <单号>"
	}
	order, err := b.resolveArg(fields[0])
	if err != nil {
		return err.Error()
	}
	if err := b.Store.SetStatus(order.ID, "done", "qq", strings.Join(fields[1:], " ")); err != nil {
		return "⚠️ 操作失败：" + err.Error()
	}
	updated, _ := b.Store.GetByID(order.ID)
	if updated != nil && updated.OutstandingCents() > 0 {
		return fmt.Sprintf("✅ %s 已完成，但还有 %s 未收，记得收款。",
			order.ID, formatYuan(updated.OutstandingCents()))
	}
	return fmt.Sprintf("✅ %s 已完成。", order.ID)
}

func (b *Bot) support(ev *GroupEvent) string {
	waiting, err := b.Store.WaitingConversations(10)
	if err != nil {
		return "⚠️ 读取会话失败：" + err.Error()
	}
	mine, err := b.Store.AssignedConversations(ev.OpenID(), 10)
	if err != nil {
		return "⚠️ 读取会话失败：" + err.Error()
	}
	lines := []string{fmt.Sprintf("🎧 客服：等待接入 %d 个，我接入 %d 个", len(waiting), len(mine))}
	appendConv := func(tag string, convs []store.Conversation) {
		for _, conv := range convs {
			snippet, _ := b.Store.LastVisitorMessage(conv.ID)
			lines = append(lines, fmt.Sprintf("%s #%d %s", tag, conv.ID, clip(snippet, 40)))
		}
	}
	appendConv("⏳", waiting)
	appendConv("💬", mine)
	if len(waiting)+len(mine) == 0 {
		lines = append(lines, "暂无待接入会话。")
	} else {
		lines = append(lines, "接入：接 <会话号>；回复：回 <会话号> 内容；结束：结 <会话号>")
	}
	return strings.Join(lines, "\n")
}

func (b *Bot) take(rest string, ev *GroupEvent) string {
	id, err := conversationID(rest)
	if err != nil {
		return err.Error()
	}
	if _, err := b.Store.ConversationByID(id); err != nil {
		return fmt.Sprintf("找不到会话 #%d", id)
	}
	if err := b.Store.SetConversationStatus(id, "assigned", ev.OpenID()); err != nil {
		return "⚠️ 接入失败：" + err.Error()
	}
	return fmt.Sprintf("✅ 已接入 #%d。回复用：回 %d 内容；结束用：结 %d", id, id, id)
}

func (b *Bot) show(rest string) string {
	id, err := conversationID(rest)
	if err != nil {
		return err.Error()
	}
	messages, err := b.Store.RecentMessages(id, 8)
	if err != nil {
		return "⚠️ 读取消息失败：" + err.Error()
	}
	if len(messages) == 0 {
		return fmt.Sprintf("会话 #%d 还没有消息。", id)
	}
	lines := []string{fmt.Sprintf("会话 #%d 最近消息：", id)}
	for _, message := range messages {
		lines = append(lines, fmt.Sprintf("[%s] %s", roleLabel(message.Role), clip(message.Content, 80)))
	}
	return strings.Join(lines, "\n")
}

func (b *Bot) reply(rest string, ev *GroupEvent) string {
	id, text, err := conversationAndText(rest)
	if err != nil {
		return err.Error()
	}
	conv, err := b.Store.ConversationByID(id)
	if err != nil {
		return fmt.Sprintf("找不到会话 #%d", id)
	}
	if conv.Status == "closed" {
		return fmt.Sprintf("会话 #%d 已结束，不能再回复。", id)
	}
	if conv.Status != "assigned" {
		if err := b.Store.SetConversationStatus(id, "assigned", ev.OpenID()); err != nil {
			return "⚠️ 接入失败：" + err.Error()
		}
	}
	if _, err := b.Store.AddMessage(id, "staff", text, 0, ev.DisplayName(), "", ""); err != nil {
		return "⚠️ 回复失败：" + err.Error()
	}
	return fmt.Sprintf("✅ 已回复 #%d（访客刷新/轮询即可看到）", id)
}

func (b *Bot) close(rest string) string {
	id, err := conversationID(rest)
	if err != nil {
		return err.Error()
	}
	if err := b.Store.SetConversationStatus(id, "closed", ""); err != nil {
		return "⚠️ 结束失败：" + err.Error()
	}
	return fmt.Sprintf("✅ 会话 #%d 已结束。", id)
}

func (b *Bot) handoverToAI(rest string) string {
	id, err := conversationID(rest)
	if err != nil {
		return err.Error()
	}
	if err := b.Store.SetConversationStatus(id, "ai", ""); err != nil {
		return "⚠️ 操作失败：" + err.Error()
	}
	return fmt.Sprintf("✅ 会话 #%d 已交还智能助手。", id)
}

func (b *Bot) resolve(rest string) (*store.Order, error) {
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return nil, fmt.Errorf("请带上单号，例如：详情 0001")
	}
	return b.resolveArg(fields[0])
}

func (b *Bot) resolveArg(ref string) (*store.Order, error) {
	order, err := b.Store.ResolveOrder(ref)
	if err != nil {
		return nil, fmt.Errorf("找不到订单 %s（用「列表」看最近单号）", ref)
	}
	return order, nil
}

func conversationID(rest string) (int64, error) {
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return 0, fmt.Errorf("请带上会话号，例如：接 12")
	}
	id, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("会话号不对：%s", fields[0])
	}
	return id, nil
}

func conversationAndText(rest string) (int64, string, error) {
	fields := strings.Fields(rest)
	if len(fields) < 2 {
		return 0, "", fmt.Errorf("用法：回 <会话号> 内容")
	}
	id, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || id <= 0 {
		return 0, "", fmt.Errorf("会话号不对：%s", fields[0])
	}
	text := strings.TrimSpace(strings.TrimPrefix(rest, fields[0]))
	if text == "" {
		return 0, "", fmt.Errorf("回复内容不能为空")
	}
	return id, text, nil
}

func roleLabel(role string) string {
	switch role {
	case "visitor":
		return "访客"
	case "ai":
		return "智能"
	case "staff":
		return "员工"
	case "system":
		return "系统"
	default:
		return role
	}
}

func formatQty(qty float64) string {
	if qty == float64(int64(qty)) {
		return strconv.FormatInt(int64(qty), 10)
	}
	return strconv.FormatFloat(qty, 'f', -1, 64)
}
