package bot

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"workorder/internal/qqapi"
	"workorder/internal/store"
)

type sentMessage struct {
	Target  string
	Content string
	MsgID   string
}

type fakeMessenger struct {
	sent []sentMessage
	err  error
}

func (f *fakeMessenger) SendGroupText(_ context.Context, group, content, msgID string, _ int) (*qqapi.Message, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.sent = append(f.sent, sentMessage{Target: group, Content: content, MsgID: msgID})
	return &qqapi.Message{ID: "sent"}, nil
}

func (f *fakeMessenger) SendC2CText(_ context.Context, user, content, msgID string, _ int) (*qqapi.Message, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.sent = append(f.sent, sentMessage{Target: user, Content: content, MsgID: msgID})
	return &qqapi.Message{ID: "sent"}, nil
}

func newTestBot(t *testing.T) (*Bot, *fakeMessenger, *store.Store) {
	t.Helper()
	tz, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "bot.db"), tz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	api := &fakeMessenger{}
	worker := New(st, api, "g1", map[string]bool{"u1": true}, "http://example.test", false,
		log.New(io.Discard, "", 0))
	return worker, api, st
}

func eventJSON(id, openid, role, content, group string) []byte {
	payload := map[string]any{
		"d": map[string]any{
			"id":           id,
			"content":      content,
			"group_openid": group,
			"author": map[string]any{
				"member_openid":   openid,
				"member_role":     role,
				"member_nickname": "测试员",
			},
		},
	}
	raw, _ := json.Marshal(payload)
	return raw
}

