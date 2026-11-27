// Package qqapi 是 QQ 官方机器人 REST 接口的最小实现。
//
// 为什么不用 botgo 的发送接口：
//  1. botgo 的 RichMediaMessage 只支持 url，没有官方文档里的 file_data（本地文件 base64，≤5MB）；
//  2. botgo 的 dto.MediaInfo.FileInfo 是 []byte，官方字段是字符串，序列化会对不上。
//
// 所以 WS 连接继续用 botgo，REST 发送/上传用这里，token 复用 botgo 的 TokenSource。
package qqapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/oauth2"
)

const (
	DefaultBaseURL = "https://api.bot.qq.com"
	// MaxInlineUpload 官方 file_data 直传上限 5MB，超过要走分片上传。
	MaxInlineUpload = 5 * 1024 * 1024
)

// APIError 是 QQ 接口返回的非 2xx 错误。
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("qq api: HTTP %d: %s", e.Status, e.Body)
}

// Client 调用 QQ 开放平台 OpenAPI。
type Client struct {
	AppID   string
	BaseURL string
	HTTP    *http.Client
	Tokens  oauth2.TokenSource
}

// NewClient 用 appid/secret 构造客户端；token 由 botgo 的 TokenSource 负责缓存与刷新。
func NewClient(appID string, tokens oauth2.TokenSource) *Client {
	return &Client{
		AppID:   appID,
		BaseURL: DefaultBaseURL,
		HTTP:    &http.Client{Timeout: 30 * time.Second},
		Tokens:  tokens,
	}
}

// Message 是发消息接口的响应。
type Message struct {
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
}

// UploadResult 是上传富媒体接口的响应。
type UploadResult struct {
	FileUUID string `json:"file_uuid"`
	FileInfo string `json:"file_info"`
	TTL      int    `json:"ttl"`
}

func (c *Client) token(ctx context.Context) (string, error) {
	if c.Tokens == nil {
		return "", errors.New("qqapi: 缺少 TokenSource")
	}
	tok, err := c.Tokens.Token()
	if err != nil {
		return "", fmt.Errorf("qqapi: 获取 access_token 失败: %w", err)
	}
	return tok.AccessToken, nil
}

func (c *Client) do(ctx context.Context, method, path string, payload any, out any) error {
	var reader io.Reader
	if payload != nil {
		body, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("qqapi: 编码请求失败: %w", err)
		}
		reader = bytes.NewReader(body)
	}
	token, err := c.token(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return fmt.Errorf("qqapi: 构造请求失败: %w", err)
	}
	req.Header.Set("Authorization", "QQBot "+token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("qqapi: 请求 %s 失败: %w", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("qqapi: 读取响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{Status: resp.StatusCode, Body: string(raw)}
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("qqapi: 解析响应失败: %w", err)
	}
	return nil
}

type textPayload struct {
	Content string `json:"content"`
	MsgType int    `json:"msg_type"`
	MsgID   string `json:"msg_id,omitempty"`
	MsgSeq  int    `json:"msg_seq,omitempty"`
}

// GatewayURL 获取 WebSocket 网关地址。
func (c *Client) GatewayURL(ctx context.Context) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	if err := c.do(ctx, http.MethodGet, "/gateway/bot", nil, &out); err != nil {
		return "", err
	}
	if out.URL == "" {
		return "", errors.New("qqapi: 网关地址为空")
	}
	return out.URL, nil
}

// SendGroupText 发群消息；msgID 非空时为被动回复，seq 是同一 msgID 下的去重序号。
func (c *Client) SendGroupText(ctx context.Context, groupOpenID, content, msgID string, seq int) (*Message, error) {
	return c.sendText(ctx, "/v2/groups/"+url.PathEscape(groupOpenID)+"/messages", content, msgID, seq)
}

// SendC2CText 发单聊消息。
func (c *Client) SendC2CText(ctx context.Context, userOpenID, content, msgID string, seq int) (*Message, error) {
	return c.sendText(ctx, "/v2/users/"+url.PathEscape(userOpenID)+"/messages", content, msgID, seq)
}

func (c *Client) sendText(ctx context.Context, path, content, msgID string, seq int) (*Message, error) {
	out := &Message{}
	payload := textPayload{Content: content, MsgType: 0, MsgID: msgID, MsgSeq: seq}
	if err := c.do(ctx, http.MethodPost, path, payload, out); err != nil {
		return nil, err
	}
	return out, nil
}

type uploadPayload struct {
	FileType   int    `json:"file_type"`
	FileData   string `json:"file_data"`
	FileName   string `json:"file_name"`
	SrvSendMsg bool   `json:"srv_send_msg"`
}

// UploadGroupFile 用 file_data（base64）把本地文件传到群，返回 file_info 供发消息复用。
// fileType：1 图片，2 视频，3 语音，4 文件。
func (c *Client) UploadGroupFile(
	ctx context.Context, groupOpenID, filename string, data []byte, fileType int,
) (*UploadResult, error) {
	if filename == "" {
		return nil, errors.New("qqapi: 文件名为空")
	}
	if len(data) == 0 {
		return nil, errors.New("qqapi: 文件为空")
	}
	if len(data) > MaxInlineUpload {
		return nil, fmt.Errorf("qqapi: 文件 %d 字节，超过直传上限 %d", len(data), MaxInlineUpload)
	}
	payload := uploadPayload{
		FileType:   fileType,
		FileData:   base64.StdEncoding.EncodeToString(data),
		FileName:   filename,
		SrvSendMsg: false,
	}
	out := &UploadResult{}
	path := "/v2/groups/" + url.PathEscape(groupOpenID) + "/files"
	if err := c.do(ctx, http.MethodPost, path, payload, out); err != nil {
		return nil, err
	}
	if out.FileInfo == "" {
		return nil, errors.New("qqapi: 上传成功但缺少 file_info")
	}
	return out, nil
}

type mediaPayload struct {
	MsgType int       `json:"msg_type"`
	Media   mediaInfo `json:"media"`
	MsgID   string    `json:"msg_id,omitempty"`
	MsgSeq  int       `json:"msg_seq,omitempty"`
}

type mediaInfo struct {
	FileInfo string `json:"file_info"`
}

// SendGroupMedia 用上传得到的 file_info 发富媒体消息（msg_type=7）。
func (c *Client) SendGroupMedia(
	ctx context.Context, groupOpenID, fileInfo, msgID string, seq int,
) (*Message, error) {
	if fileInfo == "" {
		return nil, errors.New("qqapi: file_info 为空")
	}
	payload := mediaPayload{
		MsgType: 7,
		Media:   mediaInfo{FileInfo: fileInfo},
		MsgID:   msgID,
		MsgSeq:  seq,
	}
	out := &Message{}
	path := "/v2/groups/" + url.PathEscape(groupOpenID) + "/messages"
	if err := c.do(ctx, http.MethodPost, path, payload, out); err != nil {
		return nil, err
	}
	return out, nil
}

// SendGroupFile = 上传 + 发送，一步到位。
func (c *Client) SendGroupFile(
	ctx context.Context, groupOpenID, filename string, data []byte, msgID string, seq int,
) (*Message, error) {
	fileType := 4
	uploaded, err := c.UploadGroupFile(ctx, groupOpenID, filename, data, fileType)
	if err != nil {
		return nil, err
	}
	return c.SendGroupMedia(ctx, groupOpenID, uploaded.FileInfo, msgID, seq)
}
