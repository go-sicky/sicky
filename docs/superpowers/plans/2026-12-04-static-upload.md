# 静态文件服务与文件上传：实施方案

> **归档（2026-12-04）**：本文件是实现过程的计划与决策记录，当前参考文档是
> [`docs/static-files-and-uploads.md`](../../static-files-and-uploads.md)。
>
> 状态：已实现（2026-12-04）。实现与初稿的差异见 §12。
> 范围：`server/http`（bunrouter + net/http）与 `server/fiber`（fiber v3）。
> 目标：两个 HTTP 栈提供**语义等价**的静态文件 serve 与 multipart 上传能力，配置 schema 一致，安全默认值一致，行为由同一张一致性测试表钉住。

## 1. 已确认的决策

| 问题 | 结论 |
| --- | --- |
| 静态接入形态 | `Config.Static` 声明式挂载 + `NewStatic(...)` Go API 双通道 |
| 上传形态 | 框架内置路由；`upload` 配置块缺省即关闭（presence-means-enabled） |
| 上传上限与 `body_limit` 冲突 | `Start()` 返回错误，要求显式配置；默认值从 `body_limit` 推导，保证开箱可跑 |
| 上传文件可见性 | 默认私有；`serve_prefix` 显式配置后才追加只读静态挂载 |
| scaffold | 不改 `sicky new` 的默认生成内容，示例只进文档 |

## 2. 现状与约束（已核对代码）

- `server/http` 的路由是 bunrouter，按**路由树特异性**匹配（静态段 > `:param` > `*`），与注册顺序无关。`/assets/*path` 不会遮蔽 `/api/...`。
- `server/fiber` 的路由与中间件按**注册顺序**匹配。`EnableSwagger` 已经在 `New()` 中挂载；配置驱动的静态挂载如果也在 `New()` 里挂 `/`，会遮蔽随后 `Handle()` 注册的业务路由。
- 两栈的 `body_limit` 默认 4 MiB 且**全局生效**（http 用 `MaxBytesReader`，fiber 用 `BodyLimit`）。上传上限超过它时，请求在进入 handler 之前就被截断。
- `server/http` 与 `server/fiber` 的 `New()` 都没有 error 返回；地址解析失败仍走 `Fatal`。静态/上传配置的失败点必须放在 `Start()`，因为只有它有 error 返回，且 `sicky.Run` 会终止在半启动状态之前。
- tracer 的 `SkipPaths` 只做精确路径匹配，静态请求会制造大量无价值 span。
- 响应封装现成：`utils.WrapHTTPResponse` / `utils.Envelope`。
- 无新增第三方依赖：
  - `os.Root`（Go 1.24+）提供根目录受限访问；`Root.FS()`（Go 1.25+）返回 `fs.FS`，其 `Open` 返回 `*os.File`，满足 `http.ServeContent` 的 `io.ReadSeeker` 与 fiber static 的 range 需求。
  - `http.ServeContent` 自带 Range、If-Modified-Since、If-None-Match（读取已写入的 `ETag` 头）。
  - fiber v3 自带 `middleware/static`，支持 `FS fs.FS`、`IndexNames`、`Browse`、`MaxAge`、`ByteRange`、`NotFoundHandler`。
  - `uuid.NewV7()` 已可用（`github.com/google/uuid v1.6.0`）。
- `go.mod` 为 Go 1.26.10，本地工具链 1.27.4，`os.Root` 可用。

## 3. 架构

### 3.1 新增 `server/fileserve/`（栈无关策略层）

不 import `server/http` 或 `server/fiber`，避免循环依赖；只依赖标准库、`utils`、`metrics`。

| 文件 | 内容 |
| --- | --- |
| `static.go` | `StaticConfig`（`Ensure`/`Validate`）、`Mount`（`os.Root` 或任意 `fs.FS`）、路径清洗、点文件判定、index/SPA/browse 决策 |
| `browse.go` | 两栈共用的目录列表 HTML（转义 + 逐段 URL 转义） |
| `etag.go` | 两栈共用的弱 ETag 生成与 `If-None-Match` 匹配 |
| `upload.go` | `UploadConfig`（`Ensure`/`Validate`）、`Uploader`、`Save`、原子写入、命名与类型校验 |
| `errors.go` | 哨兵错误：`ErrPrefixInvalid`、`ErrDirMissing`、`ErrUploadTooLarge`、`ErrUploadTypeRejected`、`ErrUploadBadName`、`ErrUploadFieldMissing` |
| `*_test.go` | 见 §8 |

