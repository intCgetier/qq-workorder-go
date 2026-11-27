// Package web 提供面向客户的网站：宣传页、下单、查进度、在线客服。
package web

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log"
	"mime"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"workorder/internal/ai"
	"workorder/internal/config"
	"workorder/internal/sitecfg"
	"workorder/internal/store"
)

//go:embed templates/*.html static/*
var assets embed.FS

// Server 是网站的 HTTP 服务。
type Server struct {
	cfg     config.Config
	store   *store.Store
	site    sitecfg.Site
	ai      *ai.Engine
	tpl     map[string]*template.Template
	mux     *http.ServeMux
	limiter *limiter
	chatSem chan struct{}
	logger  *log.Logger
}

// New 装配路由与模板。
func New(cfg config.Config, st *store.Store, site sitecfg.Site, engine *ai.Engine) (*Server, error) {
	tpl, err := loadTemplates()
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:     cfg,
		store:   st,
		site:    site,
		ai:      engine,
		tpl:     tpl,
		limiter: newLimiter(),
		chatSem: make(chan struct{}, 8),
		logger:  log.Default(),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleHome)
	mux.HandleFunc("GET /products", s.handleProducts)
	mux.HandleFunc("GET /order", s.handleOrderForm)
	mux.HandleFunc("POST /order", s.handleOrderCreate)
	mux.HandleFunc("GET /order/success", s.handleOrderSuccess)
	mux.HandleFunc("GET /track", s.handleTrackForm)
	mux.HandleFunc("POST /track", s.handleTrackSubmit)
	mux.HandleFunc("GET /o/{token}", s.handleOrderView)
	mux.HandleFunc("GET /o/{token}/files/{id}", s.handleOrderFile)
	mux.HandleFunc("GET /support", s.handleSupport)
	mux.HandleFunc("POST /api/chat/send", s.handleChatSend)
	mux.HandleFunc("GET /api/chat/poll", s.handleChatPoll)
	mux.HandleFunc("POST /api/chat/handoff", s.handleChatHandoff)
	mux.HandleFunc("POST /api/chat/upload", s.handleChatUpload)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /media/{name}", s.handleMedia)

	// 后台：密码登录后管理订单；未配置 WORKORDER_ADMIN_PASSWORD 时登录页提示未启用。
	mux.HandleFunc("GET /admin/login", s.handleAdminLoginForm)
	mux.HandleFunc("POST /admin/login", s.handleAdminLogin)
	mux.HandleFunc("POST /admin/logout", s.handleAdminLogout)
	mux.HandleFunc("GET /admin", s.requireAdmin(s.handleAdminDashboard))
	mux.HandleFunc("GET /admin/orders", s.requireAdmin(s.handleAdminOrders))
	mux.HandleFunc("GET /admin/orders/{id}", s.requireAdmin(s.handleAdminOrder))
	mux.HandleFunc("POST /admin/orders/{id}/quote", s.requireAdmin(s.handleAdminQuote))
	mux.HandleFunc("POST /admin/orders/{id}/status", s.requireAdmin(s.handleAdminStatus))
	mux.HandleFunc("POST /admin/orders/{id}/payment", s.requireAdmin(s.handleAdminPayment))
	mux.HandleFunc("POST /admin/orders/{id}/note", s.requireAdmin(s.handleAdminNote))
	mux.HandleFunc("GET /admin/orders/{id}/files/{file}", s.requireAdmin(s.handleAdminFile))
	static, err := fsSub(assets, "static")
	if err != nil {
		return nil, err
	}
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(static))))
	s.mux = mux
	return s, nil
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(data []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(data)
}

// Handler 返回带中间件的 HTTP handler。
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		rec.Header().Set("X-Content-Type-Options", "nosniff")
		rec.Header().Set("X-Frame-Options", "DENY")
		rec.Header().Set("Referrer-Policy", "no-referrer")
		rec.Header().Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; "+
				"script-src 'self' 'unsafe-inline'; connect-src 'self'; form-action 'self'; "+
				"frame-ancestors 'none'; base-uri 'none'")

		defer func() {
			if panicValue := recover(); panicValue != nil {
				s.logger.Printf("panic: %v %s %s", panicValue, r.Method, r.URL.Path)
				http.Error(rec, "服务器开小差了，请稍后重试", http.StatusInternalServerError)
			}
			s.logger.Printf("%s %s %d %s", r.Method, r.URL.Path, rec.status, time.Since(start))
		}()

		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			maxBody := s.cfg.MaxUploadBytes()*int64(s.cfg.MaxFiles) + (1 << 20)
			r.Body = http.MaxBytesReader(rec, r.Body, maxBody)
			if !s.checkCSRF(r) {
				http.Error(rec, "请求校验失败，请刷新页面重试", http.StatusForbidden)
				return
			}
		}
		s.ensureSession(rec, r)
		s.mux.ServeHTTP(rec, r)
	})
}

