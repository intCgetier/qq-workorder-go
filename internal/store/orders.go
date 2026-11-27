package store

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// ErrNotFound 表示记录不存在。
var ErrNotFound = errors.New("not found")

// ErrInvalid 表示输入不合法（文案可直接展示给客户）。
var ErrInvalid = errors.New("invalid input")

// Item 是订单明细。
type Item struct {
	Name           string
	Spec           string
	Qty            float64
	Unit           string
	UnitPriceCents *int64
}

// CreateOrderInput 是建单输入。网站的 TotalCents 恒为 0（客户不报价）。
type CreateOrderInput struct {
	CustomerName  string
	Contact       string
	Phone         string
	CustomerNote  string
	DueDate       string
	Source        string
	GroupOpenID   string
	CreatedBy     string
	CreatedByName string
	Items         []Item
	TotalCents    int64
}

// Attachment 是订单/会话附件。
type Attachment struct {
	ID          int64
	Filename    string
	ContentType string
	LocalPath   string
	SHA256      string
	SizeBytes   int64
	CreatedAt   string
}

// Order 是订单聚合。
type Order struct {
	ID            string
	Source        string
	GroupOpenID   string
	CustomerName  string
	Contact       string
	Phone         string
	TrackToken    string
	Assignee      string
	Status        string
	TotalCents    int64
	PaidCents     int64
	Note          string
	CustomerNote  string
	DueDate       string
	QuotedAt      string
	CreatedBy     string
	CreatedByName string
	CreatedAt     string
	UpdatedAt     string
	CompletedAt   string
	Items         []Item
	Attachments   []Attachment
}

// OutstandingCents 是未收金额（多收时为负）。
func (o Order) OutstandingCents() int64 { return o.TotalCents - o.PaidCents }

// Quoted 表示商家是否已经报价。
func (o Order) Quoted() bool { return o.TotalCents > 0 || o.QuotedAt != "" }

// StatusLabel 是给客户看的状态文案。
func (o Order) StatusLabel() string {
	switch o.Status {
	case "pending":
		return "已接单"
	case "doing":
		return "制作中"
	case "done":
		return "已完成"
	case "cancelled":
		return "已取消"
	default:
		return o.Status
	}
}

// NormalizePhone 只保留数字，并去掉 +86 前缀。
func NormalizePhone(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	digits := b.String()
	if len(digits) > 11 && strings.HasPrefix(digits, "86") {
		digits = digits[2:]
	}
	return digits
}

// CreateOrder 建单：生成单号与查询 token，写入明细与审计。
func (s *Store) CreateOrder(in CreateOrderInput) (*Order, error) {
	name := strings.TrimSpace(in.CustomerName)
	if name == "" || len([]rune(name)) > 40 {
		return nil, fmt.Errorf("%w: 客户名不能为空且不超过 40 字", ErrInvalid)
	}
	if in.Source == "" {
		in.Source = "web"
	}
	phone := NormalizePhone(in.Phone)
	if phone != "" && (len(phone) < 7 || len(phone) > 15) {
		return nil, fmt.Errorf("%w: 手机号格式不对（可留空）", ErrInvalid)
	}
	if len(in.Items) == 0 || len(in.Items) > 50 {
		return nil, fmt.Errorf("%w: 明细需为 1~50 条", ErrInvalid)
	}
	for i := range in.Items {
		in.Items[i].Name = strings.TrimSpace(in.Items[i].Name)
		if in.Items[i].Name == "" || len([]rune(in.Items[i].Name)) > 80 {
			return nil, fmt.Errorf("%w: 第 %d 条明细名称不合法", ErrInvalid, i+1)
		}
		if in.Items[i].Qty <= 0 || in.Items[i].Qty > 1_000_000 {
			return nil, fmt.Errorf("%w: 第 %d 条数量不合法", ErrInvalid, i+1)
		}
		in.Items[i].Spec = strings.TrimSpace(in.Items[i].Spec)
		in.Items[i].Unit = strings.TrimSpace(in.Items[i].Unit)
	}
	if len([]rune(in.CustomerNote)) > 1000 {
		return nil, fmt.Errorf("%w: 备注太长了", ErrInvalid)
	}
	if in.DueDate != "" {
		if _, err := time.ParseInLocation("2006-01-02", in.DueDate, s.tz); err != nil {
			return nil, fmt.Errorf("%w: 交期格式应为 YYYY-MM-DD", ErrInvalid)
		}
	}
	now := s.Now()
	for attempt := 0; attempt < 6; attempt++ {
		id, err := s.nextOrderID(now[:10])
		if err != nil {
			return nil, err
		}
		token, err := randomToken(16)
		if err != nil {
			return nil, err
		}
		order, err := s.insertOrder(id, token, in, now)
		if err == nil {
			return order, nil
		}
		if !isUniqueViolation(err) {
			return nil, err
		}
	}
	return nil, errors.New("生成订单号失败，请重试")
}

