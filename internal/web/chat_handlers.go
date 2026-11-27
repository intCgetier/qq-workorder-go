package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"workorder/internal/ai"
	"workorder/internal/store"
)

type supportData struct {
	baseData
	ConvToken string
	Status    string
	LastID    int64
}

type chatMessageJSON struct {
	ID         int64  `json:"id"`
	Role       string `json:"role"`
	Content    string `json:"content"`
	Author     string `json:"author"`
	Attachment string `json:"attachment"`
	CreatedAt  string `json:"created_at"`
}

type pollResponse struct {
	Status   string            `json:"status"`
	Messages []chatMessageJSON `json:"messages"`
	LastID   int64             `json:"last_id"`
}

func (s *Server) handleSupport(w http.ResponseWriter, r *http.Request) {
	visitorHash := s.visitorHash(r)
	if visitorHash == "" {
		s.ensureSession(w, r)
		visitorHash = s.visitorHash(r)
	}
	visitorID, err := s.store.EnsureVisitor(visitorHash)
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "客服系统暂时不可用，请稍后再试。")
		return
	}
	conv, err := s.store.ConversationForVisitor(visitorID)
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "客服系统暂时不可用，请稍后再试。")
		return
	}
	s.render(w, "support", http.StatusOK, supportData{
		baseData:  s.base(w, r, "support"),
		ConvToken: conv.Token,
		Status:    conv.Status,
	})
}

func (s *Server) handleChatSend(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token       string `json:"token"`
		Content     string `json:"content"`
		ClientMsgID string `json:"client_msg_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不对"})
		return
	}
	conv, ok := s.ownedConversation(r, body.Token)
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "会话已失效"})
		return
	}
	content := strings.TrimSpace(body.Content)
	if content == "" || len([]rune(content)) > 2000 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "消息为空或太长"})
		return
	}
	if !s.limiter.allow("chat:"+s.clientIP(r), 20, time.Minute) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "发得太快了，请稍等"})
		return
	}
	if body.ClientMsgID == "" {
		body.ClientMsgID = randomB64(12)
	}
	id, err := s.store.AddMessage(conv.ID, "visitor", content, 0, "", body.ClientMsgID, "")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "发送失败"})
		return
	}
	s.dispatchAfterVisitorMessage(conv)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": conv.Status})
}

// dispatchAfterVisitorMessage 根据会话状态决定 AI 回复还是转给商家。
func (s *Server) dispatchAfterVisitorMessage(conv *store.Conversation) {
	switch conv.Status {
	case "ai":
		if conv.AIEnabled && s.ai != nil {
			go s.replyAsync(conv.ID)
		}
	case "waiting", "assigned":
		_ = s.store.OutboxAdd("visitor_msg", conv.ID, map[string]any{
			"at": s.store.Now(),
		})
	}
}

func (s *Server) replyAsync(convID int64) {
	select {
	case s.chatSem <- struct{}{}:
		defer func() { <-s.chatSem }()
	default:
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.AITimeout)
	defer cancel()
	messages, err := s.store.MessagesSince(convID, 0, 50)
	if err != nil {
		return
	}
	history := make([]ai.Message, 0, len(messages))
	for _, message := range messages {
		if message.Role == "visitor" || message.Role == "staff" {
			history = append(history, ai.Message{Role: message.Role, Content: message.Content})
		}
	}
	result := s.ai.Reply(ctx, history)
	conv, err := s.store.ConversationByID(convID)
	if err != nil || conv.Status != "ai" {
		return
	}
	meta, _ := json.Marshal(map[string]string{"source": result.Source})
	if _, err := s.store.AddMessage(convID, "ai", result.Text, 0, "", "", string(meta)); err != nil {
		s.logger.Printf("写入 AI 回复失败: %v", err)
		return
	}
	if result.Handoff {
		_, _ = s.store.RequestHandoff(convID, "ai")
	}
}

func (s *Server) handleChatPoll(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	conv, ok := s.ownedConversation(r, token)
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "会话已失效"})
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	messages, err := s.store.MessagesSince(conv.ID, since, 100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "读取失败"})
		return
	}
	out := pollResponse{Status: conv.Status, Messages: make([]chatMessageJSON, 0, len(messages))}
	for _, message := range messages {
		out.Messages = append(out.Messages, chatMessageJSON{
			ID:         message.ID,
			Role:       message.Role,
			Content:    message.Content,
			Author:     message.AuthorLabel,
			Attachment: message.AttachmentName,
			CreatedAt:  message.CreatedAt,
		})
		if message.ID > out.LastID {
			out.LastID = message.ID
		}
	}
	if out.LastID == 0 {
		out.LastID = since
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleChatHandoff(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token  string `json:"token"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不对"})
		return
	}
	conv, ok := s.ownedConversation(r, body.Token)
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "会话已失效"})
		return
	}
	changed, err := s.store.RequestHandoff(conv.ID, body.Reason)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "转人工失败"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "waiting", "changed": changed})
}

func (s *Server) handleChatUpload(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(s.cfg.MaxUploadBytes() + (1 << 20)); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "文件太大或格式不对"})
		return
	}
	conv, ok := s.ownedConversation(r, r.FormValue("token"))
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "会话已失效"})
		return
	}
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "没有文件"})
		return
	}
	if !s.limiter.allow("upload:"+s.clientIP(r), 10, time.Minute) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "上传太频繁"})
		return
	}
	dir := filepath.Join(s.cfg.DataDir, "chat", strconv.FormatInt(conv.ID, 10))
	saved, err := s.saveFile(dir, files[0].Filename, files[0].Header.Get("Content-Type"),
		files[0].Size, func() (io.ReadCloser, error) { return files[0].Open() })
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	attachmentID, err := s.store.ChatAttachment(conv.ID, saved.Filename, saved.ContentType,
		saved.Path, saved.SHA256, saved.Size, "web")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存附件失败"})
		return
	}
	content := "发送了文件：" + saved.Filename
	id, err := s.store.AddMessage(conv.ID, "visitor", content, attachmentID, "", randomB64(12), "")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存消息失败"})
		return
	}
	s.dispatchAfterVisitorMessage(conv)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "filename": saved.Filename})
}

func (s *Server) ownedConversation(r *http.Request, token string) (*store.Conversation, bool) {
	if token == "" || s.visitorHash(r) == "" {
		return nil, false
	}
	conv, err := s.store.ConversationByToken(token)
	if err != nil {
		return nil, false
	}
	visitorID, err := s.store.EnsureVisitor(s.visitorHash(r))
	if err != nil || conv.VisitorID != visitorID {
		return nil, false
	}
	return conv, true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
