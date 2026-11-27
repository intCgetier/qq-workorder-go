package web

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"workorder/internal/ai"
	"workorder/internal/config"
	"workorder/internal/sitecfg"
	"workorder/internal/store"
)

type testEnv struct {
	server *httptest.Server
	client *http.Client
	store  *store.Store
	cfg    config.Config
	base   *url.URL
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	tz, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), tz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	cfg := config.Config{
		DataDir:           dir,
		BaseURL:           "http://example.test",
		TrackSalt:         "test-salt",
		Timezone:          "Asia/Shanghai",
		MaxUploadMB:       2,
		MaxFiles:          3,
		AdminPassword:     "test-pass",
		AdminSessionHours: 12,
		AITimeout:         5 * time.Second,
	}
	site := sitecfg.Default()
	engine := ai.New(nil, "", "", "", 5*time.Second, site)
	kbDir := filepath.Join(dir, "kb")
	if err := os.MkdirAll(kbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kbDir, "faq.md"),
		[]byte("## 多久出货\n常规 3 个工作日。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := engine.LoadKB(kbDir); err != nil {
		t.Fatal(err)
	}
	srv, err := New(cfg, st, site, engine)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	client := ts.Client()
	client.Jar = jar
	base, _ := url.Parse(ts.URL)
	return &testEnv{server: ts, client: client, store: st, cfg: cfg, base: base}
}

func (e *testEnv) csrf(t *testing.T) string {
	t.Helper()
	for _, cookie := range e.client.Jar.Cookies(e.base) {
		if cookie.Name == csrfCookie {
			return cookie.Value
		}
	}
	t.Fatal("缺少 csrf cookie")
	return ""
}