// ---------- 会话与 CSRF ----------

const (
	sidCookie   = "wo_vid"
	csrfCookie  = "wo_csrf"
	trackCookie = "wo_track"
)

func (s *Server) ensureSession(w http.ResponseWriter, r *http.Request) (sid, csrf string) {
	if c, err := r.Cookie(sidCookie); err == nil && len(c.Value) >= 16 {
		sid = c.Value
	} else {
		sid = randomB64(24)
		s.setCookie(w, sidCookie, sid, 180*24*time.Hour, true)
		r.AddCookie(&http.Cookie{Name: sidCookie, Value: sid})
	}
	if c, err := r.Cookie(csrfCookie); err == nil && len(c.Value) >= 16 {
		csrf = c.Value
	} else {
		csrf = randomB64(24)
		s.setCookie(w, csrfCookie, csrf, 12*time.Hour, false)
		r.AddCookie(&http.Cookie{Name: csrfCookie, Value: csrf})
	}
	return sid, csrf
}

func (s *Server) visitorHash(r *http.Request) string {
	c, err := r.Cookie(sidCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(c.Value))
	return hex.EncodeToString(sum[:])
}

func (s *Server) checkCSRF(r *http.Request) bool {
	cookie, err := r.Cookie(csrfCookie)
	if err != nil || cookie.Value == "" {
		return false
	}
	token := r.Header.Get("X-CSRF")
	if token == "" {
		token = r.FormValue("_csrf")
	}
	if token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(cookie.Value)) == 1
}

func (s *Server) setCookie(w http.ResponseWriter, name, value string, ttl time.Duration, httpOnly bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: httpOnly,
		Secure:   strings.HasPrefix(s.cfg.BaseURL, "https://"),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) setTrack(w http.ResponseWriter, token string) {
	s.setCookie(w, trackCookie, token+"."+s.sign(token), 30*24*time.Hour, true)
}

