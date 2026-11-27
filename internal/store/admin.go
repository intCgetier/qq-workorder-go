package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// OrderFilter 是后台订单列表的筛选条件。
type OrderFilter struct {
	Status string
	Query  string
	Limit  int
	Offset int
}

// OrderStats 是后台首页统计。
type OrderStats struct {
	Pending   int
	Doing     int
	Done      int
	Cancelled int
	Unquoted  int
	Today     int
	Total     int
	PaidCents int64
	DoneCents int64
}

// AuditEntry 是一条订单操作记录。
type AuditEntry struct {
	ID        int64
	Action    string
	Detail    string
	Actor     string
	CreatedAt string
}

// ListOrders 按状态/关键词分页查询订单，返回订单与总数。
func (s *Store) ListOrders(f OrderFilter) ([]Order, int, error) {
	where := []string{"1=1"}
	args := []any{}
	switch f.Status {
	case "pending", "doing", "done", "cancelled":
		where = append(where, "status = ?")
		args = append(args, f.Status)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + q + "%"
		where = append(where, `(id LIKE ? OR customer_name LIKE ? OR customer_contact LIKE ?
            OR owner_phone LIKE ? OR customer_note LIKE ?)`)
		args = append(args, like, like, like, like, like)
	}
	clause := strings.Join(where, " AND ")

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM orders WHERE `+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.Query(`SELECT id FROM orders WHERE `+clause+`
        ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	orders := make([]Order, 0, len(ids))
	for _, id := range ids {
		order, err := s.GetByID(id)
		if err != nil {
			continue
		}
		orders = append(orders, *order)
	}
	return orders, total, nil
}

// Stats 返回后台首页统计。
func (s *Store) Stats() (OrderStats, error) {
	var st OrderStats
	rows, err := s.db.Query(`SELECT status, COUNT(*) FROM orders GROUP BY status`)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return st, err
		}
		switch status {
		case "pending":
			st.Pending = count
		case "doing":
			st.Doing = count
		case "done":
			st.Done = count
		case "cancelled":
			st.Cancelled = count
		}
		st.Total += count
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM orders
        WHERE total_cents = 0 AND quoted_at = ''`).Scan(&st.Unquoted); err != nil {
		return st, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM orders WHERE created_at LIKE ?`,
		s.Today()+"%").Scan(&st.Today); err != nil {
		return st, err
	}
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(amount_cents), 0) FROM payments`).
		Scan(&st.PaidCents); err != nil {
		return st, err
	}
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(total_cents), 0) FROM orders
        WHERE status = 'done'`).Scan(&st.DoneCents); err != nil {
		return st, err
	}
	return st, nil
}

// SetNote 更新商家内部备注（客户看不到）。
func (s *Store) SetNote(orderID, note, actor string) error {
	note = strings.TrimSpace(note)
	if len([]rune(note)) > 1000 {
		return fmt.Errorf("%w: 备注不能超过 1000 字", ErrInvalid)
	}
	now := s.Now()
	res, err := s.db.Exec(`UPDATE orders SET note = ?, updated_at = ? WHERE id = ?`,
		note, now, strings.ToUpper(strings.TrimSpace(orderID)))
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	_, err = s.db.Exec(`INSERT INTO audit_log (order_id, action, detail, actor, created_at)
        VALUES (?, 'note', ?, ?, ?)`, orderID, "更新内部备注", actor, now)
	return err
}

// AuditLog 返回订单操作记录，按时间正序。
func (s *Store) AuditLog(orderID string) ([]AuditEntry, error) {
	rows, err := s.db.Query(`SELECT id, action, detail, actor, created_at
        FROM audit_log WHERE order_id = ? ORDER BY id`, strings.ToUpper(strings.TrimSpace(orderID)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.Action, &e.Detail, &e.Actor, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetAttachment 读取订单附件（后台可看所有可见性）。
func (s *Store) GetAttachment(orderID string, id int64) (*Attachment, error) {
	var a Attachment
	err := s.db.QueryRow(`SELECT id, filename, content_type, size_bytes, sha256, local_path, created_at
        FROM attachments WHERE id = ? AND order_id = ?`,
		id, strings.ToUpper(strings.TrimSpace(orderID))).Scan(
		&a.ID, &a.Filename, &a.ContentType, &a.SizeBytes, &a.SHA256, &a.LocalPath, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}
