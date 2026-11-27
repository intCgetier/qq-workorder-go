# qq-workorder-go

全 Go 版工单系统。已完成 **客户网站 + QQ 机器人**：

- 客户：宣传页 → 逛商品 / 在线下单 → 单号+手机号查进度 → 在线客服（AI 先答，可转人工）
- 员工：在 QQ 群里处理订单（待办/报价/收款/完成）和客服（接/看/回/结）
- 商家后台：`/admin` 登录后看总览、订单列表/详情，改报价、状态、收款、内部备注和审计记录
- 网站与机器人共用同一个 SQLite，靠 `qq_outbox` 传递「新订单 / 转人工 / 访客消息」

## 目录

```text
cmd/workorder-web/     网站入口（宣传页/下单/查询/客服）
cmd/workorder-bot/     QQ 机器人入口（订单指令 + 客服指令 + outbox 消费）
cmd/botcheck/          botgo 能力验证（WS + REST）
internal/config/       环境变量配置
internal/sitecfg/      宣传内容（data/site.json）
internal/store/        SQLite：订单/附件/会话/消息/QQ 通知队列
internal/ai/           客服应答：规则 + 知识库 + OpenAI 兼容模型
internal/web/          路由、模板、静态资源、客服 API
internal/bot/          事件解析、指令路由、outbox 消费、WS 启动
internal/qqapi/        QQ OpenAPI 最小客户端（文本/文件/富媒体）
```

## 快速开始

```bash
cd qq-workorder-go
go test ./...                      # 离线测试（SQLite + httptest，不联网）

cp .env.example .env               # 按需修改
set -a; . ./.env; set +a
go run ./cmd/workorder-web --check # 自检（数据目录/站点/KB/AI 状态）
go run ./cmd/workorder-web         # 默认 http://127.0.0.1:8080
go run ./cmd/workorder-bot         # 另开一个进程跑机器人
```

打开：

- `/` 宣传首页（内容来自 `data/site.json`，缺字段自动用默认值）
- `/order` 在线下单（客户不填金额；附件 ≤5 个、单文件 ≤20MB）
- `/order/success` 单号 + 提示保存
- `/track` 单号 + 手机号查进度（会话 Cookie 30 天）
- `/o/{token}` 订单详情（待报价 / 已报价 / 已收 / 待付 / 附件）
- `/support` 在线客服（AI 先答，可转人工；回复写入 `qq_outbox` 等机器人消费）
- `/admin` 商家后台（需 `WORKORDER_ADMIN_PASSWORD`；未设置则关闭）
- `/healthz` 健康检查

## 网站视觉与移动端

- 浅蓝 / 白 / 淡紫的「猫娘」风：立绘在 `data/site/avatar-silver.jpg`（店主提供的猫娘图，仅用于悬浮客服头像），只用于右下角悬浮客服入口；换图覆盖这个文件即可。
- Hero 是装饰拼贴：`data/site/deco-blue.jpg`、`deco-white.jpg`、`deco-brown.jpg` 只做背景层（`pointer-events:none`，不挡文字/按钮/底栏）；悬浮客服头像用 `avatar-silver.jpg`。换图直接覆盖同名文件。
- 服务货架：`data/site.json` 的 `products`（`slug/name/desc/price/emoji/tone/tag`，可放手写笔记/课程笔记/图文印刷/代码/CAD/系统重装）；点服务会带着 `?product=slug` 进入下单页并自动预填品名。
- `/products` 商品页；首页热门服务；下单页支持多行明细、参考文件、粘性提交按钮。
- 移动端：底部 4 个 Tab（首页/商品/查单/客服），下滚自动收起、上滚出现；`theme-color` / `safe-area` / PWA manifest（180/192/512 图标）；点击无高亮、`hover` 只在鼠标设备生效。
- 高级但克制的组件：顶部滚动进度、手机端横向吸附商品卡 + 圆点、滚动入场动画、复制单号 Toast、客服输入中的三点动画、悬浮猫娘客服入口（9 秒后收起气泡，悬停再出现）。
- 桌面端自动变成两栏 Hero + 3 列商品，底部栏仍居中悬浮。

改文案：`cp site.example.json data/site.json`，改 `name/tagline/phone/wechat/products/faq`。改装饰图：覆盖 `data/site/deco-blue.jpg` / `deco-white.jpg` / `deco-brown.jpg`（建议 4:7 竖图，页面按比例裁切）；悬浮客服头像覆盖 `data/site/avatar-silver.jpg`。

## 配置（`.env`）

