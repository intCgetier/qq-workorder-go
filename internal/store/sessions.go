package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// Conversation 是网站访客的客服会话。
type Conversation struct {
	ID             int64
	Token          string
	VisitorID      int64
	Status         string
	AssignedOpenID string
	OrderID        string
	Summary        string
	AIEnabled      bool
	CreatedAt      string
	LastMsgAt      string
	ClosedAt       string
}

// Message 是一条会话消息。
type Message struct {
	ID             int64
	ConversationID int64
	Role           string
	Content        string
	AttachmentID   int64
	AttachmentName string
	AuthorLabel    string
	MetaJSON       string
	CreatedAt      string
}

// OutboxItem 是待发往 QQ 群的通知。
type OutboxItem struct {
	ID             int64
	Kind           string
	ConversationID int64
	PayloadJSON    string
	CreatedAt      string
	Attempts       int
}

// EnsureVisitor 按会话 cookie 的 hash 取或建访客。
func (s *Store) EnsureVisitor(sidHash string) (int64, error) {
	now := s.Now()
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO visitors (sid_hash, created_at, last_seen)
        VALUES (?, ?, ?)`, sidHash, now, now); err != nil {
		return 0, err
	}
	if _, err := s.db.Exec(`UPDATE visitors SET last_seen = ? WHERE sid_hash = ?`, now, sidHash); err != nil {
		return 0, err
	}
	var id int64
	err := s.db.QueryRow(`SELECT id FROM visitors WHERE sid_hash = ?`, sidHash).Scan(&id)
	return id, err
}

// ConversationForVisitor 返回当前未结束的会话，没有则新建。
func (s *Store) ConversationForVisitor(visitorID int64) (*Conversation, error) {
	conv, err := s.latestConversation(visitorID)
	if err == nil {
		return conv, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	now := s.Now()
	for attempt := 0; attempt < 5; attempt++ {
		token, err := randomToken(18)
		if err != nil {
			return nil, err
		}
		res, err := s.db.Exec(`INSERT INTO conversations
            (token, visitor_id, status, created_at, last_msg_at)
            VALUES (?, ?, 'ai', ?, ?)`, token, visitorID, now, now)
		if err != nil {
			if isUniqueViolation(err) {
				continue
			}
			return nil, err
		}
		id, _ := res.LastInsertId()
		return s.ConversationByID(id)
	}
	return nil, errors.New("创建会话失败，请重试")
}

func (s *Store) latestConversation(visitorID int64) (*Conversation, error) {
	row := s.db.QueryRow(`SELECT id, token, visitor_id, status, assigned_openid, order_id,
        summary, ai_enabled, created_at, last_msg_at, closed_at
        FROM conversations WHERE visitor_id = ? AND status != 'closed'
        ORDER BY id DESC LIMIT 1`, visitorID)
	return scanConversation(row)
}

// ConversationByToken 按会话 token 读取。
func (s *Store) ConversationByToken(token string) (*Conversation, error) {
	row := s.db.QueryRow(`SELECT id, token, visitor_id, status, assigned_openid, order_id,
        summary, ai_enabled, created_at, last_msg_at, closed_at
        FROM conversations WHERE token = ?`, token)
	return scanConversation(row)
}

// ConversationByID 按 id 读取。
func (s *Store) ConversationByID(id int64) (*Conversation, error) {
	row := s.db.QueryRow(`SELECT id, token, visitor_id, status, assigned_openid, order_id,
        summary, ai_enabled, created_at, last_msg_at, closed_at
        FROM conversations WHERE id = ?`, id)
	return scanConversation(row)
}

func scanConversation(row *sql.Row) (*Conversation, error) {
	c := &Conversation{}
	var aiEnabled int
	err := row.Scan(&c.ID, &c.Token, &c.VisitorID, &c.Status, &c.AssignedOpenID, &c.OrderID,
		&c.Summary, &aiEnabled, &c.CreatedAt, &c.LastMsgAt, &c.ClosedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c.AIEnabled = aiEnabled == 1
	return c, nil
}

// AddMessage 追加消息；同一 clientMsgID 重复提交返回已有 id。
// 调用方不传 clientMsgID 时生成随机值，避免空串撞唯一索引。
func (s *Store) AddMessage(convID int64, role, content string, attachmentID int64,
	author, clientMsgID, metaJSON string,
) (int64, error) {
	if clientMsgID == "" {
		clientMsgID, _ = randomToken(12)
	}
	now := s.Now()
	res, err := s.db.Exec(`INSERT OR IGNORE INTO messages
        (conversation_id, role, content, attachment_id, author_label, client_msg_id, meta_json, created_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		convID, role, content, attachmentID, author, clientMsgID, metaJSON, now)
	if err != nil {
		return 0, err
	}
	if id, _ := res.LastInsertId(); id > 0 {
		if _, err := s.db.Exec(`UPDATE conversations SET last_msg_at = ? WHERE id = ?`, now, convID); err != nil {
			return 0, err
		}
		return id, nil
	}
	if clientMsgID != "" {
		var id int64
		err := s.db.QueryRow(`SELECT id FROM messages WHERE conversation_id = ? AND client_msg_id = ?`,
			convID, clientMsgID).Scan(&id)
		if err == nil {
			return id, nil
		}
	}
	return 0, fmt.Errorf("写入消息失败")
}