关键 API：

```go
type StaticConfig struct {
    Prefix         string
    Dir            string
    FS             fs.FS // Go API 专用，与 Dir 二选一
    Index          []string
    Browse         bool
    SPA            bool
    Dotfiles       bool
    FollowSymlinks bool
    CacheControl   string
    ByteRange      *bool // nil = true
}

func (c *StaticConfig) Ensure() *StaticConfig
func (c *StaticConfig) Validate() error

type Mount struct{ /* root *os.Root, fsys fs.FS, cfg *StaticConfig */ }
func NewMount(cfg *StaticConfig) (*Mount, error)
func (m *Mount) FS() fs.FS
func (m *Mount) Resolve(urlPath string) (rel string, err error) // 清洗 + 安全判定
func (m *Mount) Stat(rel string) (fs.FileInfo, error)
func (m *Mount) Open(rel string) (fs.File, error)
```

`Mount` 在首次 `Start()` 打开根目录，持有到进程结束（每个挂载一个 FD）。不随 `Stop()` 关闭：http 的 router 与 fiber 的 app 都是进程级复用，重启后 handler 仍然指向同一个 `Mount`；关闭会让重启后的静态路由全部失效。这一点写在 `Mount` 的文档注释里。

### 3.2 `server/http`

- `config.go`：新增 `Static []*fileserve.StaticConfig`、`Upload *fileserve.UploadConfig`。
- 新文件 `static.go`：
  - `NewStatic(cfg) (*StaticHandler, error)` 实现现有 `Handler` 接口（`Name`/`Type`/`Register`）。
  - 注册 `GET`/`HEAD <prefix>` 与 `GET`/`HEAD <prefix>/*path`（bunrouter 的 `/*path` 不匹配无尾段的 `<prefix>`）。
  - 文件响应：先写 `ETag`、`Cache-Control`、`X-Content-Type-Options`，再 `http.ServeContent`。目录/index/browse/SPA 在调用 `ServeContent` 之前判定。
  - `NewUpload(cfg) (*UploadHandler, error)` 实现同一个 `Handler` 接口，注册 `POST <prefix>`。
- `http.go`：
  - `New()` 照常 `Ensure()`；不注册路由。
  - 新增 `registerStatic() error`，在**首次 `Start()` 内、RunBeforeStart 之后、bind 之前**执行一次（`sync.Once` 保存错误）。这样 `Start()` 的重试语义是"要么全部注册成功，要么返回错误"，且不会因为重启重复注册（bunrouter 重复路由会 panic）。

### 3.3 `server/fiber`

- `config.go`：与 http 完全相同的两个字段。
- 新文件 `static.go`：
  - `NewStatic(cfg)` 实现 `Handler`，`Register(app *fiber.App)` 内：
    - `app.Use(prefix, guard, static.New(mount.FS(), static.Config{...}))`
    - `guard`：非 `GET`/`HEAD` → 405；点文件 → 404 纯文本；否则 `c.Next()`。
    - `static.Config.NotFoundHandler`：SPA 条件满足时返回 `index.html`，否则 404 纯文本。
    - `IndexNames`、`Browse`、`MaxAge`（由 `CacheControl` 无法映射时用 `ModifyResponse` 覆盖）、`ByteRange` 按配置映射。
  - `NewUpload(cfg)`：`app.Post(prefix, handler)`，handler 用 `c.Request().BodyStream()` + `multipart.NewReader` 流式读取。
- `fiber.go`：与 http 相同的 `registerStatic() error` + `sync.Once`，在首次 `Start()` 内、bind 之前执行。

### 3.4 为什么对外不是 middleware

结论：**对外统一暴露为 `Handler`，middleware 只是 fiber 侧的内部实现细节。** 理由：

- `server/http` 与 `server/fiber` 目前都没有公共的 `Use` API；中间件链在 `New()` 里一次性组装，顺序是刻意固定的（Status → Recovery → CORS → BodyLimit → Propagation → Metadata → Tracer → AccessLogger → Error）。暴露 middleware 等于把顺序责任交给调用方，任何一次插错位置都会绕过安全链（例如 body limit 之前读取上传体）。
- bunrouter 的中间件只在**路由已选定之后**包裹 handler。根中间件确实也会包裹 `notFoundHandler`（`bunrouter.New` 在 `config.WithMiddleware` 之后用 `group.wrap` 包装 notFound），因此“在中间件里按 prefix 服务文件”**技术上可行**，但它无法区分“命中了业务路由”和“走了 404”，只能靠 prefix 抢占，等于绕开路由树的特异性判定。路由方式（`GET/HEAD <prefix>/*path`）由 bunrouter 自己决定优先级，语义明确。
- fiber 的 `middleware/static` 本身就是 middleware，`NewStatic(...).Register` 内部用 `app.Use(prefix, guard, static.New(...))` 挂载即可，不需要把 middleware 暴露给调用方。
- 配置驱动的挂载需要“首次 `Start()`、业务路由之后”的注册时机；`Handler` 由服务器统一调度，时机可控。若开放 `Use`，调用方在 `New` 之后自行挂载就无法保证根挂载排在业务路由之后。