func (s *Server) trackToken(r *http.Request) string {
	c, err := r.Cookie(trackCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	token, signature, ok := strings.Cut(c.Value, ".")
	if !ok || !hmac.Equal([]byte(signature), []byte(s.sign(token))) {
		return ""
	}
	return token
}

func (s *Server) sign(value string) string {
	mac := hmac.New(sha256.New, []byte(s.cfg.TrackSalt))
	mac.Write([]byte(value))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func randomB64(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// ---------- 渲染与工具 ----------

type navItem struct {
	Href   string
	Label  string
	Icon   string
	Active bool
}

type baseData struct {
	Site    sitecfg.Site
	CSRF    string
	Active  string
	Year    int
	Error   string
	Flash   string
	BaseURL string
	Nav     []navItem
}

func (s *Server) base(w http.ResponseWriter, r *http.Request, active string) baseData {
	_, csrf := s.ensureSession(w, r)
	nav := []navItem{
		{Href: "/", Label: "首页", Icon: "🏠", Active: active == "home"},
		{Href: "/products", Label: "服务", Icon: "🧰", Active: active == "products"},
		{Href: "/track", Label: "查单", Icon: "🔎", Active: active == "track"},
		{Href: "/support", Label: "客服", Icon: "💬", Active: active == "support"},
	}
	return baseData{
		Site:    s.site,
		CSRF:    csrf,
		Active:  active,
		Year:    time.Now().Year(),
		BaseURL: s.cfg.BaseURL,
		Nav:     nav,
	}
}

func (s *Server) render(w http.ResponseWriter, page string, status int, data any) {
	tpl, ok := s.tpl[page]
	if !ok {
		http.Error(w, "模板不存在", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		s.logger.Printf("渲染失败 %s: %v", page, err)
		http.Error(w, "页面渲染失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

func (s *Server) renderError(w http.ResponseWriter, r *http.Request, status int, message string) {
	data := struct {
		baseData
		Status  int
		Message string
	}{baseData: s.base(w, r, ""), Status: status, Message: message}
	s.render(w, "error", status, data)
}

func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			if ip, _, ok := strings.Cut(forwarded, ","); ok {
				return strings.TrimSpace(ip)
			}
			return strings.TrimSpace(forwarded)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func loadTemplates() (map[string]*template.Template, error) {
	funcs := template.FuncMap{
		"money": formatCents,
		"neg":   func(v int64) int64 { return -v },
		"dash": func(v string) string {
			if strings.TrimSpace(v) == "" {
				return "—"
			}
			return v
		},
		"qty":  formatQty,
		"yuan": centsToYuan,
	}
	pages := map[string]string{
		"home": "layout.html", "products": "layout.html", "order": "layout.html",
		"success": "layout.html", "track": "layout.html", "order_view": "layout.html",
		"support": "layout.html", "error": "layout.html",
		"admin_login": "admin_layout.html", "admin_dashboard": "admin_layout.html",
		"admin_orders": "admin_layout.html", "admin_order": "admin_layout.html",
	}
	out := make(map[string]*template.Template, len(pages))
	for page, layout := range pages {
		tpl, err := template.New(page).Funcs(funcs).ParseFS(assets,
			"templates/"+layout, "templates/"+page+".html")
		if err != nil {
			return nil, fmt.Errorf("解析模板 %s: %w", page, err)
		}
		out[page] = tpl
	}
	return out, nil
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.PathValue("name"))
	if name == "." || name == "/" || strings.HasPrefix(name, ".") {
		http.NotFound(w, r)
		return
	}
	path := filepath.Join(s.cfg.DataDir, "site", name)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeFile(w, r, path)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(); err != nil {
		http.Error(w, "db down", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok"))
}

func mimeByExt(name string) string {
	if value := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); value != "" {
		return value
	}
	return "application/octet-stream"
}

// ---------- 限流 ----------

type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{hits: make(map[string][]time.Time)} }

func (l *limiter) allow(key string, limit int, window time.Duration) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	recent := l.hits[key][:0]
	for _, stamp := range l.hits[key] {
		if now.Sub(stamp) < window {
			recent = append(recent, stamp)
		}
	}
	if len(recent) >= limit {
		l.hits[key] = recent
		return false
	}
	l.hits[key] = append(recent, now)
	return true
}

const (
	adminCookie = "wo_admin"
	adminActor  = "web-admin"
)

type adminBaseData struct {
	baseData
	Admin       bool
	AdminActive string
}

type adminLoginData struct {
	adminBaseData
	Disabled bool
}

type adminDashboardData struct {
	adminBaseData
	Today  string
	Stats  store.OrderStats
	Recent []store.Order
	Open   []store.Order
}

type adminOrdersData struct {
	adminBaseData
	Orders      []store.Order
	Stats       store.OrderStats
	Total       int
	Page        int
	Pages       int
	Prev        int
	Next        int
	HasPrev     bool
	HasNext     bool
	Status      string
	Query       string
	IsAll       bool
	IsPending   bool
	IsDoing     bool
	IsDone      bool
	IsCancelled bool
}

type adminOrderData struct {
	adminBaseData
	Order           *store.Order
	Audit           []store.AuditEntry
	Outstanding     int64
	StatusPending   bool
	StatusDoing     bool
	StatusDone      bool
	StatusCancelled bool
}

func (s *Server) adminEnabled() bool {
	return strings.TrimSpace(s.cfg.AdminPassword) != ""
}

func (s *Server) adminTTL() time.Duration {
	hours := s.cfg.AdminSessionHours
	if hours < 1 || hours > 72 {
		hours = 12
	}
	return time.Duration(hours) * time.Hour
}

func (s *Server) adminKey() []byte {
	sum := sha256.Sum256([]byte(s.cfg.TrackSalt + "\x00" + s.cfg.AdminPassword))
	return sum[:]
}

func (s *Server) adminSign(payload string) string {
	mac := hmac.New(sha256.New, s.adminKey())
	mac.Write([]byte(payload))
	return fmt.Sprintf("%x", mac.Sum(nil))
}

func (s *Server) issueAdmin(w http.ResponseWriter) {
	payload := fmt.Sprintf("%d.%s", time.Now().Add(s.adminTTL()).Unix(), randomB64(12))
	s.setCookie(w, adminCookie, payload+"."+s.adminSign(payload), s.adminTTL(), true)
}

func (s *Server) clearAdmin(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     adminCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   strings.HasPrefix(s.cfg.BaseURL, "https://"),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) isAdmin(r *http.Request) bool {
	if !s.adminEnabled() {
		return false
	}
	c, err := r.Cookie(adminCookie)
	if err != nil || c.Value == "" {
		return false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 3 || parts[1] == "" {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || time.Now().Unix() >= exp {
		return false
	}
	payload := parts[0] + "." + parts[1]
	want := s.adminSign(payload)
	return hmac.Equal([]byte(parts[2]), []byte(want))
}

func passwordsEqual(a, b string) bool {
	ah := sha256.Sum256([]byte(a))
	bh := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ah[:], bh[:]) == 1
}

func (s *Server) adminBase(w http.ResponseWriter, r *http.Request, active string, authed bool) adminBaseData {
	return adminBaseData{
		baseData:    s.base(w, r, ""),
		Admin:       authed,
		AdminActive: active,
	}
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAdmin(r) {
			http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

func (s *Server) handleAdminLoginForm(w http.ResponseWriter, r *http.Request) {
	if !s.adminEnabled() {
		data := adminLoginData{adminBaseData: s.adminBase(w, r, "", false), Disabled: true}
		s.render(w, "admin_login", http.StatusServiceUnavailable, data)
		return
	}
	if s.isAdmin(r) {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return
	}
	data := adminLoginData{adminBaseData: s.adminBase(w, r, "", false)}
	s.render(w, "admin_login", http.StatusOK, data)
}

func (s *Server) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	if !s.adminEnabled() {
		data := adminLoginData{adminBaseData: s.adminBase(w, r, "", false), Disabled: true}
		s.render(w, "admin_login", http.StatusServiceUnavailable, data)
		return
	}
	if !s.limiter.allow("admin-login:"+s.clientIP(r), 5, 10*time.Minute) {
		data := adminLoginData{adminBaseData: s.adminBase(w, r, "", false)}
		data.Error = "尝试太频繁了，请 10 分钟后再试。"
		s.render(w, "admin_login", http.StatusTooManyRequests, data)
		return
	}
	_ = r.ParseForm()
	if !passwordsEqual(r.FormValue("password"), s.cfg.AdminPassword) {
		data := adminLoginData{adminBaseData: s.adminBase(w, r, "", false)}
		data.Error = "密码不对，请重试。"
		s.render(w, "admin_login", http.StatusUnauthorized, data)
		return
	}
	s.issueAdmin(w)
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (s *Server) handleAdminLogout(w http.ResponseWriter, r *http.Request) {
	s.clearAdmin(w)
	http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
}

func (s *Server) handleAdminDashboard(w http.ResponseWriter, r *http.Request) {
	stats, err := s.store.Stats()
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "统计读取失败。")
		return
	}
	recent, err := s.store.RecentOrders(8)
	if err != nil {
		recent = nil
	}
	open, err := s.store.OpenOrders(8)
	if err != nil {
		open = nil
	}
	data := adminDashboardData{
		adminBaseData: s.adminBase(w, r, "dashboard", true),
		Today:         s.store.Today(),
		Stats:         stats,
		Recent:        recent,
		Open:          open,
	}
	s.render(w, "admin_dashboard", http.StatusOK, data)
}

func (s *Server) handleAdminOrders(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	switch status {
	case "pending", "doing", "done", "cancelled":
	default:
		status = ""
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	const limit = 20
	orders, total, err := s.store.ListOrders(store.OrderFilter{
		Status: status,
		Query:  query,
		Limit:  limit,
		Offset: (page - 1) * limit,
	})
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "订单读取失败。")
		return
	}
	pages := (total + limit - 1) / limit
	if pages > 0 && page > pages {
		page = pages
		orders, total, err = s.store.ListOrders(store.OrderFilter{
			Status: status,
			Query:  query,
			Limit:  limit,
			Offset: (page - 1) * limit,
		})
		if err != nil {
			s.renderError(w, r, http.StatusInternalServerError, "订单读取失败。")
			return
		}
	}
	stats, err := s.store.Stats()
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "统计读取失败。")
		return
	}
	data := adminOrdersData{
		adminBaseData: s.adminBase(w, r, "orders", true),
		Orders:        orders,
		Stats:         stats,
		Total:         total,
		Page:          page,
		Pages:         pages,
		Status:        status,
		Query:         query,
		IsAll:         status == "",
		IsPending:     status == "pending",
		IsDoing:       status == "doing",
		IsDone:        status == "done",
		IsCancelled:   status == "cancelled",
	}
	if page > 1 {
		data.Prev = page - 1
		data.HasPrev = true
	}
	if pages > page {
		data.Next = page + 1
		data.HasNext = true
	}
	s.render(w, "admin_orders", http.StatusOK, data)
}

func (s *Server) adminOrderData(w http.ResponseWriter, r *http.Request, id string, errMsg string) (*adminOrderData, error) {
	order, err := s.store.GetByID(id)
	if err != nil {
		return nil, err
	}
	audit, err := s.store.AuditLog(order.ID)
	if err != nil {
		return nil, err
	}
	data := &adminOrderData{
		adminBaseData:   s.adminBase(w, r, "orders", true),
		Order:           order,
		Audit:           audit,
		Outstanding:     order.OutstandingCents(),
		StatusPending:   order.Status == "pending",
		StatusDoing:     order.Status == "doing",
		StatusDone:      order.Status == "done",
		StatusCancelled: order.Status == "cancelled",
	}
	data.Error = errMsg
	return data, nil
}

func (s *Server) renderAdminOrder(w http.ResponseWriter, r *http.Request, id string, status int, errMsg string) {
	data, err := s.adminOrderData(w, r, id, errMsg)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "订单不存在", http.StatusNotFound)
			return
		}
		http.Error(w, "订单读取失败", http.StatusInternalServerError)
		return
	}
	s.render(w, "admin_order", status, data)
}

