# 公网部署（不要把 Mac 暴露到公网）

目标：网站和 QQ 机器人在**独立云服务器**上跑；你的 Mac 只开发，不开端口、不做隧道、不做端口转发。即使服务器被扫/被打，影响的也只是那台服务器和数据备份，不会碰你的 Mac。


## 服务器已有公网入口（Nginx / 宝塔 / Caddy）

如果服务器 80/443 已经被现有反代占用，**不要**用 `docker-compose.yml` 里的 Caddy（会抢端口）。用：

```bash
cd /opt/qq-workorder-go
cp deploy/.env.server.example deploy/.env
chmod 600 deploy/.env
# DOMAIN=print.你的域名.com（已有域名加个子域名即可）
# 填 QQ_APP_ID/SECRET、员工群、员工 openid
sudo chown -R 65532:65532 data
docker compose -f deploy/docker-compose.hostproxy.yml up -d --build
curl -fsS http://127.0.0.1:8080/healthz
```

然后把现有反代指到 `http://127.0.0.1:8080`。

### Nginx

```nginx
server {
  listen 443 ssl http2;
  server_name print.你的域名.com;

  # 证书用现有面板 / certbot 管理
  client_max_body_size 120m;

  location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto https;
    proxy_read_timeout 75s;
  }
}
```

### Caddy（宿主机）

```caddyfile
print.你的域名.com {
  encode zstd gzip
  reverse_proxy 127.0.0.1:8080
}
```

### 宝塔 / 1Panel

新建站点 → 域名填 `print.你的域名.com` → 反向代理目标 `http://127.0.0.1:8080` → 开 SSL（Let's Encrypt）→ 保存。

### 注意

- 只发布 `127.0.0.1:8080`，公网通过现有 443 进来；不要额外开 8080 防火墙。
- `WORKORDER_TRUST_PROXY=true`，反代必须带 `X-Forwarded-For`（上面的配置已带）。
- 域名已有就加子域名，不用再买；没有就买一个（¥30–100/年），证书用免费 Let's Encrypt。

## 没有公网 IP：Cloudflare Tunnel（192 内网服务器推荐）

如果服务器只有 `192.168.x.x`、能出网、但没有公网 IP/端口映射：**域名 + Cloudflare（免费）= 公网 HTTPS**，不需要公网 IP、不需要改路由器、Mac 不参与。

1. 域名 NS 托管到 Cloudflare（域名在哪买都行）。
2. Cloudflare Zero Trust → Networks → Tunnels → Create tunnel，复制 `TUNNEL_TOKEN`。
3. Tunnel 的 Public Hostname：`你的域名` → `http://web:8080`。
4. 服务器：

```bash
cd /opt/qq-workorder-go
cp deploy/.env.server.example deploy/.env
chmod 600 deploy/.env
# 填 DOMAIN、TUNNEL_TOKEN、QQ_APP_ID/SECRET、员工群/员工
sudo chown -R 65532:65532 data
docker compose -f deploy/docker-compose.tunnel.yml up -d --build
curl -fsS https://你的域名/healthz
```

5. Cloudflare 开 **Always Use HTTPS**，可选 HSTS。

- `web` 只发布 `127.0.0.1:8080`，外网直连不到；`cloudflared` 只做出站。
- 快速测试可临时在宿主机跑 `cloudflared tunnel --url http://127.0.0.1:8080`，URL 每次变化，不要用于正式。

### 想用 Mac 上的反代 API？

当前 `workbuddy-manager` 绑定的是 `127.0.0.1:8789`，192 服务器访问不到。要共用必须：

```text
把 127.0.0.1:8789:7864 改成 192.168.10.96:8789:7864（或 0.0.0.0:8789）
macOS 防火墙只允许 192 服务器的 IP 访问 8789
服务器 .env: WORKORDER_AI_BASE_URL=http://192.168.10.96:8789/v1
```

但这会让公网服务器能访问 Mac 的这个端口：**服务器一旦被入侵，反代就暴露在它面前**。更稳的做法是把反代/模型服务放到服务器上，或换成公网 AI API；Mac 不进入公网链路。