需要按挂载点做鉴权/改写时，v1 的做法是包一层自己的 `Handler`，或使用全局中间件；后续如确有需求，再在 `StaticConfig` 上加 `Middleware` 字段，而不是把整个文件服务改成 middleware。

### 3.5 两个栈的一致性边界

- 状态码、关键响应头、JSON 响应结构必须一致。
- 目录浏览的 HTML 正文由各自实现（http 自写、fiber 内置），不做逐字节对齐；测试只断言状态与头。
- 错误正文统一为纯文本 `404 page not found` / `405 method not allowed`，不套业务 JSON 信封。

## 4. 配置

两栈字段一致（`server/http` 与 `server/fiber` 都直接引用 `fileserve` 的类型）：

```json
{
  "server": {
    "http": {
      "body_limit": 33554432,
      "static": [
        {
          "prefix": "/assets",
          "dir": "./public/assets",
          "index": ["index.html"],
          "browse": false,
          "spa": false,
          "dotfiles": false,
          "follow_symlinks": false,
          "cache_control": "public, max-age=3600",
          "byte_range": true
        },
        {
          "prefix": "/",
          "dir": "./public",
          "spa": true
        }
      ],
      "upload": {
        "prefix": "/upload",
        "dir": "./data/uploads",
        "field": "file",
        "max_files": 1,
        "max_file_bytes": 10485760,
        "max_total_bytes": 33554432,
        "allowed_extensions": [".png", ".jpg", ".pdf"],
        "allowed_mime_prefixes": ["image/", "application/pdf"],
        "date_layout": "2006/01/02",
        "create_dir": true,
        "serve_prefix": "/uploads",
        "serve_cache_control": "public, max-age=86400"
      }
    },
    "fiber": { "…": "相同字段" }
  }
}
```

### 4.1 默认值

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `static[].index` | `["index.html"]` | 空数组同样回落到默认（fiber 的内置 index 无法表达"禁用"） |
| `static[].cache_control` | `no-cache` | 空值回落到默认；禁止 CR/LF |
| `static[].byte_range` | `true` | 指针类型，显式 false 才关闭 |
| `static[].prefix` | 无默认，必填 | 必须 `/` 开头、不以 `/` 结尾（根为 `/`） |
| `static[].dir` | 无默认，必填 | 相对路径按进程 CWD 解析，启动日志打印绝对路径 |
| `upload.field` | `file` | multipart 字段名 |
| `upload.max_files` | `1` | 超过返回 400 |
| `upload.max_total_bytes` | 有效 `body_limit` | 显式值 > `body_limit` 时 `Start()` 报错 |
| `upload.max_file_bytes` | `min(10 MiB, max_total_bytes)` | 同上 |
| `upload.date_layout` | `2006/01/02` | 空字符串 = 平铺 |
| `upload.create_dir` | `true` | 指针类型；false 时目录不存在即 `Start()` 报错 |
| `upload.serve_prefix` | 空 = 不挂载 | 非空时参与 prefix 冲突校验 |
| `upload.serve_cache_control` | `public, max-age=86400` | 上传文件名含 uuid，可长期缓存 |

### 4.2 校验（`Start()` 返回 error）

- prefix 必须以 `/` 开头、不以 `/` 结尾、不含 `:`/`*`/`?`/`#`、不含 `..` 段。
- `static[]` 之间 prefix 不重复；`upload.prefix`、`upload.serve_prefix` 与 `static[].prefix` 不冲突。
- `dir` 必须存在（`create_dir` 只对 upload 生效）；相对路径解析后打印绝对路径。
- `max_file_bytes <= max_total_bytes <= body_limit`。
- `allowed_extensions` 以 `.` 开头、小写、不含路径分隔符。
- `cache_control` 不含 CR/LF，长度上限 256。
- `SPA` 要求 `index` 非空。