func seedOrder(t *testing.T, st *store.Store) *store.Order {
	t.Helper()
	order, err := st.CreateOrder(store.CreateOrderInput{
		CustomerName: "张三",
		Phone:        "13800138000",
		Items:        []store.Item{{Name: "名片", Qty: 500}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return order
}

func TestQuotePayDoneFlow(t *testing.T) {
	worker, api, st := newTestBot(t)
	order := seedOrder(t, st)
	ctx := context.Background()

	if err := worker.HandleEvent(ctx, "group", eventJSON("m1", "u1", "member", "报价 001 1200", "g1")); err != nil {
		t.Fatal(err)
	}
	if len(api.sent) != 1 || !strings.Contains(api.sent[0].Content, "已报价") {
		t.Fatalf("quote reply = %+v", api.sent)
	}
	loaded, _ := st.GetByID(order.ID)
	if !loaded.Quoted() || loaded.TotalCents != 120000 {
		t.Errorf("order = %+v", loaded)
	}

	if err := worker.HandleEvent(ctx, "group", eventJSON("m2", "u1", "member", "收款 001 500 微信", "g1")); err != nil {
		t.Fatal(err)
	}
	loaded, _ = st.GetByID(order.ID)
	if loaded.PaidCents != 50000 {
		t.Errorf("paid = %d", loaded.PaidCents)
	}
	if !strings.Contains(api.sent[len(api.sent)-1].Content, "还欠") {
		t.Errorf("pay reply = %q", api.sent[len(api.sent)-1].Content)
	}

	if err := worker.HandleEvent(ctx, "group", eventJSON("m3", "u1", "member", "完成 001", "g1")); err != nil {
		t.Fatal(err)
	}
	loaded, _ = st.GetByID(order.ID)
	if loaded.Status != "done" {
		t.Errorf("status = %s", loaded.Status)
	}
}

func TestBareMentionRepliesHelp(t *testing.T) {
	worker, api, _ := newTestBot(t)
	if err := worker.HandleEvent(context.Background(), "GROUP_MESSAGE_CREATE",
		eventJSON("m1", "u1", "member", "<@BOT>   ", "g1")); err != nil {
		t.Fatal(err)
	}
	if len(api.sent) != 1 || !strings.Contains(api.sent[0].Content, "工单机器人") {
		t.Fatalf("bare mention reply = %+v", api.sent)
	}
}

func TestNonStaffAndDedupe(t *testing.T) {
	worker, api, st := newTestBot(t)
	seedOrder(t, st)
	ctx := context.Background()

	_ = worker.HandleEvent(ctx, "group", eventJSON("m1", "u2", "member", "待办", "g1"))
	if len(api.sent) != 0 {
		t.Fatal("非员工不应触发回复")
	}

	event := eventJSON("m2", "u1", "member", "待办", "g1")
	_ = worker.HandleEvent(ctx, "group", event)
	_ = worker.HandleEvent(ctx, "group", event)
	if len(api.sent) != 1 {
		t.Fatalf("重复消息应去重，sent = %d", len(api.sent))
	}
}

func TestTodoAndDetail(t *testing.T) {
	worker, api, st := newTestBot(t)
	order := seedOrder(t, st)
	ctx := context.Background()

	_ = worker.HandleEvent(ctx, "group", eventJSON("m1", "u1", "member", "待办", "g1"))
	if !strings.Contains(api.sent[0].Content, order.ID) {
		t.Errorf("todo = %q", api.sent[0].Content)
	}
	_ = worker.HandleEvent(ctx, "group", eventJSON("m2", "u1", "member", "详情 001", "g1"))
	if !strings.Contains(api.sent[1].Content, "张三") {
		t.Errorf("detail = %q", api.sent[1].Content)
	}
}

func TestSupportFlow(t *testing.T) {
	worker, api, st := newTestBot(t)
	ctx := context.Background()

	visitorID, err := st.EnsureVisitor("visitor-hash")
	if err != nil {
		t.Fatal(err)
	}
	conv, err := st.ConversationForVisitor(visitorID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddMessage(conv.ID, "visitor", "名片多少钱", 0, "", "c1", ""); err != nil {
		t.Fatal(err)
	}
	if changed, err := st.RequestHandoff(conv.ID, "user"); err != nil || !changed {
		t.Fatalf("handoff = %v, %v", changed, err)
	}

	_ = worker.HandleEvent(ctx, "group", eventJSON("m1", "u1", "member", "客服", "g1"))
	if !strings.Contains(api.sent[0].Content, "#") {
		t.Errorf("support = %q", api.sent[0].Content)
	}

	takeCmd := "接 " + itoa(conv.ID)
	_ = worker.HandleEvent(ctx, "group", eventJSON("m2", "u1", "member", takeCmd, "g1"))
	loaded, _ := st.ConversationByID(conv.ID)
	if loaded.Status != "assigned" || loaded.AssignedOpenID != "u1" {
		t.Errorf("conv = %+v", loaded)
	}

	replyCmd := "回 " + itoa(conv.ID) + " 您好，已收到需求"
	_ = worker.HandleEvent(ctx, "group", eventJSON("m3", "u1", "member", replyCmd, "g1"))
	messages, _ := st.RecentMessages(conv.ID, 10)
	found := false
	for _, message := range messages {
		if message.Role == "staff" && strings.Contains(message.Content, "已收到需求") {
			found = true
		}
	}
	if !found {
		t.Fatalf("员工回复未入库: %+v", messages)
	}

	closeCmd := "结 " + itoa(conv.ID)
	_ = worker.HandleEvent(ctx, "group", eventJSON("m4", "u1", "member", closeCmd, "g1"))
	loaded, _ = st.ConversationByID(conv.ID)
	if loaded.Status != "closed" {
		t.Errorf("status = %s", loaded.Status)
	}
}

func TestOutboxNewOrder(t *testing.T) {
	worker, api, st := newTestBot(t)
	order := seedOrder(t, st)
	if err := st.OutboxAdd("new_order", 0, map[string]any{
		"order_id": order.ID,
		"customer": "张三",
		"items":    1,
	}); err != nil {
		t.Fatal(err)
	}
	sent, failed := worker.ProcessOutboxOnce(context.Background())
	if sent != 1 || failed != 0 {
		t.Fatalf("sent=%d failed=%d", sent, failed)
	}
	if len(api.sent) != 1 || !strings.Contains(api.sent[0].Content, "新订单") {
		t.Errorf("sent = %+v", api.sent)
	}
	pending, _ := st.PendingOutbox(10)
	if len(pending) != 0 {
		t.Errorf("pending = %d", len(pending))
	}
}

func TestOutboxFailureRetries(t *testing.T) {
	worker, api, st := newTestBot(t)
	api.err = io.ErrUnexpectedEOF
	order := seedOrder(t, st)
	if err := st.OutboxAdd("new_order", 0, map[string]any{"order_id": order.ID, "customer": "张三"}); err != nil {
		t.Fatal(err)
	}
	sent, failed := worker.ProcessOutboxOnce(context.Background())
	if sent != 0 || failed != 1 {
		t.Fatalf("sent=%d failed=%d", sent, failed)
	}
	pending, _ := st.PendingOutbox(10)
	if len(pending) != 1 || pending[0].Attempts != 1 {
		t.Fatalf("pending = %+v", pending)
	}
}

func itoa(id int64) string {
	if id == 0 {
		return "0"
	}
	digits := ""
	for id > 0 {
		digits = string(rune('0'+id%10)) + digits
		id /= 10
	}
	return digits
}

func c2cEventJSON(id, openid, content string) []byte {
	payload := map[string]any{
		"d": map[string]any{
			"id":      id,
			"content": content,
			"author": map[string]any{
				"user_openid": openid,
				"username":    "员工",
			},
		},
	}
	raw, _ := json.Marshal(payload)
	return raw
}

func TestC2CStaffCommand(t *testing.T) {
	worker, api, st := newTestBot(t)
	worker.StaffGroup = ""
	worker.AllowC2C = true
	order := seedOrder(t, st)

	if err := worker.HandleEvent(context.Background(), "c2c",
		c2cEventJSON("dm1", "u1", "待办")); err != nil {
		t.Fatal(err)
	}
	if len(api.sent) != 1 {
		t.Fatalf("sent = %+v", api.sent)
	}
	if api.sent[0].Target != "u1" || !strings.Contains(api.sent[0].Content, order.ID) {
		t.Errorf("sent = %+v", api.sent[0])
	}
}

func TestOutboxFallsBackToC2C(t *testing.T) {
	worker, api, st := newTestBot(t)
	worker.StaffGroup = ""
	order := seedOrder(t, st)
	if err := st.OutboxAdd("new_order", 0, map[string]any{
		"order_id": order.ID, "customer": "张三",
	}); err != nil {
		t.Fatal(err)
	}
	sent, failed := worker.ProcessOutboxOnce(context.Background())
	if sent != 1 || failed != 0 {
		t.Fatalf("sent=%d failed=%d", sent, failed)
	}
	if len(api.sent) != 1 || api.sent[0].Target != "u1" ||
		!strings.Contains(api.sent[0].Content, "新订单") {
		t.Errorf("sent = %+v", api.sent)
	}
}

func TestFullModeMentionCommand(t *testing.T) {
	worker, api, st := newTestBot(t)
	order := seedOrder(t, st)
	raw := eventJSON("fm1", "u1", "owner", "<@A7D0EFBA361C6B381B51454DF3AE851D> 待办", "g1")
	if err := worker.HandleEvent(context.Background(), "GROUP_MESSAGE_CREATE", raw); err != nil {
		t.Fatal(err)
	}
	if len(api.sent) != 1 || !strings.Contains(api.sent[0].Content, order.ID) {
		t.Fatalf("sent = %+v", api.sent)
	}
}

func TestFullModeWithoutMentionIgnored(t *testing.T) {
	worker, api, st := newTestBot(t)
	seedOrder(t, st)
	raw := eventJSON("fm2", "u1", "owner", "待办", "g1")
	if err := worker.HandleEvent(context.Background(), "GROUP_MESSAGE_CREATE", raw); err != nil {
		t.Fatal(err)
	}
	if len(api.sent) != 0 {
		t.Fatalf("没有 @ 不应回复: %+v", api.sent)
	}
}

func TestFullModePlainAtCommand(t *testing.T) {
	worker, api, st := newTestBot(t)
	order := seedOrder(t, st)
	raw := eventJSON("fm3", "u1", "owner", "@小舞 待办", "g1")
	if err := worker.HandleEvent(context.Background(), "GROUP_MESSAGE_CREATE", raw); err != nil {
		t.Fatal(err)
	}
	if len(api.sent) != 1 || !strings.Contains(api.sent[0].Content, order.ID) {
		t.Fatalf("sent = %+v", api.sent)
	}
}

func TestFullModeUnknownAtIgnored(t *testing.T) {
	worker, api, st := newTestBot(t)
	seedOrder(t, st)
	raw := eventJSON("fm4", "u1", "owner", "@张三 你好", "g1")
	if err := worker.HandleEvent(context.Background(), "GROUP_MESSAGE_CREATE", raw); err != nil {
		t.Fatal(err)
	}
	if len(api.sent) != 0 {
		t.Fatalf("未知指令不应回复: %+v", api.sent)
	}
}
