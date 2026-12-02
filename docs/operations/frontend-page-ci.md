# PC 与移动端页面验证 CI

`Frontend Page CI` 使用 Playwright 验证 `npm run build` 生成的真实前端页面。它在以下场景运行：

- 面向 `master` 的 PR（验证 PR 合并结果）。
- 手动运行 `Frontend Page CI`。
- 推送 `master` 或手动执行腾讯云部署时，由 `Deploy Tencent` 调用，验证待部署的同一个提交。

腾讯云发布依赖链为 `validate-pages → package → deploy`。已有前端检查、类型检查、构建或任何浏览器用例失败，都会阻止源码打包和部署。没有跳过页面验证的手动发布入口；原有部署后的提交校验、健康检查和短链路由检查继续执行。

GitHub 使用与 `@playwright/test` 精确版本一致的官方 `mcr.microsoft.com/playwright:v<version>-noble` 镜像运行页面验证。镜像预装浏览器及系统库，避免每次运行从 Ubuntu 软件镜像安装大量依赖；已有前端检查仍在 runner 上运行。页面检查步骤限时 10 分钟，整个任务限时 20 分钟。

## 验证范围

| 浏览器项目 | 默认视口 | 输入 |
| --- | --- | --- |
| desktop-chrome | 1440 × 900 | 鼠标、键盘 |
| mobile-chrome | Pixel 5，393 × 727 | 触摸、键盘 |
| mobile-safari | iPhone 12，390 × 664 | 触摸、键盘 |

三个项目都运行同一组用例：

- 登录失败提示、正确登录后进入文章列表。
- PC 侧栏、手机导航抽屉、列表进入详情及返回。
- 详情页保存与取消保存、打开及关闭分享弹窗。
- 三点菜单完整显示在可见视口内，菜单项没有被遮挡，Escape 不离开文章，删除操作指向当前文章。
- 320 × 568、390 × 844、844 × 390 下的布局和菜单、弹出后调整视口，以及靠近底边时向上展开的行为。
- 无需登录的公开分享阅读和分享过期提示。

测试检查横向溢出、菜单边界和点击命中位置；移动项目实际调用触摸事件。未预期的 API／外部网络请求和浏览器未捕获异常也会使测试失败。没有自动重试，因此单次失败不会被后续成功掩盖。

API 返回固定、独立的测试数据，私有接口要求携带测试 token，所有写操作仅修改当前测试的内存状态，不需要账号或部署密钥。测试不替代后端接口、真实账号认证、真实手机和系统推送验证；也不是逐像素截图对比。

## 本地运行

在 `frontend` 目录使用 Node 22：

```sh
npm ci
npx playwright install --with-deps chromium webkit
npm run check
npm run test:pages
```

`test:pages` 依次检查测试类型、构建前端并启动独立的 `127.0.0.1:4173` 预览服务器。端口已被占用时会失败，避免误测旧页面。

只运行一个项目或用例时，先构建，再调用 Playwright：

```sh
npm run build
npx playwright test --project=mobile-safari
npx playwright test --grep 'detail menu'
```

## 失败定位

GitHub Actions 保留 7 天的 `frontend-pages-<sha>-<attempt>` artifact，包含 HTML 报告和失败时的截图、trace、模拟 API 请求记录。下载后可用以下命令打开报告：

```sh
npx playwright show-report playwright-report
npx playwright show-trace test-results/<case>/trace.zip
```

用例位于 `frontend/e2e/pages.spec.ts`，接口数据位于 `frontend/e2e/fixtures.ts`，浏览器配置位于 `frontend/playwright.config.ts`。新增页面接口时，应明确补齐 fixture；未定义接口默认失败，不会被空响应掩盖。

参考：[Playwright CI](https://playwright.dev/docs/ci-intro)、[官方 Docker 镜像](https://playwright.dev/docs/docker)、[浏览器项目](https://playwright.dev/docs/test-projects)、[网络模拟](https://playwright.dev/docs/mock)。