失败信息必须点名字段和挂载 prefix，例如：

```
static mount "/assets": dir "./public/assets" does not exist
upload "/upload": max_total_bytes 33554432 exceeds body_limit 4194304
```

## 5. 静态 serve 语义

| 请求 | 结果 |
| --- | --- |
| `GET`/`HEAD` 命中文件 | 200；`Content-Type`（扩展名优先，`DetectContentType` 兜底）、`Last-Modified`、`ETag`、`Accept-Ranges: bytes`（`byte_range`）、`Cache-Control`、`X-Content-Type-Options: nosniff` |
| `If-None-Match` / `If-Modified-Since` 命中 | 304，无 body |
| `Range` | 206；非法范围 416；`byte_range: false` 时忽略 Range 返回 200 |
| 目录无尾斜杠 | 301 到带斜杠的同一路径（保留 query） |
| 目录有 index | 200 返回 index |
| 目录无 index、`browse=false` | 404 纯文本 |
| 目录无 index、`browse=true` | 200 简单 HTML 列表；文件名 HTML 转义，链接按 URL 段转义 |
| `spa=true`，无扩展名，`Accept` 含 `text/html`，未命中 | 200 `index.html` + `Cache-Control: no-cache` |
| `spa=true`，带扩展名未命中 | 404（不把缺失的 JS 当 HTML 返回） |
| 点文件（任一路径段以 `.` 开头） | 404（`dotfiles: true` 才放行） |
| 含 `..`、NUL、控制字符、反斜杠 | 404 |
| 越界符号链接 | 404（`os.Root` 保证；`follow_symlinks: false` 时最终段是符号链接也 404；`true` 时只允许**相对**的根内链接，绝对链接仍被拒绝） |
| 非 `GET`/`HEAD` | 405（`OPTIONS` 先由 CORS 中间件处理） |

根挂载（`prefix: "/"`）：允许。两栈都在首次 `Start()` 注册，排在业务路由之后；SPA 回退只对 `Accept: text/html` 生效，因此 API 客户端拿到的仍是 404，不会收到 `index.html`。

路径处理规则（两栈共用）：以 `URL.Path`（已解码）为准，**不使用 `RawPath`**；剥离 prefix 后若为空则视为 `.`；`path.Clean("/"+rel)` 后拒绝任何 `..`、反斜杠、NUL；再交给 `Mount.Resolve`。

## 6. 上传语义

### 6.1 路由与请求

- 仅 `POST <prefix>`，`multipart/form-data`，字段名 `upload.field`（默认 `file`）。
- 两个栈都**不**把整个请求复制到内存：http 用 `r.MultipartReader()` 逐 part 流式读取；fiber 使用 `Request.MultipartForm()`（fasthttp 已把请求体缓冲，超过阈值的 part 会落到临时文件，`RemoveMultipartFormFiles` 负责清理）。可观察语义一致，内存路径不同。
- `max_files` 超出 → 400。
- 整个请求体仍受全局 `body_limit` 约束（http 的 `MaxBytesReader` / fiber 的 `BodyLimit`）；上传自身的 `max_total_bytes` 在读取过程中累计校验。

### 6.2 落盘流水线

1. 解析 part 头，取 `filename` 与声明的 `Content-Type`。
2. 校验扩展名白名单（大小写不敏感）；用前 512 字节嗅探 MIME，与声明类型、`allowed_mime_prefixes` 复核；不一致 → 415。
3. 目标目录：`upload.dir` + `time.Now().Format(date_layout)`；`os.Root.MkdirAll(0750)`。
4. 文件名：`<uuidv7>.<ext>`；客户端原名只进响应，绝不进路径。
5. `os.CreateTemp(targetDir, ".upload-*")` → `chmod 0640` → `io.Copy`（`io.LimitReader(max_file_bytes+1)`）→ 超限删除并 413 → `Sync` → `Rename` 原子提交。
6. 失败路径删除临时文件；`rename` 成功后不再回滚。

### 6.3 响应

成功 200：

```json
{
  "code": 0,
  "status": 200,
  "timestamp": "2026-12-04T12:00:00Z",
  "message": "ok",
  "data": {
    "files": [
      {
        "id": "01937b6e-...",
        "name": "photo.png",
        "size": 12345,
        "mime": "image/png",
        "path": "2026/12/04/01937b6e-....png",
        "url": "/uploads/2026/12/04/01937b6e-....png"
      }
    ]
  }
}
```

`url` 仅在配置了 `serve_prefix` 时出现。

