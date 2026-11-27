// Command botcheck 验证 botgo 对本项目所需能力（QQ 群 / C2C）的支持情况。
//
// 默认离线运行：只打印能力矩阵和项目内的替代方案，不联网。
// 带 --live 时用 QQ_APP_ID / QQ_APP_SECRET 真实换取 access_token（不发消息）。
// 带 --group + --text / --upload 时做真实的发消息/传文件验证。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/tencent-connect/botgo"
	"github.com/tencent-connect/botgo/dto"
	"github.com/tencent-connect/botgo/openapi"
	"github.com/tencent-connect/botgo/token"

	"workorder/internal/qqapi"
	"workorder/internal/qqlog"
	"workorder/internal/qqws"
)

func main() {
	live := flag.Bool("live", false, "真实换取 access_token（验证 AppID/Secret，不发消息）")
	wsCheck := flag.Bool("ws", false, "连接 WebSocket 并等待 READY（验证 intents 权限）")
	discover := flag.Bool("discover", false, "持续监听群事件，打印 group_openid（把机器人拉群/在群里@它）")
	seconds := flag.Int("seconds", 120, "discover 监听时长（秒）")
	group := flag.String("group", "", "测试群 group_openid")
	msgID := flag.String("msg-id", "", "被动回复的消息 id（留空=主动消息，需要额度）")
	seq := flag.Int("seq", 1, "msg_seq，同一 msg_id 下递增去重")
	text := flag.String("text", "", "要发送的文本")
	upload := flag.String("upload", "", "要上传的本地文件")
	fileType := flag.Int("file-type", 4, "1图片 2视频 3语音 4文件")
	flag.Parse()

	botgo.SetLogger(qqlog.New(nil))
	capabilityReport()

	if !*live && !*wsCheck && !*discover && *text == "" && *upload == "" {
		return
	}
	var err error
	switch {
	case *discover:
		err = runDiscover(*seconds)
	case *wsCheck:
		err = runWS()
	default:
		err = runLive(*group, *msgID, *text, *upload, *fileType, *seq)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "❌", err)
		os.Exit(1)
	}
}

func runWS() error {
	appID := os.Getenv("QQ_APP_ID")
	secret := os.Getenv("QQ_APP_SECRET")
	if appID == "" || secret == "" {
		return errors.New("缺少 QQ_APP_ID / QQ_APP_SECRET（先 source .env）")
	}
	ts := token.NewQQBotTokenSource(&token.QQBotCredentials{AppID: appID, AppSecret: secret})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	tok, err := ts.Token()
	if err != nil {
		return fmt.Errorf("换取 access_token 失败：%w", err)
	}
	client := qqapi.NewClient(appID, ts)
	gateway, err := client.GatewayURL(ctx)
	if err != nil {
		return fmt.Errorf("获取 WS 网关失败：%w", err)
	}
	fmt.Printf("网关：%s\n", gateway)
	ready, err := qqws.Probe(ctx, gateway, tok.AccessToken, int(dto.IntentGroupMessages))
	if err != nil {
		return fmt.Errorf("WS 鉴权失败：%w", err)
	}
	fmt.Printf("✅ WebSocket READY：bot=%s session=%s shard=%v\n",
		ready.Username, mask(ready.SessionID), ready.Shard)
	return nil
}

