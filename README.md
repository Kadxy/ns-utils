# ns-utils

轻量 NodeSeek 工具（Go + Docker），单容器提供每日签到、私信通知、RSS 监控归档与 HTTP API。

## 功能

- **每日签到**：支持随机签到（`random=true`）与固定签到，基于当日积分流水防重，结果推送 Bark。
- **私信通知**：定时轮询私信（可选包含系统通知），首次运行自动建基线，连续异常去重告警。
- **RSS 监控与归档**：抓取 `rss.nodeseek.com`，支持正则规则推送 Bark，并全量归档至 SQLite（`data/posts.db`）。
- **HTTP API**：检索归档帖子、按需抓取并缓存单帖正文、在线更新 Cookie。

## 快速开始

### 1. 创建配置

参考 [`config.example.yaml`](config.example.yaml) 创建 `config.yaml`：

```yaml
cookie: "session=...; smac=...; pjwt=...; hmti_=..."
my_uid: 0 # 可选，留空自动推断
proxy: "" # 可选，如 http://host:port 或 socks5://host:port

bark:
  url: "https://api.day.app/YOUR_KEY"
  encrypt_key: "" # 可选，32 字节 AES-256-GCM 密钥
  group: "NodeSeek"
  icon: "https://www.nodeseek.com/static/image/favicon/android-chrome-192x192.png"

checkin:
  enabled: true
  random: true       # true=随机签到, false=固定签到
  time: "08:30"      # Asia/Shanghai
  jitter_minutes: 30 # 在基准时间后随机延迟 0~N 分钟

dm:
  enabled: true
  interval_seconds: 120
  include_system: true

rss:
  enabled: true
  archive: true # 全量归档到 data/posts.db
  interval_seconds: 60
  rules:
    - "(?i)(dmit|瓦工).*(特价|补货)"
  blocked:
    - "收|求|抽奖"
  boards:
    - "trade"
    - "info"

api:
  enabled: true
  listen: ":8792"
  api_key: "" # 留空时不启动 HTTP API
```

### 2. Docker Compose 部署

```yaml
services:
  ns-utils:
    image: ghcr.io/kadxy/ns-utils:latest
    container_name: ns-utils
    restart: unless-stopped
    ports:
      - "127.0.0.1:8792:8792"
    environment:
      - TZ=Asia/Shanghai
    volumes:
      - ./config.yaml:/app/config.yaml:ro
      - ./data:/app/data
```

```bash
docker compose up -d
```

如需从源码构建，直接使用仓库内的 [`compose.yaml`](compose.yaml) 执行 `docker compose up -d --build`。

### 3. CLI 子命令

```bash
docker compose run --rm ns-utils test-bark   # 测试 Bark 推送
docker compose run --rm ns-utils test-cookie # 测试 Cookie / 私信 / RSS 连通性
docker compose run --rm ns-utils checkin     # 立即执行一次签到
```

## 配置说明

### RSS 过滤

- `rules`：Go 正则（RE2），命中任意一条即推送 Bark。
- `blocked`：Go 正则（RE2），命中任意一条即跳过，优先级高于 `rules`。
- `boards`：版块英文 slug 列表，留空不限。可选值：`daily`、`tech`、`info`、`review`、`trade`、`carpool`、`promotion`、`life`、`dev`、`photo-share`、`expose`、`sandbox`、`meaningless`。
- `archive`：为 `true` 时全站新帖均写入 `data/posts.db`，不受 `rules` / `blocked` / `boards` 限制。

### 持久化数据

挂载目录 `./data` 下包含两个文件：

- `state.json`：签到日期、私信游标、告警状态、RSS 推送游标及通过 API 更新的 Cookie。
- `posts.db`：SQLite 归档库与缓存的帖子正文。

## HTTP API

### 鉴权

除 `/healthz` 外，所有接口均要求携带 Bearer Token：

```http
Authorization: Bearer <api_key>
```

### 接口总览

| Method | Path | Auth | 说明 |
|---|---|---|---|
| `GET` | `/healthz` | 否 | 健康检查 |
| `GET` | `/` 或 `/api` | 是 | 接口清单与参数自描述 |
| `GET` | `/api/posts` | 是 | 搜索归档帖子 |
| `GET` | `/api/posts/{id}` | 是 | 获取单帖详情与正文（按需抓取并缓存） |
| `GET` | `/api/posts/{id}/comments` | 是 | 获取单帖评论列表（支持分页） |
| `GET` | `/api/stats` | 是 | 归档统计与运行状态 |
| `POST` / `PUT` | `/api/cookie` | 是 | 在线更新 Cookie（免重启） |

