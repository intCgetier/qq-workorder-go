package store

import (
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	tz, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(filepath.Join(t.TempDir(), "test.db"), tz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestCreateOrderAndVerifyTrack(t *testing.T) {
	st := newTestStore(t)
	order, err := st.CreateOrder(CreateOrderInput{
		CustomerName: "张三",
		Phone:        "138-0013-8000",
		Contact:      "wx_zhangsan",
		CustomerNote: "加急",
		DueDate:      "2026-12-01",
		Items: []Item{
			{Name: "名片", Spec: "90x54mm 双面", Qty: 500},
			{Name: "海报", Spec: "A2", Qty: 2},
		},
	})
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}
	if !regexp.MustCompile(`^[0-9]{4}-[0-9]{8}-[A-Z2-9]{4}$`).MatchString(order.ID) {
		t.Errorf("id = %q", order.ID)
	}
	if order.Status != "pending" || order.Quoted() {
		t.Errorf("status=%q quoted=%v", order.Status, order.Quoted())
	}
	if order.Phone != "13800138000" {
		t.Errorf("phone = %q", order.Phone)
	}
	if len(order.Items) != 2 || order.Items[0].Qty != 500 {
		t.Errorf("items = %+v", order.Items)
	}
	if order.TrackToken == "" {
		t.Fatal("token 为空")
	}
	if _, err := st.VerifyTrack(order.ID, "13800138000"); err != nil {
		t.Errorf("VerifyTrack 正确手机号: %v", err)
	}
	if _, err := st.VerifyTrack(order.ID, "13900000000"); err != ErrNotFound {
		t.Errorf("错误手机号 err = %v", err)
	}
	if _, err := st.GetByToken("nope"); err != ErrNotFound {
		t.Errorf("错误 token err = %v", err)
	}
}

func TestResolveOrderBySequenceAndDate(t *testing.T) {
	st := newTestStore(t)
	order, err := st.CreateOrder(CreateOrderInput{
		CustomerName: "王五",
		Contact:      "10003",
		Items:        []Item{{Name: "思政笔记", Qty: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	seq := order.ID[:4]
	for _, ref := range []string{seq, order.ID[:13], order.ID} {
		got, err := st.ResolveOrder(ref)
		if err != nil || got.ID != order.ID {
			t.Errorf("ResolveOrder(%q) = %+v, %v", ref, got, err)
		}
	}
}

func TestOrderWithoutPhoneTracksByQQ(t *testing.T) {
	st := newTestStore(t)
	order, err := st.CreateOrder(CreateOrderInput{
		CustomerName: "李四",
		Contact:      "10002",
		Items:        []Item{{Name: "文章代抄写", Qty: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.VerifyTrack(order.ID, "10002"); err != nil {
		t.Fatalf("QQ 查询失败: %v", err)
	}
	if _, err := st.VerifyTrack(order.ID, ""); err != ErrNotFound {
		t.Errorf("空凭据应查不到，err = %v", err)
	}
}

func TestQuoteAndPayments(t *testing.T) {
	st := newTestStore(t)
	order, err := st.CreateOrder(CreateOrderInput{
		CustomerName: "李四", Phone: "13900000000",
		Items: []Item{{Name: "画册", Qty: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetQuote(order.ID, 120000, "staff"); err != nil {
		t.Fatalf("SetQuote: %v", err)
	}
	if err := st.AddPayment(order.ID, 50000, "微信", "定金", "staff"); err != nil {
		t.Fatalf("AddPayment: %v", err)
	}
	loaded, err := st.GetByID(order.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Quoted() || loaded.TotalCents != 120000 || loaded.PaidCents != 50000 {
		t.Errorf("order = %+v", loaded)
	}
	if loaded.OutstandingCents() != 70000 {
		t.Errorf("outstanding = %d", loaded.OutstandingCents())
	}
	if err := st.SetStatus(order.ID, "doing", "staff", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus(order.ID, "done", "staff", "完成"); err != nil {
		t.Fatal(err)
	}
	loaded, _ = st.GetByID(order.ID)
	if loaded.Status != "done" || loaded.CompletedAt == "" {
		t.Errorf("status = %+v", loaded)
	}
}

func TestAttachmentsDedupe(t *testing.T) {
	st := newTestStore(t)
	order, err := st.CreateOrder(CreateOrderInput{
		CustomerName: "王五", Phone: "13700000000",
		Items: []Item{{Name: "单页", Qty: 100}},
	})
	if err != nil {
		t.Fatal(err)
	}
	inserted, err := st.SaveAttachment(order.ID, "a.pdf", "application/pdf", "/tmp/a.pdf", 10, "hash1", "web")
	if err != nil || !inserted {
		t.Fatalf("first insert = %v, %v", inserted, err)
	}
	inserted, err = st.SaveAttachment(order.ID, "a.pdf", "application/pdf", "/tmp/a.pdf", 10, "hash1", "web")
	if err != nil || inserted {
		t.Fatalf("dedupe insert = %v, %v", inserted, err)
	}
	loaded, _ := st.GetByID(order.ID)
	if len(loaded.Attachments) != 1 {
		t.Errorf("attachments = %d", len(loaded.Attachments))
	}
}

func TestChatFlowAndHandoff(t *testing.T) {
	st := newTestStore(t)
	visitorID, err := st.EnsureVisitor("sid-hash")
	if err != nil {
		t.Fatal(err)
	}
	conv, err := st.ConversationForVisitor(visitorID)
	if err != nil {
		t.Fatal(err)
	}
	again, err := st.ConversationForVisitor(visitorID)
	if err != nil || again.ID != conv.ID {
		t.Fatalf("会话应复用: %v %+v", err, again)
	}
	id1, err := st.AddMessage(conv.ID, "visitor", "你好", 0, "", "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	id2, err := st.AddMessage(conv.ID, "visitor", "你好", 0, "", "c1", "")
	if err != nil || id2 != id1 {
		t.Fatalf("重复 client_msg_id 应返回同一条: %d vs %d, %v", id1, id2, err)
	}
	if _, err := st.AddMessage(conv.ID, "ai", "你好，需要什么？", 0, "", "", `{"source":"rule"}`); err != nil {
		t.Fatal(err)
	}
	messages, err := st.MessagesSince(conv.ID, 0, 10)
	if err != nil || len(messages) != 2 {
		t.Fatalf("messages = %d, %v", len(messages), err)
	}
	changed, err := st.RequestHandoff(conv.ID, "user")
	if err != nil || !changed {
		t.Fatalf("handoff = %v, %v", changed, err)
	}
	conv, _ = st.ConversationByID(conv.ID)
	if conv.Status != "waiting" {
		t.Errorf("status = %s", conv.Status)
	}
	outbox, err := st.PendingOutbox(10)
	if err != nil || len(outbox) != 1 || outbox[0].Kind != "handoff" {
		t.Fatalf("outbox = %+v, %v", outbox, err)
	}
	if err := st.MarkOutboxSent(outbox[0].ID); err != nil {
		t.Fatal(err)
	}
	pending, _ := st.PendingOutbox(10)
	if len(pending) != 0 {
		t.Errorf("pending = %d", len(pending))
	}
}

func TestCustomerCannotSeeOtherVisitorConversation(t *testing.T) {
	st := newTestStore(t)
	v1, _ := st.EnsureVisitor("hash-1")
	v2, _ := st.EnsureVisitor("hash-2")
	c1, _ := st.ConversationForVisitor(v1)
	c2, _ := st.ConversationForVisitor(v2)
	if c1.ID == c2.ID || c1.Token == c2.Token {
		t.Fatal("不同访客的会话必须隔离")
	}
}
