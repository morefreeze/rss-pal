# Clip RSS Banner Implementation Plan

**Goal:** 网摘详情中仅提示可验证且范围准确的 RSS 订阅。
**Architecture:** 独立 bounded discovery 服务；文章鉴权后调用；前端独立 banner 复用订阅 API。
**Tech Stack:** Go / Gin / gofeed / goquery，React / Vitest / Playwright。

- [x] `backend/internal/rss/clip_discovery_test.go`：先覆盖独立站声明 RSS、未知来源、Twitter 作者和微信公众号/栏目、平台根拒绝、有界请求；运行 `go test ./internal/rss -run Clip` 观察新增测试失败。
- [x] `backend/internal/rss/clip_discovery.go`：新增来源范围解析、候选提取与验证，最多 8 次读取，每次 2 秒，最多 2 MiB；返回 `{url,title,scope}` 或 nil。
- [x] `backend/internal/api/clip_feed.go`：`GET /articles/:id/feed-suggestion` 校验所有权和 clip 类型；缓存 30 分钟/最多 512 条，检查当前用户已订阅源。`backend/cmd/server/main.go` 注册路由。
- [x] `frontend/src/components/ClipFeedBanner.tsx` 和 CSS：按文章 key 挂载，取消过期请求；订阅成功/409 隐藏，失败保留重试，关闭保留于当前账号会话。`frontend/src/api/client.ts` 加类型/API；`ArticlePage.tsx` 在普通/阅读模式集成。
- [x] Vitest 行为测试及 Playwright 桌面/手机布局测试，运行后端相关测试、前端 check/build/page 检查。
- [ ] 自审差异与边界、合入最新主线、推送并跟踪 Deploy Tencent；核实远端 revision、health 和页面/API 行为。