func (e *testEnv) get(t *testing.T, path string) (*http.Response, string) {
	t.Helper()
	resp, err := e.client.Get(e.server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func TestHomeAndHealth(t *testing.T) {
	env := newTestEnv(t)
	resp, body := env.get(t, "/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !strings.Contains(body, "猫栈工作室") || !strings.Contains(body, "热门服务") {
		t.Errorf("首页内容不对")
	}
	resp, body = env.get(t, "/healthz")
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(body) != "ok" {
		t.Errorf("healthz = %d %q", resp.StatusCode, body)
	}
}

func TestOrderCreateAndTrack(t *testing.T) {
	env := newTestEnv(t)
	_, _ = env.get(t, "/order")
	csrf := env.csrf(t)

	// 没有 CSRF 必须拒绝
	resp, err := env.client.PostForm(env.server.URL+"/order", url.Values{"customer": {"张三"}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("no-csrf status = %d", resp.StatusCode)
	}
	resp.Body.Close()

	body, contentType := orderMultipart(t, csrf)
	req, _ := http.NewRequest(http.MethodPost, env.server.URL+"/order", body)
	req.Header.Set("Content-Type", contentType)
	env.client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err = env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("order status = %d", resp.StatusCode)
	}
	location := resp.Header.Get("Location")
	token := strings.TrimPrefix(location, "/order/success?token=")
	if token == "" || token == location {
		t.Fatalf("location = %q", location)
	}
	env.client.CheckRedirect = nil

	var outboxCount int
	if err := env.store.DB().QueryRow(
		`SELECT COUNT(*) FROM qq_outbox WHERE kind = 'new_order' AND sent_at = ''`,
	).Scan(&outboxCount); err != nil || outboxCount != 1 {
		t.Fatalf("新订单应写入 outbox: count=%d err=%v", outboxCount, err)
	}

	resp, page := env.get(t, "/order/success?token="+token)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "收到啦") {
		t.Fatalf("success page = %d", resp.StatusCode)
	}
	if !strings.Contains(page, "3964737922") {
		t.Errorf("success page missing service QQ")
	}
	resp, page = env.get(t, "/o/"+token)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "待报价") {
		t.Fatalf("order view = %d", resp.StatusCode)
	}
	if !strings.Contains(page, "文章代抄写") {
		t.Errorf("明细缺失")
	}

	// 错误手机号查不到
	resp, _ = env.postForm(t, "/track", url.Values{
		"_csrf": {csrf}, "order_id": {"ORD-20990101-001"}, "phone": {"13800138000"},
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong order status = %d", resp.StatusCode)
	}

	// 正确单号 + 手机号
	orderID := regexp.MustCompile(`[0-9]{4}-[0-9]{8}-[A-Z2-9]{4}`).FindString(page)
	resp, page = env.postForm(t, "/track", url.Values{
		"_csrf": {csrf}, "order_id": {orderID}, "phone": {"138-0013-8000"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("track status = %d", resp.StatusCode)
	}
	if !strings.Contains(page, orderID) {
		t.Errorf("查询后页面缺少单号")
	}
}

func TestAdminLoginQuoteAndStatus(t *testing.T) {
	env := newTestEnv(t)

	// 未登录访问后台会落到登录页。
	resp, body := env.get(t, "/admin")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "管理密码") {
		t.Fatalf("admin redirect = %d", resp.StatusCode)
	}
	csrf := env.csrf(t)

	// 错误密码。
	resp, _ = env.postForm(t, "/admin/login", url.Values{
		"_csrf": {csrf}, "password": {"wrong"},
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d", resp.StatusCode)
	}

	// 正确密码。
	resp, body = env.postForm(t, "/admin/login", url.Values{
		"_csrf": {csrf}, "password": {"test-pass"},
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "总览") {
		t.Fatalf("login = %d", resp.StatusCode)
	}

	order, err := env.store.CreateOrder(store.CreateOrderInput{
		CustomerName: "张三",
		Contact:      "10001",
		CreatedBy:    "test",
		Items:        []store.Item{{Name: "文章代抄写", Qty: 1000}},
	})
	if err != nil {
		t.Fatal(err)
	}

	resp, body = env.get(t, "/admin/orders/"+order.ID)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, order.ID) {
		t.Fatalf("admin order = %d", resp.StatusCode)
	}

	resp, _ = env.postForm(t, "/admin/orders/"+order.ID+"/quote", url.Values{
		"_csrf": {csrf}, "amount": {"130"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("quote = %d", resp.StatusCode)
	}
	got, err := env.store.GetByID(order.ID)
	if err != nil || got.TotalCents != 13000 || !got.Quoted() {
		t.Fatalf("quote not saved: %+v err=%v", got, err)
	}

	resp, _ = env.postForm(t, "/admin/orders/"+order.ID+"/status", url.Values{
		"_csrf": {csrf}, "status": {"doing"}, "note": {"开始做"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	resp, _ = env.postForm(t, "/admin/orders/"+order.ID+"/payment", url.Values{
		"_csrf": {csrf}, "amount": {"130"}, "method": {"微信"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("payment = %d", resp.StatusCode)
	}
	got, err = env.store.GetByID(order.ID)
	if err != nil || got.Status != "doing" || got.PaidCents != 13000 {
		t.Fatalf("admin mutations not saved: %+v err=%v", got, err)
	}
}

func TestProductsAndPrefill(t *testing.T) {
	env := newTestEnv(t)
	resp, body := env.get(t, "/products")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "文章代抄写") {
		t.Fatalf("products page = %d", resp.StatusCode)
	}
	resp, body = env.get(t, "/order?product=copy")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "文章代抄写") {
		t.Fatalf("prefill = %d", resp.StatusCode)
	}
}

func TestOrderWithoutPhoneTracksByQQ(t *testing.T) {
	env := newTestEnv(t)
	_, _ = env.get(t, "/order")
	csrf := env.csrf(t)

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	fields := map[string]string{
		"_csrf":        csrf,
		"customer":     "李四",
		"contact":      "10002",
		"product_slug": "copy",
		"material":     "桂电红纸",
	}
	for key, value := range fields {
		_ = writer.WriteField(key, value)
	}
	_ = writer.Close()

	req, _ := http.NewRequest(http.MethodPost, env.server.URL+"/order", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	env.client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("order without phone status = %d", resp.StatusCode)
	}
	env.client.CheckRedirect = nil

	var orderID string
	if err := env.store.DB().QueryRow(
		`SELECT id FROM orders ORDER BY created_at DESC, id DESC LIMIT 1`).Scan(&orderID); err != nil {
		t.Fatal(err)
	}
	resp, page := env.postForm(t, "/track", url.Values{
		"_csrf": {csrf}, "order_id": {orderID}, "phone": {"10002"},
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "待报价") {
		t.Fatalf("track by QQ = %d", resp.StatusCode)
	}
}

func TestOrderViewRequiresTrackCookie(t *testing.T) {
	env := newTestEnv(t)
	// 直接访问别人的 token（没有 track cookie）应 403
	resp, _ := env.get(t, "/o/some-token")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestChatAIAndHandoff(t *testing.T) {
	env := newTestEnv(t)
	_, page := env.get(t, "/support")
	token := regexp.MustCompile(`data-token="([^"]+)"`).FindStringSubmatch(page)
	if len(token) != 2 {
		t.Fatalf("没有找到会话 token")
	}
	convToken := token[1]
	csrf := env.csrf(t)

	resp := env.postJSON(t, "/api/chat/send", map[string]any{
		"token": convToken, "content": "名片多少钱", "client_msg_id": "c1",
	}, csrf)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("send status = %d", resp.StatusCode)
	}
	resp.Body.Close()

	reply := env.waitForMessage(t, convToken, "千字 5 元")
	if reply == "" {
		t.Fatal("AI 没有回复")
	}

	// 转人工
	resp = env.postJSON(t, "/api/chat/handoff", map[string]any{
		"token": convToken, "reason": "user",
	}, csrf)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("handoff status = %d", resp.StatusCode)
	}
	resp.Body.Close()

	poll := env.poll(t, convToken, 0)
	if poll.Status != "waiting" {
		t.Errorf("status = %s", poll.Status)
	}
	var kind string
	var pending int
	if err := env.store.DB().QueryRow(
		`SELECT kind, COUNT(*) FROM qq_outbox WHERE sent_at = '' GROUP BY kind LIMIT 1`,
	).Scan(&kind, &pending); err != nil || pending == 0 {
		t.Fatalf("outbox 没有待发通知: %v", err)
	}
	if kind != "handoff" {
		t.Errorf("kind = %s", kind)
	}
}

func TestChatUpload(t *testing.T) {
	env := newTestEnv(t)
	_, page := env.get(t, "/support")
	match := regexp.MustCompile(`data-token="([^"]+)"`).FindStringSubmatch(page)
	if len(match) != 2 {
		t.Fatal("没有会话 token")
	}
	convToken := match[1]
	csrf := env.csrf(t)

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("_csrf", csrf)
	_ = writer.WriteField("token", convToken)
	part, _ := writer.CreateFormFile("file", "参考图.png")
	_, _ = part.Write([]byte("\x89PNG fake"))
	_ = writer.Close()

	req, _ := http.NewRequest(http.MethodPost, env.server.URL+"/api/chat/upload", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-CSRF", csrf)
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("upload = %d %s", resp.StatusCode, body)
	}
	if env.waitForMessage(t, convToken, "发送了文件") == "" {
		t.Fatal("上传消息没有出现")
	}
}

func (e *testEnv) postForm(t *testing.T, path string, values url.Values) (*http.Response, string) {
	t.Helper()
	resp, err := e.client.PostForm(e.server.URL+path, values)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func (e *testEnv) postJSON(t *testing.T, path string, payload any, csrf string) *http.Response {
	t.Helper()
	data, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPost, e.server.URL+path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF", csrf)
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

type pollResult struct {
	Status   string `json:"status"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
}

func (e *testEnv) poll(t *testing.T, token string, since int64) pollResult {
	t.Helper()
	resp, err := e.client.Get(e.server.URL + "/api/chat/poll?token=" + url.QueryEscape(token) +
		"&since=" + strconv.FormatInt(since, 10))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out pollResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (e *testEnv) waitForMessage(t *testing.T, token, contains string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		result := e.poll(t, token, 0)
		for _, message := range result.Messages {
			if strings.Contains(message.Content, contains) {
				return message.Content
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return ""
}

func orderMultipart(t *testing.T, csrf string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	fields := map[string]string{
		"_csrf":        csrf,
		"customer":     "张三",
		"phone":        "13800138000",
		"contact":      "10001",
		"note":         "请尽快",
		"product_slug": "copy",
		"material":     "桂电红纸",
	}
	for key, value := range fields {
		_ = writer.WriteField(key, value)
	}
	part, err := writer.CreateFormFile("files", "参考图.pdf")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("%PDF-1.4 test"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, writer.FormDataContentType()
}
