package web

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"workorder/internal/sitecfg"
	"workorder/internal/store"
)

var allowedExt = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".gif": true,
	".pdf": true, ".zip": true, ".ai": true, ".psd": true, ".txt": true, ".csv": true,
	".doc": true, ".docx": true,
}

type formItem struct {
	Name string
	Spec string
	Qty  string
}

type productOption struct {
	Slug      string
	Name      string
	Price     string
	Materials string
	Selected  bool
}

type materialOption struct {
	Name     string
	Selected bool
}

type orderPageData struct {
	baseData
	Today     string
	Values    map[string]string
	Products  []productOption
	Materials []materialOption
	Selected  *sitecfg.Product
}

type successData struct {
	baseData
	OrderID string
	Token   string
	Link    string
}

type trackData struct {
	baseData
	OrderID string
	Phone   string
}

type step struct {
	Label   string
	Done    bool
	Current bool
}

type orderViewData struct {
	baseData
	Order       *store.Order
	Quoted      bool
	Steps       []step
	Outstanding int64
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	s.render(w, "home", http.StatusOK, s.base(w, r, "home"))
}

func (s *Server) handleProducts(w http.ResponseWriter, r *http.Request) {
	s.render(w, "products", http.StatusOK, s.base(w, r, "products"))
}

func (s *Server) handleOrderForm(w http.ResponseWriter, r *http.Request) {
	s.renderOrderForm(w, r, http.StatusOK, "", nil, nil,
		s.findProduct(r.URL.Query().Get("product")))
}

func (s *Server) renderOrderForm(w http.ResponseWriter, r *http.Request, status int,
	errMsg string, values map[string]string, _ []formItem, selected *sitecfg.Product,
) {
	if values == nil {
		values = map[string]string{}
	}
	if selected == nil && len(s.site.Products) > 0 {
		selected = &s.site.Products[0]
	}
	products := make([]productOption, 0, len(s.site.Products))
	for i := range s.site.Products {
		p := &s.site.Products[i]
		products = append(products, productOption{
			Slug: p.Slug, Name: p.Name, Price: p.Price,
			Materials: strings.Join(p.Materials, "|"),
			Selected:  selected != nil && selected.Slug == p.Slug,
		})
	}
	materials := []materialOption{}
	if selected != nil {
		mats := selected.Materials
		if len(mats) == 0 {
			mats = []string{"默认"}
		}
		want := strings.TrimSpace(values["material"])
		matched := false
		for _, name := range mats {
			sel := want != "" && name == want
			if sel {
				matched = true
			}
			materials = append(materials, materialOption{Name: name, Selected: sel})
		}
		if !matched {
			materials[0].Selected = true
			values["material"] = materials[0].Name
		}
	}
	data := orderPageData{
		baseData:  s.base(w, r, "order"),
		Today:     s.store.Today(),
		Values:    values,
		Products:  products,
		Materials: materials,
		Selected:  selected,
	}
	data.Error = errMsg
	s.render(w, "order", status, data)
}

func materialFor(p *sitecfg.Product, requested string) (string, error) {
	mats := p.Materials
	if len(mats) == 0 {
		mats = []string{"默认"}
	}
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return mats[0], nil
	}
	for _, name := range mats {
		if name == requested {
			return name, nil
		}
	}
	return "", fmt.Errorf("请选择正确的材质")
}