### 6.4 错误映射

| 条件 | 状态 | 指标 result |
| --- | --- | --- |
| 方法/字段缺失/文件数超限/非法文件名 | 400 | `bad_request` |
| 超过 `max_file_bytes` 或 `max_total_bytes` | 413 | `too_large` |
| 扩展名或 MIME 不在白名单 | 415 | `type_rejected` |
| 目录不可写、rename 失败等 | 500 | `io_error` |
| 成功 | 200 | `ok` |

### 6.5 可见性

- `serve_prefix` 为空（默认）：文件私有，只有落盘路径，不挂载任何路由。
- `serve_prefix` 非空：自动追加一个只读静态挂载（`browse=false`、`dotfiles=false`、`follow_symlinks=false`、`index=[]`、`spa=false`、`cache_control=serve_cache_control`），排在所有静态挂载之后注册。
- 上传端点**没有内置鉴权**：`Start()` 时打印一次 Warn，文档明确要求生产环境置于鉴权中间件/网关之后。

## 7. 可观测性

- 静态与上传请求都经过现有中间件链：访问日志、RED 指标、panic 恢复、CORS 自动生效。
- 两栈 `TracerConfig` 新增 `SkipPrefixes []string`（与 `SkipPaths` 并存）。默认 `["/static", "/assets", "/uploads"]`；按路径段边界匹配，避免 `/assets2` 误伤。自定义挂载前缀目前需要通过 Go API 传给 `TracerConfig`，不会在注册时自动追加。
- `metrics/metrics.go` 新增：
  - `sicky_upload_files_total{server,result}`
  - `sicky_upload_bytes_total{server,result}`
  - `sicky_upload_duration_seconds{server}`
  - helper：`metrics.ObserveUpload(server, result string, size int64, d time.Duration)`。
- 不为静态请求新增指标（RED 已覆盖），不引入路径/文件名 label（基数风险）。
- 日志：每个挂载启动时一条 Info（prefix、绝对目录、flags）；上传一条 Info（prefix、目录、限额）；无鉴权一条 Warn；类型白名单为空一条 Warn。日志消息小写（仓库规范）。

## 8. 测试计划

### 8.1 `server/fileserve`

- 路径表驱动：`..`、`%2e%2e`、`%2f`、`//`、反斜杠、NUL、控制字符、超长路径、点文件/点目录、`follow_symlinks` 的两种取值、根内/越界符号链接。
- index 查找、SPA 判定（扩展名 + `Accept`）、browse 开关。
- `Validate()`：prefix 规范、重复、目录不存在、`max_file_bytes > max_total_bytes > body_limit`、扩展名格式、CR/LF 注入。
- Uploader：单/多文件、超限（文件与总量）、扩展名/MIME 不一致、并发同名（uuid 唯一）、失败无残片（临时文件计数）、`date_layout` 空/嵌套、目录权限。
- 每个安全相关用例都要有 negative control：回退源码后用例必须失败，恢复后通过。

### 8.2 两栈一致性

同一请求集分别打到 http 与 fiber：

| 用例 | 断言 |
| --- | --- |
| 命中文件 | 200、`Content-Type`、`ETag`、`Last-Modified`、`Accept-Ranges` |
| 条件请求 | 304 |
| Range | 206 + `Content-Range`；越界 416 |
| 目录重定向 | 301 + `Location` |
| 缺失文件 | 404 + 纯文本正文 |
| 点文件 | 404 |
| 非 GET | 405 |
| SPA 回退 | 200 + `text/html`；`Accept: application/json` 仍 404 |
| 上传成功 | 200 + JSON 结构一致 + 文件确实落盘 |
| 超限/类型拒绝/缺字段 | 413 / 415 / 400 |

忽略 `Date`、`Server`、`Content-Length` 之外由栈决定的头；正文只对错误纯文本做精确断言。

### 8.3 回归

- http：`/api/ping` 在存在 `/assets/*path` 与根挂载时仍命中业务 handler。
- fiber：在 `New()` 之后 `Handle()` 注册的业务路由不被根挂载遮蔽（即注册时机测试）。
- 两栈：`Start` → `Stop` → `Start` 后静态/上传仍可用，且路由没有重复注册（bunrouter 重复会 panic，fiber 会重复执行）。
- tracer：`SkipPrefixes` 命中时不创建 span，`/assets2` 不被误伤。

### 8.4 门禁