func (s *Server) handleAdminOrder(w http.ResponseWriter, r *http.Request) {
	s.renderAdminOrder(w, r, r.PathValue("id"), http.StatusOK, "")
}

func (s *Server) handleAdminQuote(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	raw := strings.TrimSpace(r.FormValue("amount"))
	yuan, err := strconv.ParseFloat(raw, 64)
	if err != nil || yuan < 0 || yuan > 10_000_000 {
		s.renderAdminOrder(w, r, id, http.StatusBadRequest, "报价金额不合法，请填 0–1000 万的数字。")
		return
	}
	if err := s.store.SetQuote(id, store.RoundToCents(yuan), adminActor); err != nil {
		s.renderAdminOrder(w, r, id, http.StatusBadRequest, "报价保存失败："+err.Error())
		return
	}
	http.Redirect(w, r, "/admin/orders/"+id, http.StatusSeeOther)
}

func (s *Server) handleAdminStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	status := strings.TrimSpace(r.FormValue("status"))
	note := strings.TrimSpace(r.FormValue("note"))
	if err := s.store.SetStatus(id, status, adminActor, note); err != nil {
		s.renderAdminOrder(w, r, id, http.StatusBadRequest, "状态更新失败："+err.Error())
		return
	}
	http.Redirect(w, r, "/admin/orders/"+id, http.StatusSeeOther)
}