### `GET /api/posts`

查询参数：

| 参数 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `q` | string | - | 关键词检索（匹配 `title` / `desc` / `content`），支持空格（AND）、`\|`（OR）、`-词`（NOT） |
| `board` | string | - | 版块 slug，支持逗号分隔多选（如 `trade,info`） |
| `author` | string | - | 作者名（模糊匹配） |
| `days` | int | - | 最近 N 天（正整数，非法值返回 `400`） |
| `since` | string | - | 起始时间（Unix 秒时间戳、`YYYY-MM-DD` 或 RFC3339，优先级低于 `days`，非法值返回 `400`） |
| `limit` | int | `20` | 返回条数（最大 `200`） |
| `offset` | int | `0` | 偏移量 |

响应：

```json
{
  "total": 42,
  "count": 1,
  "items": [
    {
      "id": 1,
      "title": "Welcome to NodeSeek",
      "desc": "NodeSeek 社区欢迎帖摘要...",
      "link": "https://www.nodeseek.com/post-1-1",
      "board": "daily",
      "author": "admin",
      "pub_date": "2026-01-01 00:00:00",
      "has_content": false
    }
  ]
}
```

### `GET /api/posts/{id}`

首次请求且本地无正文缓存时，自动抓取帖子页解析正文并缓存至 SQLite；后续请求直接返回缓存。

查询参数：

| 参数 | 类型 | 说明 |
|---|---|---|
| `refresh` | `1` / `true` | 忽略缓存，强制重新抓取 |
| `no_fetch` | `1` / `true` | 仅读取本地数据库，不发起外部请求 |
| `include_comments` | `1` / `true` | 同时返回第 1 页评论（`comments`、`comments_count`、`comments_total_pages`），未缓存时与正文复用同一次抓取 |

上游帖子不存在时返回 `404` JSON。

响应：

```json
{
  "cached": true,
  "post": {
    "id": 1,
    "title": "Welcome to NodeSeek",
    "desc": "NodeSeek 社区欢迎帖摘要...",
    "link": "https://www.nodeseek.com/post-1-1",
    "board": "daily",
    "author": "admin",
    "pub_date": "2026-01-01 00:00:00",
    "has_content": true,
    "content": "完整帖子正文内容...",
    "images": [],
    "content_at": "2026-01-01 08:00:00"
  }
}
```

### `GET /api/posts/{id}/comments`

实时抓取指定帖子的评论列表（每页通常 10 条）。

查询参数：

| 参数 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `page` | int | `1` | 评论页码 |

响应：

```json
{
  "post_id": 1,
  "page": 1,
  "total_pages": 2,
  "count": 1,
  "comments": [
    {
      "id": 1001,
      "floor": 1,
      "author": "alice",
      "created_at": "2026-01-01 08:05:00",
      "content": "一楼评论正文...",
      "images": []
    }
  ]
}
```

### `GET /api/stats`

```json
{
  "posts": {
    "total_posts": 1200,
    "cached_contents": 18,
    "latest_post_at": "2026-01-01 12:00:00",
    "oldest_post_at": "2026-01-01 00:00:00"
  },
  "last_checkin_date": "2026-01-01",
  "dm_cursor": 100000,
  "cookie_updated_at": ""
}
```

### `POST /api/cookie`

请求体：

```json
{
  "cookie": "session=...; smac=...; pjwt=...; hmti_=...",
  "my_uid": 0,
  "verify": true
}
```

- `cookie`：必填。
- `my_uid`：可选，大于 `0` 时同步更新。
- `verify`：可选，默认 `true`。开启时先通过积分流水接口验证有效性，失败返回 `400` 且不覆盖旧 Cookie。

更新后持久化至 `data/state.json`（优先级高于 `config.yaml`），立即生效并清零私信失败告警计数。

响应：

```json
{
  "ok": true,
  "verified": true,
  "detail": "流水确认：00:09 已得 3 鸡腿",
  "cookie_updated_at": "2026-12-19 22:40:00"
}
```

### 反向代理示例（Nginx）

```nginx
location / {
    proxy_pass http://127.0.0.1:8792;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
}
```

## License

[MIT](LICENSE)
