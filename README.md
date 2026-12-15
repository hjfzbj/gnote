# Notes

![version](https://img.shields.io/badge/version-1.0.0--rc.1-blue)
![channel](https://img.shields.io/badge/channel-RC-orange)
![stack](https://img.shields.io/badge/Go%201.27%20%2B%20Vue%203%20%2B%20SQLite-informational)

> 自托管的个人笔记软件。**单用户、本地优先、内容为王**：笔记、附件与全文索引
> 全部保存在你自己的设备上，不依赖任何第三方服务，也没有账号体系。

Notes 是一个把前端产物在构建期嵌入单文件服务端二进制的笔记应用。它用
SQLite（WAL + FTS5）做存储与检索，用 CodeMirror 6 做编辑，支持 GFM 全语法、
Mermaid、KaTeX、双向链接、版本历史、导入导出与六套主题。

> **当前为预览版 `1.0.0-rc.3`（Release Candidate）**。版本号规则见
> [版本与发布](#-版本与发布)，更新记录见 [CHANGELOG.md](CHANGELOG.md)。

---

## ✨ 特性

- **编辑** — CodeMirror 6 源码编辑 + 实时预览；GFM（表格、任务列表、脚注、删除线、
  自动链接）、GitHub 风格告警块、Mermaid 流程图、KaTeX 公式、代码高亮（Shiki 双主题）、
  大纲跳转与滚动高亮、实时字词统计。
- **附件** — 本地图片 / PDF / 文本粘贴、拖放、工具栏上传；50 MB 流式上限、SHA-256
  去重、孤儿回收与 30 天宽限期；正文删除即释放引用，历史版本仍引用则保留文件。
- **组织** — 多层文件夹、标签（含颜色）、置顶、收藏、归档、回收站、每日笔记、
  `[[双向链接]]`、关系图谱、命令面板与全局快捷键。
- **检索** — SQLite FTS5 + 自研 `cjk_bigram` 中文分词器（索引侧与查询侧同源改写），
  BM25 相关性排序、标题 / 全文两种范围、文件夹与标签过滤、服务端纯文本高亮偏移。
- **数据安全** — 乐观锁 + 409 冲突弹窗、版本历史（保存前自动快照、差异与全文对比、
  回滚本身也留快照因此可撤销；保留策略按设置实时渲染）、离线草稿与
  待发队列双落盘、断线重连退避、只读降级态、目录级备份与完整性校验。
- **导入导出** — Markdown / ZIP 批量导入（`source`、`assetPolicy`、`cleanup`、
  `inlineTags`、`frontmatter`、`folderId` 等选项）；`archive` / `portable` 两种导出包、
  九种范围、单篇 DOCX / PDF；附件随包迁移且支持跨笔记引用。
- **外观** — 6 套主题（浅色 3 / 深色 3）、跟随系统、字号 / 字体 / 行距 / 行宽偏好、
  响应式布局与容器查询。
- **安全** — bcrypt 口令、HS256 JWT（HttpOnly Cookie）、CSRF、登录限流、
  CSP nonce、SSRF 逐跳复验、上传 MIME 白名单与魔数校验。

---

## 🚀 快速开始

### 环境要求

| 依赖 | 版本 | 说明 |
| --- | --- | --- |
| Go | 1.27+ | 服务端（含 `//go:embed` 打包前端产物） |
| Node.js | 20.19+ 或 22.12+ | 前端构建（Vite 8 要求） |
| npm | 随 Node 发行 | 使用 `npm ci` 保证 lockfile 一致 |
| 浏览器 | Chrome / Edge / Safari / Firefox 近两个大版本 | 需支持 ES 模块与 `crypto.randomUUID` |

> 无需单独安装数据库：SQLite 由 Go 驱动内置，数据文件由程序自行创建。

### 从源码运行

**构建顺序不可颠倒**：`web/dist` 必须在 Go 编译前生成，否则 `//go:embed` 会直接失败。

```bash
# 1) 安装依赖并构建前端
cd web
npm ci
npm run build
cd ..

# 2) 启动服务（数据目录固定到项目根下的 data/）
go run ./cmd/server -data-dir ./data
```

Windows 下若使用绝对路径：

```powershell
go run ./cmd/server -data-dir D:\trae_project\gnote\data
```

打开 <http://localhost:8080>，首次访问会引导设置管理员密码。设置完成后该入口永久关闭。

> 本机 HTTP 访问需要 `COOKIE_SECURE=false`（自动生成的配置模板已默认该值）。
> 通过 HTTPS 部署时请改为 `true`。

### 发布包（预览版）

解压后双击 `start.bat`（Windows）或在终端执行 `./start.sh`（Linux / macOS），
再打开 <http://localhost:8080>。发布包内的 `README.txt` 是面向部署者的简明说明。

---

## ⚙️ 配置

默认零配置即可启动。可选项写在与可执行文件同目录的 `notes-server.env`
（首次启动自动生成，模板见 [`notes-server.env.example`](notes-server.env.example)）：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `DATA_DIR` | `./data` | 数据库、附件、密钥与备份的根目录 |
| `PORT` | `8080` | HTTP 监听端口 |
| `COOKIE_SECURE` | `false` | 本机 HTTP 必须为 `false`；HTTPS 部署改为 `true` |
| `JWT_SECRET` | 空 | 留空则首次启动生成 32 字节随机串并落盘 |
| `ADMIN_INITIAL_PASSWORD` | 空 | 留空则走网页首次设置流程 |

配置文件是 `KEY=VALUE` 纯文本，不支持行尾注释、引号包裹与转义。

---

## 📦 常用命令

| 命令 | 作用 |
| --- | --- |
| `npm run dev` | 前端开发服务器（`web/` 目录内执行） |
| `npm run build` | 构建前端到 `web/dist` |
| `npm run typecheck` | `vue-tsc --noEmit` 类型检查 |
| `npm run test` | Vitest 前端单元测试 |
| `go vet ./...` | Go 静态检查 |
| `go test ./... -count=1` | Go 全量单元测试 |
| `make build-local` | 构建本机平台单文件二进制 |
| `make build` | 六平台交叉编译（仅发布用） |
| `notes-server restore --from <zip\|目录>` | 停服状态下从备份还原（可回滚） |
| `notes-server reset-password '<新密码>'` | 重置管理员口令，所有设备下线 |
| `node scripts/verify/m34sup/check_p.mjs` | 全量静态判据 |
| `node scripts/spikes/run-all.mjs` | M0 技术烟囱套件 |
| `node scripts/bench/run.mjs` | DB 层性能基准 |

> 前端命令请在 `web/` 目录内执行（Vitest 依赖该目录下的 `vite.config.ts`）。
> 日常开发不需要构建生产部署二进制，`go run` 即可。

---

## 🗂 目录结构

```text
.
├── cmd/server/             # 服务入口：配置、CLI 子命令、定时任务、优雅退出
├── internal/
│   ├── config/             # 配置分层与首次启动模板
│   ├── db/                 # 迁移、连接池、FTS5、cjk_bigram 分词器
│   ├── handlers/           # HTTP 编排层
│   ├── services/           # 业务逻辑（笔记、附件、导入导出、备份、搜索…）
│   ├── middleware/         # 鉴权 / CSRF / 限流 / CSP / 只读降级
│   └── version/            # 应用版本号唯一真源（SemVer）
├── web/                    # Vue 3 + Vite 前端（产物由 Go 嵌入）
│   ├── src/styles/tokens.css   # 设计令牌与 6 套主题（唯一真源）
│   └── dist/                   # 构建产物（不入库）
├── shared/                 # 前后端共用的类型与口径真源
├── scripts/                # 验证判据、性能基准、构建脚本
├── docs/                   # 分阶段验证步骤
├── 笔记软件设计方案书v69.md   # 完整设计规格
└── CHANGELOG.md            # 版本更新记录
```

---

## 🔍 核心能力

### 搜索

FTS5 默认的 `unicode61` 对连续汉字不切词，中文子串检索会退化成整段匹配。
本项目改为自定义 `cjk_bigram` 分词器：索引侧把 CJK 段切成相邻二元组并标记
`TOKEN_COLOCATED`，查询侧按同样规则把中文串展开为 bigram 组合，ASCII 词走
原生词匹配，两者之间用 `AND` 连接。排序使用 `bm25(notes_fts, 10.0, 1.0, 5.0)`
（标题权重最高），摘要由 `snippet()` 生成后再由服务端剥离标记、返回纯文本与
码点偏移，前端不拼 HTML。

搜索是**全库检索**：归档笔记会命中并显示「已归档」徽标，回收站笔记始终排除。

### 导入导出

- **导入**：`POST /api/import` 返回 `jobId`，轮询 `GET /api/import/:jobId` 查看进度与报告，
  `DELETE` 可取消。支持 UTF-8 / UTF-16 BOM / GB18030 自动识别、8 MiB 单条目上限、
  YAML Frontmatter 剥离、`![[嵌入]]` 转换、行内 `#tag` 提取、Joplin / Notion / Obsidian
  资源路径归一化。外链下载默认不联网（`assetPolicy=local`），显式 `import` 才下载，
  且逐跳做 SSRF 复验。
- **导出**：`archive` 模式下 `notes/<uid>.md` 严格等于库内 `content`；`portable` 模式只把
  **链接 URL 段**里的附件地址改成 `../attachments/<uid>.<ext>`，代码块示例与裸文本原样
  保留。包内含 `metadata.json`（笔记 / 文件夹 / 标签 / 附件）与 `README.txt`。
  九种范围：`all`、`inbox`、`archived`、`favorite`、`daily`、`folder`、`folders`、`tag`、`ids`。
  整包导出一律排除回收站；`all` / `folder` / `tag` 等范围默认包含归档并保留 `isArchived`。

### 数据可靠性

服务端是唯一权威数据源，多设备并发编辑由乐观锁与 409 冲突弹窗处理，
不做实时协同。回收站保留 30 天后凌晨自动清理，彻底删除时附件、版本历史、
标签关联与全文索引一并释放。

**回收站恢复会回到原位**：删除时记录完整文件夹路径（`["工作","项目A"]`）与
每日笔记归属日期，恢复时逐级查找、缺哪级补哪级。批量删除、删除整个文件夹、
归档笔记、每日笔记走的是同一套记录与恢复逻辑，不存在「单篇能恢复、多选不
能」这种按入口分裂的行为。

### 备份

备份单元是**目录**而不是单个文件，因为附件在 `uploads/` 下、只在数据库里
记录路径：只备份 `.db` 会让恢复后的笔记大面积裂图，比整篇丢失更难发现。

一次备份产出 `backup-<YYYYMMDD-HHmmss>/`：

```text
backup-20261109-040000/
├── notes.db          # VACUUM INTO 产出的自包含快照（无 -wal / -shm 依赖）
├── uploads/          # 附件（同分区优先硬链接，零额外占用；失败退化为复制）
└── manifest.json     # 建立时间、篇数、附件数、schema 版本、校验结果、应用版本
```

- 产出前 `PRAGMA wal_checkpoint(TRUNCATE)`，产出后立刻 `quick_check` +
  `foreign_key_check`；**校验通过才标记 `verified` 并执行轮换**，否则一次失败
  会把最后一个好备份挤掉。
- 轮换只淘汰**已校验**的旧备份；未通过校验的目录最多留最新一份供排查，不占
  保留名额。
- 备份可在设置 →「数据库备份」里查看、手动触发、下载为 zip（含数据库与附件）。
  下载是迁移的前置动作 —— 备份落在服务端目录里，拿不走就等于没有。

---

## 💾 备份恢复与服务器迁移

### 恢复（同一台机器 / 新机器都适用）

```bash
# 1) 停止服务（必须：数据库被占用时替换会失败，WAL 也会打架）
# 2) 从归档或备份目录还原
./notes-server-<平台> restore --from backup-20261109-040000.zip --data-dir ./data

# 3) 启动服务
./notes-server-<平台> -data-dir ./data
```

`restore` 的行为是**可回滚**的，不是"覆盖删除"：

1. 先把来源解包到临时目录（zip 里若带一层 `backup-.../` 会自动下探）；
2. 校验库能打开（`quick_check` + 外键）且 schema 版本不高于本程序 ——
   "用旧程序打开新库"会被明确拒绝，而不是启动后崩在半路；
3. 现有 `notes.db` 与 `uploads/` 只**改名**为 `*.pre-restore-<时间戳>`，不删除；
4. 写入新库与附件，删掉属于旧库的 `-wal` / `-shm`；
5. 打印回滚命令 —— 反悔时先停服，把两个改名的路径 `mv` 回来即可。

不加 `--yes` 只打印将要执行的动作，不动任何文件。

### 迁移到另一台服务器 / 换个挂载点

```bash
# 旧机器
#   设置 →「数据库备份」→ 立即备份 → 下载 zip
# 新机器
./notes-server-<平台> restore --from backup-xxx.zip --data-dir /srv/gnote/data
```

需要知道的四点：

1. **`.jwt-secret` 不在备份里**，它不进数据包（避免密钥随备份外流）。
   还原后各设备需要重新登录一次；也可以在旧机器上把 `DATA_DIR/.jwt-secret`
   一并拷到新机器的同位置，会话就能延续。
2. **附件路径会自动对齐**：数据库里存的是绝对路径，启动时的重定位会把它们
   改指到当前 `DATA_DIR`（幂等）。此前换机器后附件全部 404、磁盘对账永久
   跳过，现在无需手工改库。
3. **不要只拷 `notes.db`**：附件在 `uploads/`，版本历史、标签、偏好都在库里，
   两者必须同批搬。整目录拷贝也完全可行 —— `DATA_DIR` 是自包含的。
4. **不要放在 NAS 的 SMB/NFS 挂载点上**：SQLite WAL 的并发语义不成立，
   启动时已检测并阻断。

> 还原后如果发现某张图片裂了，先看设置 →「附件」里的待清理队列与
> 「附件管理」的丢失标记，再用较早的备份还原 —— 备份是目录级快照，
> 不存在"只恢复了库、没恢复附件"的半成品状态。

---

## 🔐 安全与隐私

- 单一管理员口令（bcrypt），JWT 存于 HttpOnly Cookie，改密后其它设备立即下线。
- 所有非 GET/HEAD 的 `/api/*` 请求需要 CSRF 头；登录限流按远端 IP（不信任代理头）。
- 上传走 MIME 白名单 + 魔数校验，50 MB 上限在流式复制时强制，不落半成品文件。
- 导入外链下载只允许 `http/https` 的 80/443，拒绝私网、回环、链路本地与元数据地址，
  重定向每一跳重新校验。
- 未归类错误统一返回 500 且不回显内部细节；无需鉴权的页面不暴露部署结构信息。

---

## 🧩 版本与发布

**不需要前后端分开的版本号。** 前端产物由 `//go:embed` 编译进同一个二进制，
用户部署的是一个产物、一次升级同时替换前后端。分别维护版本只会产生
「前端 rc.2 + 后端 rc.1」这类无法复现的组合。因此：

- 应用只有**一个**版本号，唯一可写点是 [`internal/version/version.go`](internal/version/version.go)。
- `web/package.json` / `package-lock.json` / `web/public/manifest.json` 中的 version 只是
  私有 npm 包元数据，必须与唯一真源逐字一致（由静态判据校验）。
- `GET /api/version`（需登录）与备份 `manifest.json` 都从唯一真源读取；
  设置 → 「关于」展示当前版本与发布通道。

遵循 [SemVer 2.0.0](https://semver.org/lang/zh-CN/)：

| 阶段 | 动作 | 版本变化 |
| --- | --- | --- |
| RC（当前） | 每修复一个 bug | `1.0.0-rc.1` → `1.0.0-rc.2` → … |
| RC → 正式 | 准出 | `1.0.0-rc.N` → `1.0.0` |
| 正式版 | 每修复一个 bug | `1.0.0` → `1.0.1`（PATCH） |
| 正式版 | 新增向后兼容功能 | `1.0.1` → `1.1.0`（MINOR） |
| 正式版 | 不兼容变更 | `1.1.0` → `2.0.0`（MAJOR） |

> RC 阶段的最小可辨识单位是 `rc.N` 而不是 PATCH：预发布版本按 SemVer 规则
> 不参与补丁号比较，`1.0.0-rc.2` 已经明确表达「比 rc.1 新且含新修复」。
> **每次递增必须同时改四处版本元数据并写一条 CHANGELOG 记录。**

---

## 🧪 测试与验证

```bash
go vet ./...
go test ./... -count=1
cd web && npm run typecheck && npm run build && npm run test && cd ..
node scripts/verify/m34sup/check_p.mjs
```

项目采用「静态判据 + 单测 + 真实 API / 浏览器探针」三层验证：静态判据钉住
架构不变量（如主题槽位完整性、正文改写只落在 URL 段、附件引用单一真源），
功能判据通过真实 HTTP 请求与服务端回读做 A → B → A′ 的状态流转对照。

---

## 🩺 运维与故障排查

### 忘记管理员密码

登录页不提供找回入口（没有邮箱、没有第三方账号）。请在**部署机**上使用服务端的
命令行重置子命令：

```bash
./notes-server-<平台> reset-password '<新密码>'
```

执行后子命令会更新口令哈希、递增 `token_version` 并退出，**不启动 HTTP 服务**；
随后重新启动服务即可用新密码登录。二进制文件名带 `GOOS-GOARCH` 后缀
（如 `notes-server-linux-amd64`、Windows 为 `.exe`），具体名称见发布包。

> 重置前建议先做一次备份。该操作会让所有已登录设备下线。

### 登录成功立刻跳回登录页

本机 HTTP 访问时 `COOKIE_SECURE` 必须为 `false`，否则 Secure Cookie 不会被浏览器
回传。HTTPS 部署时改为 `true`。

### 页面白屏

应用内建离线诊断卡会显示原因、安全上下文、地址与浏览器标识。最常见的原因是
通过 `http://<局域网 IP>` 明文访问 —— 这不属于安全上下文，`crypto.randomUUID`
等 API 不存在，脚本会直接中断。请改用 `localhost` 或启用 HTTPS。

### 数据迁移

见上文 **💾 备份恢复与服务器迁移**。一句话版本：旧机器做一次备份并下载 zip，
新机器停服后 `restore --from 该.zip`，其余交给程序。

> 迁移后若发现"笔记都在、图片全裂"，说明跑的是不含路径重定位的旧版本 ——
> 升级到当前版本再启动一次即自愈（它会把库里的绝对路径改指到新的数据目录）。

---

## ⚠️ 已知边界

- **不做实时协同编辑**，也不引入 CRDT / WebSocket / Service Worker；多设备一致靠
  下次打开或保存时的乐观锁 409 保证。
- **浏览器草稿不跨设备**：草稿在 localStorage，离线改的内容不会同步到另一台设备。
- **离线期间粘贴 / 拖放的图片无法保留**：二进制不能进 localStorage 队列，
  此路径会提前拦截并明确提示。
- 导入时 `srcset` 与 `assetPolicy=keep` 下的参考式资源链接不做本地化，报告会明确告警。
- 前端 `html: false`，原始 `<img>` 标签以源码文本呈现（渲染请改用 Markdown 图片语法）。
- 单篇 DOCX / PDF 导出只嵌入登记为 `image/png`、`image/jpeg`、`image/gif` 的附件；
  webp / avif 等按「未嵌入」降级，不会为读文件白跑一次。

完整规格与「明确不纳入」清单见 [`笔记软件设计方案书v69.md`](笔记软件设计方案书v69.md)
第 1 章与第 14 章。

---

## 🤝 贡献

当前处于发布候选阶段，优先修复缺陷与文档问题。提交前请确保
`go test ./... -count=1`、前端三条命令与 `check_p.mjs` 全量通过，
并在 `CHANGELOG.md` 的「未发布」区补一条记录。

---

## 📄 许可证

预览版阶段尚未指定开源许可证；正式发布时补充。当前按「按现状提供」用于个人
自托管与预览评估。
