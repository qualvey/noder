# Troubleshooting：上传文件进度条 100% 后一直转圈

- 现象：管理台上传文件（尤其 >10MB 大文件）时进度条跑满，然后一直转圈；浏览器 F12 → Network 里 `POST /api/files` 长期 `pending`，最后失败。
- 线上 docker 日志里**没有** `POST /api/files` 的 `HTTP request completed` 记录（只有其它接口如 `GET /api/admin/subscriptions/awaiting-dispatch/stats`）。

## 根因

请求卡在"服务端处理阶段"，而非上传阶段：

1. 进度条只是浏览器→nginx 的上传进度。nginx 默认 `proxy_request_buffering on`，收完整个包才转发给 Go，所以 100% 只代表"nginx 收完了"，不代表后端处理完。
2. 旧 `UploadFile`（已重构，见下）把文件在内存里存两份（`ParseMultipartForm(100MB)` + `io.ReadAll`），再把历史同名文件全量读入内存做 SHA 去重。大文件下处理时间超过 nginx 默认 `proxy_read_timeout 60s`，nginx 主动断开连接。
3. access 日志是 handler 返回后才打的——handler 没返回，所以日志里看不到这条 POST，容易误判为"请求没打到后端"。

## 修复（代码侧，已落地）

- `internal/handler/files.go`：上传改为流式落盘（边读边写临时文件、边算 SHA，内存占用恒定）；ZIP 校验直接读临时文件；去重用流式哈希 `file.HashStoredFile`；`http.MaxBytesReader` 超限快速 413；同盘 `rename` 原子落盘；先落盘再入库。
- `internal/service/file/file.go`：新增 `HashStoredFile`（流式 SHA）、`ReplaceStoredFile`（rename，跨盘回退拷贝）。
- `web/src/api.ts`：`createWithProgress` 加 10 分钟 `timeout` + `ontimeout`/`onabort`/`upload.onerror`，超时给明确报错而非无限转圈。
- 回归测试：`internal/handler/files_upload_test.go`（流式落盘、409 去重、`force` 覆盖、413 超限、ZIP 校验、纯文本上传）。

## 修复（线上 nginx，必做）

`location /api/files` 补超时并留出 multipart 开销余量，之后 `nginx -t && nginx -s reload`：

```nginx
location /api/files {
    client_max_body_size 120m;   # 100m 会把满 100MB 的文件误杀（multipart 还有额外开销）
    proxy_connect_timeout 30s;
    proxy_send_timeout 300s;     # 慢上行传大包用
    proxy_read_timeout 300s;      # 等 Go 落盘+校验用
    proxy_request_buffering off; # 可选：边传边转，缩短整体耗时
    proxy_pass http://127.0.0.1:8000;
    # proxy_set_header 照抄现有 location / 的配置
}
```

## 排查清单（下次再遇到类似"转圈"）

1. 先看浏览器 Network：`pending` = 后端没返回；`413` = 包体超限（查 `client_max_body_size` 与 `MaxFileSize`）；`502/504` = 网关超时（查 `proxy_read_timeout`）。
2. 再看服务端日志有没有该请求的 completed 记录：没有 = handler 没返回（处理慢/挂起）；有 + 5xx = 后端报错（看 detail）。
3. 检查磁盘空间与内存：`df -h /var/lib/noder`，失败的上传可能留下孤儿记录（有 DB 行但无文件），在文件管理页删掉重传。