func validQQ(text string) bool {
	if len(text) < 5 || len(text) > 12 {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (s *Server) findProduct(slug string) *sitecfg.Product {
	for i := range s.site.Products {
		if s.site.Products[i].Slug == slug {
			return &s.site.Products[i]
		}
	}
	return nil
}

func (s *Server) handleOrderCreate(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.limiter.allow("order:"+ip, 5, time.Hour) {
		s.renderOrderForm(w, r, http.StatusTooManyRequests,
			"提交太频繁了，请过一会儿再试，或直接联系商家。", nil, nil, nil)
		return
	}
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		if err := r.ParseMultipartForm(s.cfg.MaxUploadBytes() * int64(s.cfg.MaxFiles)); err != nil {
			s.renderOrderForm(w, r, http.StatusBadRequest, "表单太大或格式不对，请重试。", nil, nil, nil)
			return
		}
	} else if err := r.ParseForm(); err != nil {
		s.renderOrderForm(w, r, http.StatusBadRequest, "表单格式不对，请重试。", nil, nil, nil)
		return
	}
	selected := s.findProduct(strings.TrimSpace(r.FormValue("product_slug")))
	if selected == nil {
		s.renderOrderForm(w, r, http.StatusBadRequest, "请选择商品。", nil, nil, nil)
		return
	}
	material, err := materialFor(selected, r.FormValue("material"))
	if err != nil {
		s.renderOrderForm(w, r, http.StatusBadRequest, err.Error(), nil, nil, selected)
		return
	}
	values := map[string]string{
		"customer": strings.TrimSpace(r.FormValue("customer")),
		"phone":    strings.TrimSpace(r.FormValue("phone")),
		"contact":  strings.TrimSpace(r.FormValue("contact")),
		"due":      strings.TrimSpace(r.FormValue("due_date")),
		"note":     strings.TrimSpace(r.FormValue("note")),
		"material": material,
		"urgent":   strings.TrimSpace(r.FormValue("urgent")),
	}
	if values["customer"] == "" {
		values["customer"] = "网站访客"
	}
	if !validQQ(values["contact"]) {
		s.renderOrderForm(w, r, http.StatusBadRequest,
			"请填写正确的 QQ 号（5–12 位数字），客服会通过 QQ 联系你。", values, nil, selected)
		return
	}
	if values["phone"] != "" {
		if normalized := store.NormalizePhone(values["phone"]); len(normalized) < 7 || len(normalized) > 15 {
			s.renderOrderForm(w, r, http.StatusBadRequest,
				"手机号格式不对；不填也可以。", values, nil, selected)
			return
		}
	}
	if material == "其他（备注里填写）" && values["note"] == "" {
		s.renderOrderForm(w, r, http.StatusBadRequest,
			"选择「其他」时，请在备注里写清需要的材质。", values, nil, selected)
		return
	}
	spec := material
	if values["urgent"] != "" {
		spec += " · 加急"
		values["urgent"] = "1"
	}
	items := []store.Item{{Name: selected.Name, Spec: spec, Qty: 1}}
	order, err := s.store.CreateOrder(store.CreateOrderInput{
		CustomerName:  values["customer"],
		Contact:       values["contact"],
		Phone:         values["phone"],
		CustomerNote:  values["note"],
		DueDate:       values["due"],
		Source:        "web",
		CreatedBy:     "web",
		CreatedByName: "网站访客",
		Items:         items,
	})
	if err != nil {
		s.renderOrderForm(w, r, http.StatusBadRequest, err.Error(), values, nil, selected)
		return
	}

	if err := s.store.OutboxAdd("new_order", 0, map[string]any{
		"order_id": order.ID,
		"customer": order.CustomerName,
		"items":    len(order.Items),
		"due":      order.DueDate,
	}); err != nil {
		s.logger.Printf("写入新单通知失败: %v", err)
	}
	s.setTrack(w, order.TrackToken)
	http.Redirect(w, r, "/order/success?token="+order.TrackToken, http.StatusSeeOther)
}

func (s *Server) handleOrderSuccess(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	order, err := s.store.GetByToken(token)
	if err != nil {
		s.renderError(w, r, http.StatusNotFound, "订单不存在或链接已失效。")
		return
	}
	data := successData{
		baseData: s.base(w, r, "order"),
		OrderID:  order.ID,
		Token:    order.TrackToken,
		Link:     "/o/" + order.TrackToken,
	}
	s.render(w, "success", http.StatusOK, data)
}

func (s *Server) handleTrackForm(w http.ResponseWriter, r *http.Request) {
	data := trackData{baseData: s.base(w, r, "track"), OrderID: r.URL.Query().Get("order")}
	s.render(w, "track", http.StatusOK, data)
}

func (s *Server) handleTrackSubmit(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	orderID := strings.TrimSpace(r.FormValue("order_id"))
	phone := strings.TrimSpace(r.FormValue("phone"))
	data := trackData{baseData: s.base(w, r, "track"), OrderID: orderID}
	if !s.limiter.allow("track:"+s.clientIP(r), 10, 10*time.Minute) {
		data.Error = "查询太频繁，请稍后再试。"
		s.render(w, "track", http.StatusTooManyRequests, data)
		return
	}
	order, err := s.store.VerifyTrack(orderID, phone)
	if err != nil {
		data.Error = "单号或手机号不匹配，请检查后重试。"
		s.render(w, "track", http.StatusUnauthorized, data)
		return
	}
	s.setTrack(w, order.TrackToken)
	http.Redirect(w, r, "/o/"+order.TrackToken, http.StatusSeeOther)
}

func (s *Server) handleOrderView(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if s.trackToken(r) != token {
		s.renderError(w, r, http.StatusForbidden, "请先用「单号 + 手机号」验证后再查看订单。")
		return
	}
	order, err := s.store.GetByToken(token)
	if err != nil {
		s.renderError(w, r, http.StatusNotFound, "订单不存在。")
		return
	}
	data := orderViewData{
		baseData:    s.base(w, r, "track"),
		Order:       order,
		Quoted:      order.Quoted(),
		Steps:       buildSteps(order.Status),
		Outstanding: order.OutstandingCents(),
	}
	s.render(w, "order_view", http.StatusOK, data)
}

func buildSteps(status string) []step {
	if status == "cancelled" {
		return []step{{Label: "已取消", Current: true}}
	}
	order := []string{"已接单", "制作中", "已完成"}
	current := map[string]int{"pending": 0, "doing": 1, "done": 2}[status]
	steps := make([]step, 0, len(order))
	for i, label := range order {
		steps = append(steps, step{Label: label, Done: i <= current, Current: i == current})
	}
	return steps
}

func (s *Server) handleOrderFile(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if s.trackToken(r) != token {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	order, err := s.store.GetByToken(token)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	for _, attachment := range order.Attachments {
		if attachment.ID != id {
			continue
		}
		path, err := filepath.Abs(attachment.LocalPath)
		if err != nil || !strings.HasPrefix(path, s.attachmentsRoot()) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Disposition",
			"attachment; filename*=UTF-8''"+urlEscape(attachment.Filename))
		http.ServeFile(w, r, path)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) attachmentsRoot() string {
	root, err := filepath.Abs(filepath.Join(s.cfg.DataDir, "attachments"))
	if err != nil {
		return filepath.Join(s.cfg.DataDir, "attachments") + string(os.PathSeparator)
	}
	return root + string(os.PathSeparator)
}

type savedUpload struct {
	Filename    string
	ContentType string
	Path        string
	SHA256      string
	Size        int64
}

func (s *Server) saveFile(dir, filename, contentType string, declared int64,
	open func() (io.ReadCloser, error),
) (*savedUpload, error) {
	name := sanitizeFilename(filename)
	if contentType == "" {
		contentType = mimeByExt(name)
	}
	ext := strings.ToLower(filepath.Ext(name))
	if !allowedExt[ext] {
		return nil, fmt.Errorf("%w: 不支持的文件类型 %s", store.ErrInvalid, ext)
	}
	if declared > s.cfg.MaxUploadBytes() {
		return nil, fmt.Errorf("%w: 文件超过 %dMB", store.ErrInvalid, s.cfg.MaxUploadMB)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	src, err := open()
	if err != nil {
		return nil, err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(dir, ".part-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(src, s.cfg.MaxUploadBytes()+1))
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if written > s.cfg.MaxUploadBytes() {
		return nil, fmt.Errorf("%w: 文件超过 %dMB", store.ErrInvalid, s.cfg.MaxUploadMB)
	}
	if written == 0 {
		return nil, errors.New("文件是空的")
	}
	sum := hex.EncodeToString(hasher.Sum(nil))
	final := filepath.Join(dir, sum[:12]+"-"+name)
	if err := os.Rename(tmpName, final); err != nil {
		return nil, err
	}
	return &savedUpload{
		Filename:    name,
		ContentType: contentType,
		Path:        final,
		SHA256:      sum,
		Size:        written,
	}, nil
}

func sanitizeFilename(name string) string {
	base := filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	base = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' || r == ':' || r == '*' ||
			r == '?' || r == '"' || r == '<' || r == '>' || r == '|' {
			return '_'
		}
		return r
	}, base)
	base = strings.Trim(base, ". ")
	if base == "" {
		base = "file"
	}
	if len([]rune(base)) > 80 {
		rs := []rune(base)
		base = string(rs[:80])
	}
	return base
}

func urlEscape(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "%", "%25"), " ", "%20")
}