// MessagesSince 返回 since 之后的消息（按 id 升序）。
func (s *Store) MessagesSince(convID, since int64, limit int) ([]Message, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	rows, err := s.db.Query(`SELECT m.id, m.conversation_id, m.role, m.content, m.attachment_id,
        COALESCE(a.filename, ''), m.author_label, m.meta_json, m.created_at
        FROM messages m LEFT JOIN attachments a ON a.id = m.attachment_id
        WHERE m.conversation_id = ? AND m.id > ? ORDER BY m.id LIMIT ?`, convID, since, limit)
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
	return out, rows.Err()
}

// RequestHandoff 把会话转入 waiting，并投递一条 QQ 通知。
func (s *Store) RequestHandoff(convID int64, reason string) (bool, error) {
	res, err := s.db.Exec(`UPDATE conversations SET status = 'waiting'
        WHERE id = ? AND status = 'ai'`, convID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	if _, err := s.AddMessage(convID, "system", "已转接商家客服，请稍候。", 0, "", "", ""); err != nil {
		return false, err
	}
	if err := s.OutboxAdd("handoff", convID, map[string]any{
		"reason": reason,
		"at":     s.Now(),
	}); err != nil {
		return false, err
	}
	return true, nil
}

// SetConversationStatus 更新会话状态（供机器人/后台使用）。
func (s *Store) SetConversationStatus(convID int64, status, assigned string) error {
	valid := map[string]bool{"ai": true, "waiting": true, "assigned": true, "closed": true}
	if !valid[status] {
		return fmt.Errorf("%w: 未知会话状态 %s", ErrInvalid, status)
	}
	closed := ""
	if status == "closed" {
		closed = s.Now()
	}
	_, err := s.db.Exec(`UPDATE conversations SET status = ?, assigned_openid = ?,
        closed_at = CASE WHEN ? != '' THEN ? ELSE closed_at END WHERE id = ?`,
		status, assigned, closed, closed, convID)
	return err
}

// SetConversationOrder 把会话与订单关联。
func (s *Store) SetConversationOrder(convID int64, orderID string) error {
	_, err := s.db.Exec(`UPDATE conversations SET order_id = ? WHERE id = ?`, orderID, convID)
	return err
}

// ChatAttachment 保存聊天附件并返回附件 id。
func (s *Store) ChatAttachment(convID int64, filename, contentType, localPath, sha string,
	sizeBytes int64, uploadedBy string,
) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO attachments
        (order_id, conversation_id, filename, content_type, size_bytes, sha256, local_path,
         uploaded_by, visible_to_customer, created_at)
        VALUES ('', ?, ?, ?, ?, ?, ?, ?, 1, ?)`,
		convID, filename, contentType, sizeBytes, sha, localPath, uploadedBy, s.Now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// OutboxAdd 写一条待发往 QQ 的通知。
func (s *Store) OutboxAdd(kind string, convID int64, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO qq_outbox (kind, conversation_id, payload_json, created_at)
        VALUES (?, ?, ?, ?)`, kind, convID, string(raw), s.Now())
	return err
}

// PendingOutbox 取未发送通知（机器人进程消费）。
func (s *Store) PendingOutbox(limit int) ([]OutboxItem, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id, kind, conversation_id, payload_json, created_at, attempts
        FROM qq_outbox WHERE sent_at = '' ORDER BY id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxItem
	for rows.Next() {
		var item OutboxItem
		if err := rows.Scan(&item.ID, &item.Kind, &item.ConversationID, &item.PayloadJSON,
			&item.CreatedAt, &item.Attempts); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// MarkOutboxSent 标记通知已发送。
func (s *Store) MarkOutboxSent(id int64) error {
	_, err := s.db.Exec(`UPDATE qq_outbox SET sent_at = ? WHERE id = ?`, s.Now(), id)
	return err
}

// MarkOutboxFailed 记录发送失败，下次重试。
func (s *Store) MarkOutboxFailed(id int64, msg string) error {
	_, err := s.db.Exec(`UPDATE qq_outbox SET attempts = attempts + 1, last_error = ? WHERE id = ?`,
		msg, id)
	return err
}