func (s *Server) handleAdminPayment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	raw := strings.TrimSpace(r.FormValue("amount"))
	yuan, err := strconv.ParseFloat(raw, 64)
	if err != nil || yuan <= 0 || yuan > 10_000_000 {
		s.renderAdminOrder(w, r, id, http.StatusBadRequest, "收款金额不合法，请填大于 0 的数字。")
		return
	}
	method := strings.TrimSpace(r.FormValue("method"))
	switch method {
	case "微信", "支付宝", "现金", "其他":
	default:
		method = "其他"
	}
	note := strings.TrimSpace(r.FormValue("note"))
	if err := s.store.AddPayment(id, store.RoundToCents(yuan), method, note, adminActor); err != nil {
		s.renderAdminOrder(w, r, id, http.StatusBadRequest, "记收款失败："+err.Error())
		return
	}
	http.Redirect(w, r, "/admin/orders/"+id, http.StatusSeeOther)
}

func (s *Server) handleAdminNote(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.SetNote(id, r.FormValue("note"), adminActor); err != nil {
		s.renderAdminOrder(w, r, id, http.StatusBadRequest, "备注保存失败："+err.Error())
		return
	}
	http.Redirect(w, r, "/admin/orders/"+id, http.StatusSeeOther)
}

func (s *Server) handleAdminFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	fileID, err := strconv.ParseInt(r.PathValue("file"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	attachment, err := s.store.GetAttachment(id, fileID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	path, err := filepath.Abs(attachment.LocalPath)
	if err != nil || !strings.HasPrefix(path, s.attachmentsRoot()) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Disposition",
		"attachment; filename*=UTF-8''"+urlEscape(attachment.Filename))
	http.ServeFile(w, r, path)
}
