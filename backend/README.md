# Go 业务后端

`ldos-backend` 是 Linux x86_64 桌面端使用的本地 Go 服务，负责五站搜索与采集、SQLite、任务调度和 HTTP/SSE。去重、Atlas 和打标模型使用独立 Python 环境。

## 模块与运行边界

| 业务 | 原生实现 |
| --- | --- |
| 配置、来源校验、HTTP 错误、诊断、OpenAPI | `internal/config`、`httpapi`、`diagnostics` |
| SQLite、FTS5、[版本与迁移](internal/store/schema.go)、共享单写入器 | [internal/store](internal/store/README.md) |
| 活动、日志、SSE、任务、取消与重试 | `internal/activity`、`tasks`、`scheduler` |
| 下载设置、站点策略、托管凭据 | `internal/downloads`、`policy`、[credentials](internal/credentials/README.md) |
| 代理来源、解析、租约、探活、冷却、Mihomo、认证转发与加密 DNS | [proxysources](internal/proxysources/README.md)、`proxyparse`、`proxypool`、`proxytransport`、`proxyapi`、`network` |
| 站点发现、别名与证据、搜索、账号补全、顺序抓取 | `internal/discovery*`、`search`、`crawls` |
| 浏览器/CDP 登录、Pixiv OAuth、授权保险库 | `internal/authorization`、`authbrowser`、`pixivauth` |
| 图库扫描、检索、图片与 `.txt` / `.caption`、缩略图、文件操作、回收与恢复 | `internal/gallerycatalog` |
| 抓取/图库审核、过滤器、预设、决定及可恢复文件应用 | `internal/reviews` |
| 数据集、成员、阶段、打标、双轨标注、撤销、续传导出 | `internal/datasets`、`datasetstages`、`captions` |
| 模型安装与状态、推理进程、图谱、离线词库 | `internal/modelservice`、`atlas`、`knowledge` |
| 五站图片搜索与采集、订阅与待审箱 | `internal/nativesites`、`collect`、[gallery](internal/gallery/README.md)、`subscriptions` |
| 图片检查、文字工具、AI 服务与凭据管理 | `internal/inspection`、`aiworkbench`、`aigateway` |
| 修图暗房、像素处理、数据集私有图片版本 | `internal/darkroom`、`imageedit`、`datasetimages` |

`cmd/ldos-backend` 装配全部模块。抓取完成后登记图库并挂入数据集；审核、图库和导出共享安全文件入口与来源锁。关闭服务时先取消并等待采集任务结束，随后才关闭数据库。数据集阶段的完成回调、caption 缓存代次及模型环境更新均接入同一生命周期。

同一 owner 只获得一个代理租约。搜索与发现使用 `prefer` 时，有可用节点就使用代理，没有节点则直连；`required` 不回退直连。请求只检查 URL 格式，不执行额外的 DNS 预检。搜索保持来源顺序、别名扩搜和响应预算；显式凭据仍受允许目录限制。

X/EH 通过 Chromium CDP 或 Firefox WebDriver BiDi 导出 Cookie；Pixiv 的 PKCE 和授权码交换由 Go 完成。取消登录后不写回凭据，重置浏览器资料保留已导出的凭据。授权代理独立于任务代理池，返回值隐藏密码与 Token。

自动检测保留 Chrome、Chromium、Edge 的原有优先级，之后尝试 `firefox`、`firefox-esr`。同时安装多个浏览器时，可在现有 `auth.chrome_executable` 配置项指定 Firefox 的可执行路径（如 `/usr/bin/firefox`）。Firefox 需支持 WebDriver BiDi，无需安装 geckodriver；登录使用项目专属资料，不读取个人 Firefox 配置。实际浏览器名称见 `GET /api/v1/auth/browser`。

## 配置与数据

配置入口为 `gallery-dl-backend/config.json`。runtime、SQLite、图库和模型目录相对配置文件解析。一个 runtime 同时只应由一个后端使用。

## 构建与运行

需要 Go 1.26+；桌面工程使用其 `go.mod` 指定的工具链。从仓库根目录执行：

```sh
cd backend
go build -trimpath -o build/ldos-backend ./cmd/ldos-backend
./build/ldos-backend --config ../gallery-dl-backend/config.json
```

首次从源码运行，在仓库根目录用 `./scripts/setup-linux.sh --device cpu` 生成配置、构建后端并准备模型环境；之后用 `./scripts/run.sh` 启动，或用 `./scripts/doctor.sh --json` 检查环境。

`/healthz` 表示进程可响应，`/readyz` 根据数据库、调度器、代理与配置启用的模型报告实际就绪状态。原生 `/openapi.json`、`/docs` 和 `/redoc` 可用于检查接口。

模型环境使用 `requirements-dedup-*.txt`。桌面端见[构建与运行](../docs/development.md#构建与运行)。

## 验证

```sh
cd backend
go test -race -timeout 5m ./...
go vet ./...
go build ./cmd/ldos-backend
```

测试使用临时数据库、假执行器/CDP 和本地 HTTP/TLS 服务，不启动浏览器或窗口，不读取用户 runtime。集成回归覆盖 OpenAPI 路由挂载、抓取→图库→数据集、审核回收/恢复与重扫、205 张图片的阶段审核、caption 撤销恢复 BOM、代理执行、任务取消和父管道退出。`scripts/smoke-linux-service.sh` 额外启动实际 Go 二进制检查健康与模型就绪状态。

测试通过不代替真实站点登录、真实模型效果或桌面 GUI 人工验收；这些验证不在无窗口回归中执行。