func capabilityReport() {
	fmt.Println("botgo 能力矩阵（针对本项目：QQ 群 / C2C）")
	fmt.Println(strings.Repeat("-", 72))

	groupIntent := "✗"
	if dto.IntentGroupMessages == 1<<25 {
		groupIntent = "✓"
	}
	rows := [][2]string{
		{"WebSocket 群@消息事件", groupIntent + "  dto.IntentGroupMessages = 1<<25"},
		{"群消息文本发送", "✓  OpenAPI.PostGroupMessage"},
		{"C2C 文本发送", "✓  OpenAPI.PostC2CMessage"},
		{"群文件 URL 上传", "✓  dto.RichMediaMessage{URL}"},
		{"本地文件 base64 上传", "✗  botgo 无 file_data → internal/qqapi 已实现"},
		{"富媒体消息发送", "✗  botgo MediaInfo.FileInfo 是 []byte，官方是 string → qqapi 已实现"},
		{"群事件字段解析", "✗  WSGroupATMessageData = 频道 Message，缺 group_openid/member_openid → 自行解析 raw payload"},
	}
	for _, row := range rows {
		fmt.Printf("  %-24s %s\n", row[0], row[1])
	}

	// 编译期断言：这些 API 确实存在（不存在则本文件编译失败）。
	var api openapi.OpenAPI
	_ = func() {
		if api == nil {
			return
		}
		_, _ = api.PostGroupMessage(context.Background(), "g", dto.MessageToCreate{})
		_, _ = api.PostC2CMessage(context.Background(), "u", dto.MessageToCreate{})
	}
	_ = dto.WSGroupATMessageData{}
	_ = dto.WSC2CMessageData{}
	_ = dto.EventGroupAtMessageCreate
	_ = dto.RichMediaMessage{URL: "", SrvSendMsg: false}
	_ = botgo.NewOpenAPI

	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/tencent-connect/botgo" {
				fmt.Printf("\nbotgo 版本：%s\n", dep.Version)
			}
		}
	}

	fmt.Println("\n结论：WS 用 botgo，REST 发送/上传用 internal/qqapi（token 复用 botgo 的 TokenSource）。")
}

func runLive(group, msgID, text, upload string, fileType, seq int) error {
	appID := os.Getenv("QQ_APP_ID")
	secret := os.Getenv("QQ_APP_SECRET")
	if appID == "" || secret == "" {
		return errors.New("缺少 QQ_APP_ID / QQ_APP_SECRET（可从 .env 导出后再跑）")
	}
	if (text != "" || upload != "") && group == "" {
		return errors.New("发送/上传需要 --group <group_openid>")
	}

	ts := token.NewQQBotTokenSource(&token.QQBotCredentials{AppID: appID, AppSecret: secret})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tok, err := ts.Token()
	if err != nil {
		return fmt.Errorf("换取 access_token 失败：%w", err)
	}
	fmt.Printf("\n✅ access_token 获取成功：%s  过期：%s\n", mask(tok.AccessToken), tok.Expiry.Format("2006-01-02 15:04:05"))

	client := qqapi.NewClient(appID, ts)

	if upload != "" {
		data, err := os.ReadFile(upload)
		if err != nil {
			return fmt.Errorf("读取文件失败：%w", err)
		}
		result, err := client.UploadGroupFile(ctx, group, filepath.Base(upload), data, fileType)
		if err != nil {
			return fmt.Errorf("上传文件失败：%w", err)
		}
		fmt.Printf("✅ 上传成功：file_info=%s ttl=%ds size=%dB\n", mask(result.FileInfo), result.TTL, len(data))
	}

	if text != "" {
		if msgID == "" {
			fmt.Println("⚠️  未传 --msg-id，将发主动消息（受频控，且群主需允许主动发言）")
		}
		msg, err := client.SendGroupText(ctx, group, text, msgID, seq)
		if err != nil {
			return fmt.Errorf("发送文本失败：%w", err)
		}
		fmt.Printf("✅ 消息已发送：id=%s\n", msg.ID)
	}
	return nil
}

func mask(secret string) string {
	if len(secret) <= 10 {
		return "***"
	}
	return secret[:6] + "…" + secret[len(secret)-4:]
}