## 1. 准备

- 一台 Ubuntu 24.04 云服务器（2C2G 起步，约 ¥30–60/月）
- 一个域名，A 记录指向服务器公网 IP
- QQ 开放平台：把服务器公网 IP 加到机器人 IP 白名单
- 服务器防火墙只开 22 / 80 / 443

```bash
sudo apt update && sudo apt install -y docker.io docker-compose-v2 sqlite3 ufw
sudo ufw allow 22/tcp
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw --force enable
```

## 2. 上传项目

```bash
# 本地执行
rsync -av --exclude .git --exclude data --exclude .env \
  ./qq-workorder-go/ user@SERVER:/opt/qq-workorder-go/
```

站点图片在 `data/site/`，单独传：

```bash
rsync -av ./qq-workorder-go/data/site/ user@SERVER:/opt/qq-workorder-go/data/site/
```

## 3. 配置

```bash
cd /opt/qq-workorder-go
cp deploy/.env.server.example deploy/.env
chmod 600 deploy/.env
$EDITOR deploy/.env       # DOMAIN / QQ_APP_ID / QQ_APP_SECRET / 员工群 / 员工 openid
```

- `WORKORDER_AI_BASE_URL` 留空 = 只用规则客服；要接 AI 就填公网 OpenAI 兼容地址（本机 `127.0.0.1:8789` 在服务器上不可用）。
- 数据目录必须给 distroless 的非 root 用户写权限：

```bash
sudo mkdir -p data
sudo chown -R 65532:65532 data
chmod 700 data
```

## 4. 启动

```bash
cd /opt/qq-workorder-go
docker compose -f deploy/docker-compose.yml up -d --build
docker compose -f deploy/docker-compose.yml ps
curl -fsS https://YOUR_DOMAIN/healthz
```

Caddy 会自动申请 HTTPS 证书。只暴露 Caddy 的 80/443；web 的 8080 没有 publish，外网访问不到。

## 5. 验证

1. 手机打开 `https://YOUR_DOMAIN`，下一单；
2. 群里 `@小栈 待办` 看到新单；
3. 下单成功页显示客服 QQ，复制后能加；
4. `docker compose logs -f bot` 看 WS READY。

## 6. 安全清单

| 项 | 做法 |
|---|---|
| Mac 隔离 | 不开端口、不做 Cloudflare Tunnel/ngrok、不做路由端口转发；公网只指向服务器 |
| 容器 | distroless、非 root、`read_only`、`cap_drop: ALL`、`no-new-privileges`、内部网络 |
| 入口 | 只有 Caddy 80/443；web 8080 不 publish；app 自身限流 + 上传限制 |
| 传输 | Caddy 自动 HTTPS + HSTS；`WORKORDER_BASE_URL=https://域名` 让 Cookie 带 Secure |
| SSH | 只开密钥登录，禁用密码；装 fail2ban；定期升级 |
| 密钥 | `deploy/.env` 600；AppSecret 曾在聊天里出现过，**上线前重置一次** |
| 备份 | `deploy/backup.sh` 加 cron，每天备份 SQLite + 附件，保留 7 天 |
| 抗刷 | 公开站天然可被刷单/刷 AI；需要时在 Cloudflare 开 WAF/Turnstile，或把 AI 留空 |
| 监控 | `docker compose logs`、磁盘、`/healthz`；异常先 `docker compose stop` |

## 7. 常用运维

```bash
cd /opt/qq-workorder-go
docker compose -f deploy/docker-compose.yml logs -f web
docker compose -f deploy/docker-compose.yml logs -f bot
docker compose -f deploy/docker-compose.yml restart web
docker compose -f deploy/docker-compose.yml down
```

更新：

```bash
rsync -av ... user@SERVER:/opt/qq-workorder-go/
sudo chown -R 65532:65532 data
docker compose -f deploy/docker-compose.yml up -d --build
```

备份 cron：

```cron
15 3 * * * /opt/qq-workorder-go/deploy/backup.sh >> /var/log/catstack-backup.log 2>&1
```
