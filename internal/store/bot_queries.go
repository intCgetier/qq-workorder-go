package store

import (
	"database/sql"
	"errors"
	"strings"
)

// MarkSeen 记录并判断事件是否第一次出现（用于 QQ 重复推送去重）。
func (s *Store) MarkSeen(key string) bool {
	if key == "" {
		return true
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO events_seen (key, received_at) VALUES (?, ?)`,
		key, s.Now())
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

// ResolveOrder 支持完整单号、编号（0001）、编号-日期、旧 ORD- 单号，
// 以及旧单号的后三位（取最近一单）。
func (s *Store) ResolveOrder(ref string) (*Order, error) {
	raw := strings.ToUpper(strings.TrimSpace(ref))
	if raw == "" {
		return nil, ErrNotFound
	}
	candidates := []string{raw}
	if !strings.HasPrefix(raw, "ORD-") {
		candidates = append(candidates, "ORD-"+raw)
	}
	for _, candidate := range candidates {
		order, err := s.GetByID(candidate)
		if err == nil {
			return order, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	if digitsOnly(raw) {
		// 新格式按天编号：0001 → 0001-YYYYMMDD-随机值
		var id string
		err := s.db.QueryRow(`SELECT id FROM orders WHERE id GLOB ? ORDER BY id DESC LIMIT 1`,
			leftPad(raw, 4)+"-*").Scan(&id)
		if err == nil {
			return s.GetByID(id)
		}
		// 兼容旧 ORD-YYYYMMDD-NNN 的后三位
		if len(raw) <= 3 {
			err = s.db.QueryRow(`SELECT id FROM orders WHERE id LIKE ? ORDER BY id DESC LIMIT 1`,
				"%-"+leftPad(raw, 3)).Scan(&id)
			if err == nil {
				return s.GetByID(id)
			}
		}
	}
	if strings.Contains(raw, "-") {
		// 支持只输入「编号-日期」
		var id string
		err := s.db.QueryRow(`SELECT id FROM orders WHERE id LIKE ? ORDER BY id DESC LIMIT 1`,
			raw+"-%").Scan(&id)
		if err == nil {
			return s.GetByID(id)
		}
	}
	return nil, ErrNotFound
}

// OpenOrders 返回未完成订单，按交期（空值靠后）排序。
func (s *Store) OpenOrders(limit int) ([]Order, error) {
	return s.ordersByQuery(`SELECT id FROM orders WHERE status IN ('pending', 'doing')
        ORDER BY CASE WHEN due_date = '' THEN 1 ELSE 0 END, due_date, created_at DESC
        LIMIT ?`, limit)
}

// RecentOrders 返回最新订单。
func (s *Store) RecentOrders(limit int) ([]Order, error) {
	return s.ordersByQuery(`SELECT id FROM orders ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
}

func (s *Store) ordersByQuery(query string, limit int) ([]Order, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	rows, err := s.db.Query(query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	orders := make([]Order, 0, len(ids))
	for _, id := range ids {
		order, err := s.GetByID(id)
		if err != nil {
			continue
		}
		orders = append(orders, *order)
	}
	return orders, nil
}

// RecentMessages 返回会话最近 N 条消息（按时间正序）。
func (s *Store) RecentMessages(convID int64, limit int) ([]Message, error) {
	if limit <= 0 || limit > 50 {
		limit = 8
	}
	rows, err := s.db.Query(`SELECT m.id, m.conversation_id, m.role, m.content, m.attachment_id,
        COALESCE(a.filename, ''), m.author_label, m.meta_json, m.created_at
        FROM messages m LEFT JOIN attachments a ON a.id = m.attachment_id
        WHERE m.conversation_id = ? ORDER BY m.id DESC LIMIT ?`, convID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.ConversationID, &m.Role, &m.Content, &m.AttachmentID,
			&m.AttachmentName, &m.AuthorLabel, &m.MetaJSON, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	for left, right := 0, len(out)-1; left < right; left, right = left+1, right-1 {
		out[left], out[right] = out[right], out[left]
	}
	return out, rows.Err()
}

// LastVisitorMessage 取会话最后一条访客消息，用于通知摘要。
func (s *Store) LastVisitorMessage(convID int64) (string, error) {
	var content string
	err := s.db.QueryRow(`SELECT content FROM messages
        WHERE conversation_id = ? AND role = 'visitor' ORDER BY id DESC LIMIT 1`,
		convID).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return content, err
}

// WaitingConversations 返回排队中的会话。
func (s *Store) WaitingConversations(limit int) ([]Conversation, error) {
	return s.conversationsByQuery(`SELECT id, token, visitor_id, status, assigned_openid, order_id,
        summary, ai_enabled, created_at, last_msg_at, closed_at
        FROM conversations WHERE status = 'waiting' ORDER BY last_msg_at LIMIT ?`, limit)
}

// AssignedConversations 返回某个员工已接入的会话。
func (s *Store) AssignedConversations(openid string, limit int) ([]Conversation, error) {
	return s.conversationsByQuery(`SELECT id, token, visitor_id, status, assigned_openid, order_id,
        summary, ai_enabled, created_at, last_msg_at, closed_at
        FROM conversations WHERE status = 'assigned' AND assigned_openid = ?
        ORDER BY last_msg_at DESC LIMIT ?`, limit, openid)
}

func (s *Store) conversationsByQuery(query string, limit int, extra ...any) ([]Conversation, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	args := append(extra, limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		c := Conversation{}
		var aiEnabled int
		if err := rows.Scan(&c.ID, &c.Token, &c.VisitorID, &c.Status, &c.AssignedOpenID,
			&c.OrderID, &c.Summary, &aiEnabled, &c.CreatedAt, &c.LastMsgAt, &c.ClosedAt); err != nil {
			return nil, err
		}
		c.AIEnabled = aiEnabled == 1
		out = append(out, c)
	}
	return out, rows.Err()
}

func digitsOnly(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func leftPad(text string, width int) string {
	for len(text) < width {
		text = "0" + text
	}
	return text
}