| 变量 | 默认 | 说明 |
|---|---|---|
| `WORKORDER_HOST` / `WORKORDER_PORT` | `127.0.0.1` / `8080` | 监听地址；公网请走反代 |
| `WORKORDER_BASE_URL` | `http://127.0.0.1:8080` | 生成链接、判断 Secure Cookie |
| `WORKORDER_DATA_DIR` | `./data` | SQLite、附件、聊天文件 |
| `WORKORDER_SITE_JSON` | `data/site.json` | 宣传内容 |
| `WORKORDER_TZ` | `Asia/Shanghai` | 时区 |
| `WORKORDER_MAX_UPLOAD_MB` / `MAX_FILES` | `20` / `5` | 上传限制 |
| `WORKORDER_TRACK_SALT` | 自动生成 | 查询/会话 Cookie 签名盐（多实例需一致） |
| `WORKORDER_AI_BASE_URL` / `MODEL` / `API_KEY` | 空 | OpenAI 兼容接口；空则只用规则 + 知识库 |
| `WORKORDER_AI_TIMEOUT_SEC` | `20` | 模型超时，失败自动退回规则 |
| `WORKORDER_TRUST_PROXY` | `false` | 反代后取 `X-Forwarded-For` |
| `WORKORDER_ADMIN_PASSWORD` | 空 | 后台 `/admin` 密码；空 = 关闭后台 |
| `WORKORDER_ADMIN_SESSION_HOURS` | `12` | 后台登录有效期（1–72 小时） |

宣传内容：复制 `site.example.json` 到 `data/site.json` 修改；案例图放 `data/site/`，页面用 `/media/文件名` 引用。

知识库：`data/kb/*.md`，按 `##` 标题切块，AI 用中文 2-gram 重叠检索。

## 订单号

订单号格式：`编号-日期-随机值`，例如 `0001-20261126-7K3Q`。编号按天从 0001 递增；机器人支持完整单号、编号 `0001` 或 `编号-日期`。

## QQ 机器人指令（员工群）

```text
待办                      未完成（按交期，标逾期）
列表 [N]                  最近订单，默认 10
详情 <单号>               单号可只写编号 0001 或「编号-日期」
报价 <单号> <金额>        客户刷新查询页即可看到
收款 <单号> <金额> [方式]
完成 <单号>

客服                      等待接入 / 我接入的会话
接 <会话号>               认领会话
看 <会话号>               最近 8 条消息
回 <会话号> 内容           回复访客（网站轮询 2 秒内可见）
结 <会话号>               结束会话
AI <会话号>               交还智能助手
```

权限：只有 `WORKORDER_STAFF_OPENIDS` 里的员工、或群主/管理员可用；机器人只响应
`WORKORDER_STAFF_GROUP` 这一个群，其他群消息直接忽略。

## 端到端链路

```text
客户网站下单 ──► orders + qq_outbox(new_order) ──► 机器人发到员工群
员工「报价 0001 1200」 ──► orders.total/quoted_at ──► 客户查询页显示已报价
客户网站发消息 ──► messages(visitor) + qq_outbox(handoff/visitor_msg) ──► 员工群
员工「回 12 内容」 ──► messages(staff) ──► 网站轮询显示
```

outbox 用主动消息发到员工群，需要群主开启「机器人主动在群聊内发言」；失败会重试 5 次后放弃并记录日志。

## 客服链路

```text
访客发消息 → 规则/AI 回复
   ├─ 命中 人工/投诉/退款 → 会话 waiting + qq_outbox(handoff)
   └─ 客户点「转人工」    → 同上
QQ 机器人（待接）消费 qq_outbox → 员工群
员工回复 → 写入 messages(role=staff) → 网站轮询 2s 显示
```

数据库表：`orders / order_items / payments / attachments / audit_log /
visitors / conversations / messages / qq_outbox`。

## 安全

- 访客 Cookie（HttpOnly/SameSite=Lax）+ CSRF 双提交；下单 5 次/小时/IP，聊天 20 条/分钟。
- 查询需「单号 + 手机号」，失败 10 次/10 分钟/IP；订单详情靠签名 track Cookie。
- 上传白名单 + 大小限制 + SHA256 去重 + 随机前缀文件名；附件下载校验归属与路径。
- 输出全转义；SQL 全参数化；CSP/nosniff/frame-ancestors/no-referrer。

## 验证

```bash
go build ./...
go vet ./...
go test ./...     # store / ai / web / qqapi，全部离线
```

## 下一步

1. 用真实 AppID/Secret 跑 `cmd/botcheck --live`，再在员工群验证一遍指令。
2. 网站内容替换成真实文案/案例图；配置 AI 模型与知识库。
3. 部署：Caddy/Nginx 反代 + HTTPS，`workorder-web` 与 `workorder-bot` 两个进程共库。

## 公网部署（不要把 Mac 暴露到公网）

不要把本机 `127.0.0.1:8080` 做端口转发、frp、ngrok 或 Cloudflare Tunnel 直接暴露；一旦 Web 服务有漏洞，受影响的是你的 Mac。

推荐：**独立云服务器 + Docker + Caddy**，Mac 只开发。完整步骤、防火墙、QQ IP 白名单、备份和安全清单见 [`deploy/README.md`](deploy/README.md)。

```bash
# 服务器上
cp deploy/.env.server.example deploy/.env
chmod 600 deploy/.env
sudo chown -R 65532:65532 data
docker compose -f deploy/docker-compose.yml up -d --build
```

- 只 publish Caddy 的 80/443；web 的 8080 在内部网络；
- distroless、非 root、只读根文件系统、`cap_drop: ALL`、`no-new-privileges`；
- Caddy 自动 HTTPS + HSTS；应用自带限流/上传限制；
- 本机 AI `127.0.0.1:8789` 在服务器不可达：留空用规则客服，或填公网 API；
- 上线前重置一次 QQ AppSecret，并把服务器公网 IP 加到机器人 IP 白名单。