// nextOrderID 生成「编号-日期-随机值」，例如 0001-20261126-7K3Q。
// 编号按天从 0001 递增，随机值用于降低单号被猜中的概率。
func (s *Store) nextOrderID(today string) (string, error) {
	day := strings.ReplaceAll(today, "-", "")
	var seq int
	if err := s.db.QueryRow(
		`SELECT COALESCE(MAX(CAST(SUBSTR(id, 1, 4) AS INTEGER)), 0)
         FROM orders WHERE id GLOB ?`, "[0-9][0-9][0-9][0-9]-"+day+"-*",
	).Scan(&seq); err != nil {
		return "", err
	}
	code, err := randomCode(4)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%04d-%s-%s", seq+1, day, code), nil
}

func (s *Store) insertOrder(id, token string, in CreateOrderInput, now string) (*Order, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO orders
        (id, source, group_openid, customer_name, customer_contact, owner_phone, track_token,
         status, total_cents, note, customer_note, due_date, quoted_at,
         created_by, created_by_name, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, '', ?, ?, ?, ?, ?, ?, ?)`,
		id, in.Source, in.GroupOpenID, in.CustomerName, in.Contact, NormalizePhone(in.Phone),
		token, in.TotalCents, in.CustomerNote, in.DueDate, "", in.CreatedBy, in.CreatedByName,
		now, now,
	)
	if err != nil {
		return nil, err
	}
	for pos, item := range in.Items {
		var price any
		if item.UnitPriceCents != nil {
			price = *item.UnitPriceCents
		}
		if _, err := tx.Exec(`INSERT INTO order_items
            (order_id, name, spec, qty, unit, unit_price_cents, position)
            VALUES (?, ?, ?, ?, ?, ?, ?)`,
			id, item.Name, item.Spec, item.Qty, item.Unit, price, pos,
		); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO audit_log (order_id, action, detail, actor, created_at)
        VALUES (?, 'created', ?, ?, ?)`,
		id, "来源="+in.Source, in.CreatedBy, now,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetByID(id)
}

// GetByID 按单号读取订单；不存在返回 ErrNotFound。
func (s *Store) GetByID(id string) (*Order, error) {
	row := s.db.QueryRow(`SELECT id, source, group_openid, customer_name, customer_contact,
        owner_phone, track_token, assignee, status, total_cents, note, customer_note,
        due_date, quoted_at, created_by, created_by_name, created_at, updated_at,
        completed_at,
        (SELECT COALESCE(SUM(amount_cents), 0) FROM payments p WHERE p.order_id = o.id)
        FROM orders o WHERE id = ?`, strings.ToUpper(strings.TrimSpace(id)))
	return s.scanOrder(row)
}

// GetByToken 按查询 token 读取订单（客户视角）。
func (s *Store) GetByToken(token string) (*Order, error) {
	row := s.db.QueryRow(`SELECT id, source, group_openid, customer_name, customer_contact,
        owner_phone, track_token, assignee, status, total_cents, note, customer_note,
        due_date, quoted_at, created_by, created_by_name, created_at, updated_at,
        completed_at,
        (SELECT COALESCE(SUM(amount_cents), 0) FROM payments p WHERE p.order_id = o.id)
        FROM orders o WHERE track_token = ?`, token)
	return s.scanOrder(row)
}

// VerifyTrack 校验「单号 + 手机号」，成功返回订单。
func (s *Store) VerifyTrack(id, contact string) (*Order, error) {
	raw := strings.TrimSpace(contact)
	if raw == "" {
		return nil, ErrNotFound
	}
	normalized := NormalizePhone(raw)
	row := s.db.QueryRow(`SELECT id FROM orders WHERE id = ? AND (
        (owner_phone != '' AND owner_phone = ?) OR
        (customer_contact != '' AND customer_contact = ?))`,
		strings.ToUpper(strings.TrimSpace(id)), normalized, raw)
	var found string
	if err := row.Scan(&found); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return s.GetByID(found)
}

func (s *Store) scanOrder(row *sql.Row) (*Order, error) {
	o := &Order{}
	err := row.Scan(&o.ID, &o.Source, &o.GroupOpenID, &o.CustomerName, &o.Contact,
		&o.Phone, &o.TrackToken, &o.Assignee, &o.Status, &o.TotalCents, &o.Note,
		&o.CustomerNote, &o.DueDate, &o.QuotedAt, &o.CreatedBy, &o.CreatedByName,
		&o.CreatedAt, &o.UpdatedAt, &o.CompletedAt, &o.PaidCents)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := s.loadItems(o); err != nil {
		return nil, err
	}
	if err := s.loadAttachments(o); err != nil {
		return nil, err
	}
	return o, nil
}

