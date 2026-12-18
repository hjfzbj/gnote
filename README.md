# Notes

## 一、功能简介

Notes 是一个**单用户、自托管**的个人笔记软件。前端产物在构建期通过 `//go:embed`
嵌入 Go 服务端，交付物是**一个可执行文件**；数据只落在本机 `DATA_DIR`
（SQLite + 附件目录），不依赖第三方服务，也没有账号体系。

- **编辑**：CodeMirror 6 源码编辑 + 实时预览；GFM 表格、任务列表、脚注、删除线、
  告警块、Mermaid、KaTeX、Shiki 代码高亮；大纲跳转、滚动高亮、字词统计。
- **附件**：图片 / PDF / 文本粘贴、拖放与上传；50 MB 流式上限、SHA-256 去重、
  孤儿回收与宽限期；正文删图释放引用，历史版本仍引用则保留文件。
- **组织**：多层文件夹、彩色标签、置顶、收藏、归档、回收站（恢复回原位）、
  每日笔记、`[[双向链接]]`、关系图谱、命令面板与全局快捷键。
- **检索**：SQLite FTS5 + 自研 `cjk_bigram` 中文分词（索引侧与查询侧同源改写），
  BM25 排序，标题 / 全文两种范围，文件夹 / 标签过滤，服务端返回纯文本与高亮偏移。
- **数据安全**：`version` 乐观锁 + 409 冲突弹窗（可保留我的 / 另存副本 / 放弃我的）；
  版本历史与回滚；草稿 + 待发队列双落盘；目录级备份、完整性校验与可回滚还原。
- **导入导出**：Markdown / ZIP 批量导入（资源策略、语法转换、Frontmatter、
  行内标签、目标文件夹等选项）；`archive` / `portable` 整包导出与单篇 DOCX / PDF。
- **安全**：bcrypt 口令、HS256 JWT（HttpOnly Cookie）、CSRF、登录限流、
  CSP nonce、上传 MIME 白名单与魔数校验、导入外链 SSRF 逐跳复验。

---

## 二、编译方法

### 2.1 环境要求

| 依赖 | 版本 | 用途 |
| --- | --- | --- |
| Go | 1.27.2（以 `go.mod` 为准） | 服务端与前端产物嵌入 |
| Node.js | 20.19+ 或 22.12+ | 前端构建（Vite 8） |
| npm | 随 Node 发行 | 按 `package-lock.json` 安装依赖 |
| GNU Make | 任意近期版本 | `Makefile` 中的统一构建入口 |
| `zip` | 任意近期版本 | `make build` 打包发布压缩档 |

SQLite 由 Go 驱动内置，无需单独安装；编译统一使用 `CGO_ENABLED=0`。

### 2.2 首次准备

```bash
cd web
npm ci
cd ..
```

使用 `npm ci` 而不是 `npm install`，以保证依赖与 `package-lock.json` 完全一致。

### 2.3 日常开发与启动

前端产物 `web/dist` 必须在 Go 编译前存在，否则 `//go:embed all:web/dist`
会直接失败。`Makefile` 已把顺序固定为「先 `npm run build`，再 `go build`」。

#### 2.3.1 本机编译并启动（完整功能）

```bash
# 构建前端 + 编译当前平台单文件二进制 ./notes-server
make build-local

# 启动服务
./notes-server -data-dir ./data -port 8080
```

打开 <http://localhost:8080>，首次访问会引导设置管理员密码（`/setup`），
设置完成后该入口关闭。数据目录、配置模板与密钥都在 `-data-dir` 下。

直接使用 `go run` 调试时，请传**绝对路径**的数据目录：

```bash
go run ./cmd/server -data-dir "$PWD/data" -port 8080
```

原因：`DATA_DIR` 的相对路径以**可执行文件所在目录**为基准，而 `go run`
的二进制位于临时目录，相对路径会导致每次启动都换一个空数据目录。

#### 2.3.2 仅前端开发

```bash
make dev          # 等价于 cd web && npm run dev，启动 Vite 开发服务器
```

该命令只提供前端页面与热更新；需要真实接口时，使用 2.3.1 的 Go 服务端。

#### 2.3.3 修改后重新构建

```bash
make build-local  # 重新构建前端并重编本机二进制
make clean        # 清理 dist/、web/dist 与本地二进制
```

### 2.4 开发测试命令

| 目的 | 命令 |
| --- | --- |
| Go 格式检查 | `gofmt -l .`（应无输出） |
| Go 静态检查 | `go vet ./...` |
| Go 全量测试 | `go test ./... -count=1` |
| Go 竞态测试 | `go test -race ./internal/services -count=1` |
| 前端类型检查 | `cd web && npm run typecheck` |
| 前端单元测试 | `cd web && npm test` |
| 前端生产构建 | `cd web && npm run build` |
| Go + 前端一键测试 | `make test` |
| 全量静态判据 | `node scripts/verify/m34sup/check_p.mjs` |

只跑某一项回归时，可加 `-run`：

```bash
go test ./internal/services -run 'TestStartImportRejectsConcurrent' -count=1
cd web && npx vitest run tests/save-mutex.test.ts
```

提交前至少执行：`gofmt -l .`、`go vet ./...`、`go test ./... -count=1`、
`cd web && npm run typecheck && npm test`。

### 2.5 生产发布产物

```bash
make build
```

该命令依次执行：构建前端 → 交叉编译六个平台 → 逐平台打包 ZIP。产物全部在
`dist/`：

```text
dist/
├── notes-server-windows-amd64.zip
├── notes-server-windows-arm64.zip
├── notes-server-linux-amd64.zip
├── notes-server-linux-arm64.zip
├── notes-server-darwin-amd64.zip
└── notes-server-darwin-arm64.zip
```

每个 ZIP 都包含：对应平台二进制、`start.bat`、`start.sh`、`README.txt`、
`notes-server.env.example`。交付用户时**按平台分发对应 ZIP 即可**，无需交付
源码、Node 或数据库。

#### 2.5.1 用户侧启动

```bash
# Linux / macOS
unzip notes-server-linux-amd64.zip -d notes-server
cd notes-server
chmod +x start.sh
./start.sh
```

Windows 解压后双击 `start.bat`。随后打开 <http://localhost:8080> 完成
`/setup` 初始化；数据默认在程序同目录的 `./data`。

#### 2.5.2 配置

首次启动会在可执行文件旁生成 `notes-server.env`。优先级为
**命令行参数 > 环境变量 > 配置文件 > 内置默认值**。常用项：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `DATA_DIR` | `./data` | 数据库、附件、备份与密钥的根目录 |
| `PORT` | `8080` | HTTP 监听端口 |
| `COOKIE_SECURE` | `true`（模板默认 `false`） | 本机 HTTP 必须为 `false`；HTTPS 部署改为 `true` |
| `JWT_SECRET` | 空 | 留空则首次启动自动生成并落盘 |
| `ADMIN_INITIAL_PASSWORD` | 空 | 留空则走网页 `/setup` 首次设置 |

#### 2.5.3 升级与维护命令

升级：停止服务 → 先做一次备份 → 替换为新平台二进制（保留原 `DATA_DIR`）→ 重新启动。

```bash
# 重置管理员密码（不启动 HTTP 服务，执行后直接退出）
./notes-server-<os>-<arch> reset-password '<新密码>'

# 停服状态下从备份 ZIP / 目录还原（不加 --yes 只打印将执行的动作）
./notes-server-<os>-<arch> restore --from backup-xxx.zip --data-dir ./data --yes
```
