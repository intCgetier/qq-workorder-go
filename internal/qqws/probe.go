// Package qqws 是极简的 QQ 官方 WebSocket 探针：只做 hello/identify/READY，
// 用来验证凭证、网关和 intents 权限（不参与生产消息循环）。
package qqws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Ready 是鉴权成功后的信息。
type Ready struct {
	SessionID string
	Username  string
	Shard     []int
}

type helloPayload struct {
	Op int `json:"op"`
	D  struct {
		HeartbeatInterval int64 `json:"heartbeat_interval"`
	} `json:"d"`
}

type dispatchPayload struct {
	Op int             `json:"op"`
	T  string          `json:"t"`
	S  int             `json:"s"`
	D  json.RawMessage `json:"d"`
}

// Probe 连接网关，发 identify，等待 READY；超时 25 秒。
func Probe(ctx context.Context, gatewayURL, accessToken string, intents int) (*Ready, error) {
	if gatewayURL == "" {
		return nil, fmt.Errorf("网关地址为空")
	}
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	conn, _, err := dialer.DialContext(ctx, gatewayURL, nil)
	if err != nil {
		return nil, fmt.Errorf("连接网关失败: %w", err)
	}
	defer conn.Close()

	deadline := time.Now().Add(25 * time.Second)
	_ = conn.SetReadDeadline(deadline)

	var hello helloPayload
	if err := conn.ReadJSON(&hello); err != nil {
		return nil, fmt.Errorf("读取 Hello 失败: %w", err)
	}
	if hello.Op != 10 {
		return nil, fmt.Errorf("网关没有下发 Hello：op=%d", hello.Op)
	}

	identify := map[string]any{
		"op": 2,
		"d": map[string]any{
			"token":      "QQBot " + accessToken,
			"intents":    intents,
			"shard":      []int{0, 1},
			"properties": map[string]string{},
		},
	}
	if err := conn.WriteJSON(identify); err != nil {
		return nil, fmt.Errorf("发送 identify 失败: %w", err)
	}

	for {
		var payload dispatchPayload
		if err := conn.ReadJSON(&payload); err != nil {
			return nil, fmt.Errorf("等待 READY 失败: %w", err)
		}
		switch payload.Op {
		case 0:
			if payload.T != "READY" {
				continue
			}
			var data struct {
				SessionID string `json:"session_id"`
				Shard     []int  `json:"shard"`
				User      struct {
					Username string `json:"username"`
				} `json:"user"`
			}
			if err := json.Unmarshal(payload.D, &data); err != nil {
				return nil, fmt.Errorf("解析 READY 失败: %w", err)
			}
			return &Ready{
				SessionID: data.SessionID,
				Username:  data.User.Username,
				Shard:     data.Shard,
			}, nil
		case 9:
			return nil, fmt.Errorf("invalid session：intents 无权限或 token 不对")
		}
	}
}

// Event 是网关下发的一条业务事件。
type Event struct {
	Type string
	Data json.RawMessage
}

// Listen 连接网关并持续分发事件，直到 ctx 结束或连接出错。
// 用于 --discover：捕获 GROUP_ADD_ROBOT / GROUP_AT_MESSAGE_CREATE 等事件里的 group_openid。
func Listen(ctx context.Context, gatewayURL, accessToken string, intents int,
	onReady func(), handler func(Event),
) error {
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	conn, _, err := dialer.DialContext(ctx, gatewayURL, nil)
	if err != nil {
		return fmt.Errorf("连接网关失败: %w", err)
	}
	defer conn.Close()
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	var hello helloPayload
	if err := conn.ReadJSON(&hello); err != nil {
		return fmt.Errorf("读取 Hello 失败: %w", err)
	}
	if hello.Op != 10 {
		return fmt.Errorf("网关没有下发 Hello：op=%d", hello.Op)
	}

	interval := time.Duration(hello.D.HeartbeatInterval) * time.Millisecond
	if interval <= 0 {
		interval = 40 * time.Second
	}

	identify := map[string]any{
		"op": 2,
		"d": map[string]any{
			"token":      "QQBot " + accessToken,
			"intents":    intents,
			"shard":      []int{0, 1},
			"properties": map[string]string{},
		},
	}
	if err := conn.WriteJSON(identify); err != nil {
		return fmt.Errorf("发送 identify 失败: %w", err)
	}

	var seq int64
	hbCtx, stopHB := context.WithCancel(ctx)
	defer stopHB()
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				_ = conn.WriteJSON(map[string]any{"op": 1, "d": atomic.LoadInt64(&seq)})
			}
		}
	}()

	readTimeout := interval*2 + 15*time.Second
	for {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("读取网关消息失败（可能已掉线）: %w", err)
		}
		var payload struct {
			Op int             `json:"op"`
			T  string          `json:"t"`
			S  int             `json:"s"`
			D  json.RawMessage `json:"d"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			continue
		}
		switch payload.Op {
		case 0:
			if payload.S > 0 {
				atomic.StoreInt64(&seq, int64(payload.S))
			}
			if payload.T == "READY" {
				if onReady != nil {
					onReady()
				}
				continue
			}
			if payload.T == "" || payload.T == "RESUMED" {
				continue
			}
			handler(Event{Type: payload.T, Data: payload.D})
		case 7:
			return errors.New("服务端要求重连")
		case 9:
			return errors.New("invalid session：intents 无权限或 token 不对")
		}
	}
}