- `make verify`（fmt-check / vet / lint / build / race）通过。
- 新增 `.go` 文件带 vim modeline；遵守 §3.8 的 R1/R2 与日志小写。
- `server/fileserve` 不启动 goroutine，无需 `goleak` TestMain；`server/http`/`server/fiber` 已有。

## 9. 实施顺序

1. **`server/fileserve`**：配置、路径策略、`Mount`、`Uploader` + 单测。可独立合并。
2. **`server/http`**：配置字段、`static.go`、首次 `Start` 注册、测试。
3. **`server/fiber`**：对等实现、注册时机、测试；跑两栈一致性表。
4. **收尾**：上传指标、tracer `SkipPrefixes`、README/README-cn、`AGENTS.md` §3、`docs/metrics.md`。

每一步都保持可编译、可测试；第 2、3 步可以并行，但一致性测试必须在两者都完成后跑一次。

## 10. 明确不做（本期）

- 断点续传、分片上传、秒传、`PUT` 原始 body 上传。
- 对象存储（S3 等）、`Storage` 抽象、CDN 签名 URL。
- 内置鉴权、限流、病毒扫描、图片处理。
- 上传文件的删除/列举管理 API。
- 静态响应压缩（fiber `Compress` 保持关闭，避免两栈行为分叉；压缩交给反向代理）。
- 响应缓存层：每个请求都 stat 文件，保持"改文件立即生效"。
- `sicky generate` 新 schematic、`sicky new` 默认目录与配置。

## 11. 待观察（实现时再定，不阻塞）

- `ETag` 用弱校验 `W/"<size>-<mtime>"` 还是强校验（当前选弱校验，足够 304 与 If-Range）。
- 目录浏览 HTML 的具体样式（两栈允许不同，只要求转义与可点击）。
- 上传是否额外返回 `sha256`（需要多读一遍文件，暂不做）。
- `serve_prefix` 是否支持自定义 `Cache-Control` 之外的下载头（`Content-Disposition`），暂不做。

## 12. 实现与初稿的差异

- **bunrouter 只注册 `/*path`**：bunrouter 把通配 handler 存在父节点上，`/assets/*path` 同时匹配 `/assets`，再注册 `/assets` 会 panic（重复路由）。根挂载同理只用 `/*path`。
- **fiber 的 ETag/304 由 guard 实现**：fiber 的 `middleware/static` 没有暴露 fasthttp 的 `GenerateETag`，所以 guard 在交给 static 之前 stat 文件、写弱 ETag，并自行处理 `If-None-Match`。`Last-Modified`/Range 仍由 fasthttp 负责。
- **fiber 的目录重定向由 guard 实现**：fasthttp 默认 302，guard 改为 301，与 http 对齐。
- **目录浏览由 guard/自写 handler 实现**：fiber 内置 listing 不过滤点文件；两栈统一走 `fileserve.BrowseHTML`，正文也一致。
- **405 的栈差异保留**：http 由 bunrouter 自己的 method-not-allowed 回答（无自定义头/正文），fiber 由 guard 返回纯文本。状态码一致，正文不作为契约。
- **fasthttp 在路由前规范化 `..`**：`/assets/../x` 根本到不了挂载，落到 app 404；http 到挂载后由 `Resolve` 拒绝。两者都是 404，且都不能选中文件。
- **`os.Root` 拒绝绝对符号链接**，即使目标在根内。`follow_symlinks: true` 只放行相对链接；这是标准库的安全语义，不是本实现的取舍。
- **`index` 空数组回落到 `index.html`**：fiber 的 `IndexNames` 无法表达"禁用 index"，为一致性两边都回落到默认。
- **fiber 上传走 `Request.MultipartForm()`**：fasthttp 的 `BodyStream()` 只用于客户端流式请求，服务端 body 已缓冲；解析后临时文件由 `RemoveMultipartFormFiles` 清理。http 仍逐 part 流式读取。
- **tracer 前缀不自动追加**：`SkipPrefixes` 只有默认列表，自定义挂载前缀通过 Go API 传入。
- 新增哨兵 `ErrUploadExceedsBodyLimit`，让 `Start()` 的错误可用 `errors.Is` 匹配。
- `utils.MatchPathPrefix`/`MatchAnyPathPrefix` 是两栈 tracer 共用的段边界匹配。
- mod upgrade 后 OTel SDK 升到 v1.48.0（semconv schema 1.45.0），`tracer/internal/otlp.go` 的 semconv 导入从 v1.43.0 同步到 v1.45.0，否则 `resource.Merge` 因 schema 冲突失败、tracer 拒绝初始化。