// runDiscover 持续监听群事件，帮助拿到 group_openid / member_openid。
func runDiscover(seconds int) error {
	appID := os.Getenv("QQ_APP_ID")
	secret := os.Getenv("QQ_APP_SECRET")
	if appID == "" || secret == "" {
		return errors.New("缺少 QQ_APP_ID / QQ_APP_SECRET（先 source .env）")
	}
	ts := token.NewQQBotTokenSource(&token.QQBotCredentials{AppID: appID, AppSecret: secret})
	baseCtx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds)*time.Second)
	defer cancel()
	tok, err := ts.Token()
	if err != nil {
		return fmt.Errorf("换取 access_token 失败：%w", err)
	}
	client := qqapi.NewClient(appID, ts)
	gateway, err := client.GatewayURL(baseCtx)
	if err != nil {
		return fmt.Errorf("获取 WS 网关失败：%w", err)
	}
	fmt.Printf("🎧 监听 %d 秒：现在把「小舞」拉进群，或在群里 @它 说一句话\n", seconds)
	fmt.Printf("   网关：%s\n", gateway)

	err = qqws.Listen(baseCtx, gateway, tok.AccessToken, int(dto.IntentGroupMessages), nil,
		func(ev qqws.Event) {
			switch ev.Type {
			case "GROUP_ADD_ROBOT":
				var data struct {
					GroupOpenID    string `json:"group_openid"`
					OpMemberOpenID string `json:"op_member_openid"`
				}
				_ = json.Unmarshal(ev.Data, &data)
				fmt.Println("\n✅ 机器人已加入群")
				fmt.Printf("   group_openid = %s\n", data.GroupOpenID)
				fmt.Printf("   操作人 openid = %s\n", data.OpMemberOpenID)
				fmt.Printf("   写入 .env：WORKORDER_STAFF_GROUP=%s\n", data.GroupOpenID)
				if data.OpMemberOpenID != "" {
					fmt.Printf("   可填：WORKORDER_STAFF_OPENIDS=%s\n", data.OpMemberOpenID)
				}
			case "C2C_MESSAGE_CREATE":
				var data struct {
					Content string `json:"content"`
					Author  struct {
						UserOpenID string `json:"user_openid"`
						ID         string `json:"id"`
						Username   string `json:"username"`
					} `json:"author"`
				}
				_ = json.Unmarshal(ev.Data, &data)
				openid := data.Author.UserOpenID
				if openid == "" {
					openid = data.Author.ID
				}
				fmt.Println("\n✅ 捕获私聊消息（C2C）")
				fmt.Printf("   user_openid = %s（%s）\n", openid, data.Author.Username)
				fmt.Printf("   内容：%s\n", clipText(data.Content, 80))
				fmt.Printf("   可填：WORKORDER_STAFF_OPENIDS=%s\n", openid)
			case "GROUP_MSG_RECEIVE":
				var data struct {
					GroupOpenID    string `json:"group_openid"`
					OpMemberOpenID string `json:"op_member_openid"`
				}
				_ = json.Unmarshal(ev.Data, &data)
				fmt.Println("\n✅ 群主已开启「接收群消息」")
				fmt.Printf("   group_openid = %s\n", data.GroupOpenID)
				fmt.Printf("   操作人 openid = %s\n", data.OpMemberOpenID)
			case "GROUP_MSG_REJECT":
				var data struct {
					GroupOpenID string `json:"group_openid"`
				}
				_ = json.Unmarshal(ev.Data, &data)
				fmt.Printf("\n⚠️ 群主关闭了「接收群消息」：%s\n", data.GroupOpenID)
			case "GROUP_AT_MESSAGE_CREATE":
				var data struct {
					GroupOpenID string `json:"group_openid"`
					Content     string `json:"content"`
					Author      struct {
						MemberOpenID   string `json:"member_openid"`
						MemberNickname string `json:"member_nickname"`
					} `json:"author"`
				}
				_ = json.Unmarshal(ev.Data, &data)
				fmt.Println("\n✅ 捕获群消息")
				fmt.Printf("   group_openid = %s\n", data.GroupOpenID)
				fmt.Printf("   发送者 openid = %s（%s）\n", data.Author.MemberOpenID, data.Author.MemberNickname)
				fmt.Printf("   内容：%s\n", clipText(data.Content, 80))
				fmt.Printf("   写入 .env：WORKORDER_STAFF_GROUP=%s\n", data.GroupOpenID)
			case "GROUP_DEL_ROBOT":
				var data struct {
					GroupOpenID string `json:"group_openid"`
				}
				_ = json.Unmarshal(ev.Data, &data)
				fmt.Printf("\n⚠️ 机器人被移出群 %s\n", data.GroupOpenID)
			default:
				fmt.Printf("\n事件 %s：%s\n", ev.Type, clipText(string(ev.Data), 500))
			}
		})
	if err != nil {
		return err
	}
	fmt.Println("\n监听结束（超时或手动停止）。把上面打印的 group_openid 填进 .env。")
	return nil
}

func clipText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