func (s *Store) loadItems(o *Order) error {
	rows, err := s.db.Query(`SELECT name, spec, qty, unit, unit_price_cents
        FROM order_items WHERE order_id = ? ORDER BY position, id`, o.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item Item
		var price sql.NullInt64
		if err := rows.Scan(&item.Name, &item.Spec, &item.Qty, &item.Unit, &price); err != nil {
			return err
		}
		if price.Valid {
			v := price.Int64
			item.UnitPriceCents = &v
		}
		o.Items = append(o.Items, item)
	}
	return rows.Err()
}

func (s *Store) loadAttachments(o *Order) error {
	rows, err := s.db.Query(`SELECT id, filename, content_type, size_bytes, sha256, local_path, created_at
        FROM attachments WHERE order_id = ? AND visible_to_customer = 1 ORDER BY id`, o.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a Attachment
		if err := rows.Scan(&a.ID, &a.Filename, &a.ContentType, &a.SizeBytes, &a.SHA256,
			&a.LocalPath, &a.CreatedAt); err != nil {
			return err
		}
		o.Attachments = append(o.Attachments, a)
	}
	return rows.Err()
}

// SaveAttachment 把已落盘的文件登记到订单（同单同内容去重）。
func (s *Store) SaveAttachment(orderID, filename, contentType, localPath string,
	sizeBytes int64, sha, uploadedBy string,
) (bool, error) {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO attachments
        (order_id, filename, content_type, size_bytes, sha256, local_path, uploaded_by,
         visible_to_customer, created_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?)`,
		orderID, filename, contentType, sizeBytes, sha, localPath, uploadedBy, s.Now())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// AddPayment 记录收款（供机器人和后台使用）。
func (s *Store) AddPayment(orderID string, cents int64, method, note, actor string) error {
	if cents <= 0 {
		return fmt.Errorf("%w: 收款金额必须大于 0", ErrInvalid)
	}
	if _, err := s.GetByID(orderID); err != nil {
		return err
	}
	now := s.Now()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO payments
        (order_id, amount_cents, method, note, paid_at, created_by, created_at)
        VALUES (?, ?, ?, ?, ?, ?, ?)`,
		orderID, cents, method, note, now, actor, now,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO audit_log (order_id, action, detail, actor, created_at)
        VALUES (?, 'payment', ?, ?, ?)`,
		orderID, "+"+plainAmount(cents), actor, now,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE orders SET updated_at = ? WHERE id = ?`, now, orderID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetStatus 流转状态（pending/doing/done/cancelled）。
func (s *Store) SetStatus(orderID, status, actor, note string) error {
	valid := map[string]bool{"pending": true, "doing": true, "done": true, "cancelled": true}
	if !valid[status] {
		return fmt.Errorf("%w: 未知状态 %s", ErrInvalid, status)
	}
	now := s.Now()
	completed := ""
	if status == "done" {
		completed = now
	}
	res, err := s.db.Exec(`UPDATE orders SET status = ?, updated_at = ?,
        completed_at = CASE WHEN ? != '' THEN ? ELSE completed_at END WHERE id = ?`,
		status, now, completed, completed, orderID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	_, err = s.db.Exec(`INSERT INTO audit_log (order_id, action, detail, actor, created_at)
        VALUES (?, 'status', ?, ?, ?)`, orderID, "状态→"+status+" "+note, actor, now)
	return err
}

// SetQuote 商家报价：写金额与报价时间（客户视角变为已报价）。
func (s *Store) SetQuote(orderID string, cents int64, actor string) error {
	if cents < 0 {
		return fmt.Errorf("%w: 金额不能为负", ErrInvalid)
	}
	now := s.Now()
	res, err := s.db.Exec(`UPDATE orders SET total_cents = ?, quoted_at = COALESCE(NULLIF(quoted_at, ''), ?),
        updated_at = ? WHERE id = ?`, cents, now, now, orderID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	_, err = s.db.Exec(`INSERT INTO audit_log (order_id, action, detail, actor, created_at)
        VALUES (?, 'quote', ?, ?, ?)`, orderID, plainAmount(cents), actor, now)
	return err
}

func plainAmount(cents int64) string {
	return strconv.FormatFloat(float64(cents)/100, 'f', 2, 64)
}

// RoundToCents 把元转成分（四舍五入）。
func RoundToCents(yuan float64) int64 {
	return int64(math.Round(yuan * 100))
}
