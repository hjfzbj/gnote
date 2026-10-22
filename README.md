# Notes

自托管的个人笔记软件：单文件原生二进制，前端产物在构建期嵌入（11.1），数据全部落在一个 SQLite 库里。

当前处于 **M2 后端 API** 阶段（15.4）。M1 数据层四个子阶段（M1.0 迁移框架 / M1.1 建库与连接池 / M1.2 全文检索 / M1.3 基准脚本）**已全部完成并准出**。M0 技术验证已准出（2.5 的 15 项赌注，唯一遗留项是"目标机 HTTPS 下载"，须在**实际部署机器**上完成，开发机不算）；**M1.0 迁移框架（8.4）、M1.1 建库与连接池（7.1–7.4、8.1–8.3）、M1.2 全文检索（5.4.4 查询端 + 5.4.5 索引开关）、M1.3 基准脚本（9.6）均已完成**。

**M1.0 / M1.1 已落地的内容**（口径见方案书第 7、8 章）：16 张表 + `notes_fts` 与三个带 `fts_enabled` 开关的触发器（`001_init.sql`）、22 个索引（`002_indexes.sql`）、19 项 preferences 默认值（`003_preferences.sql`）；主池 + 任务池双连接池、`BEGIN IMMEDIATE` 写事务封装（含 panic 与 COMMIT 失败回滚）、五项 PRAGMA 断言（`synchronous=FULL`，按 8.2 而非 8.1.1 示例的 NORMAL）、连接级 `cjk_bigram` 注册 + 双池启动自检、迁移前自动备份与 `quick_check`、`wal_checkpoint(TRUNCATE)` 空闲 30 min 折叠 WAL。

**尚未接线**：`OpenWithMigrations` 目前只被数据层自身使用，**M2.0（11.4 运行与配置）才把它接进启动流程**；`cmd/server/main.go` 仍是 M0 的占位入口（`net/http` + SPA 回退）。

**M1.2 已落地的内容**（口径见方案书 5.4.4 / 5.4.5 / 8.3）：`internal/services/searchService.go` 的 `BuildMatchExpr`（查询串预处理七条规则，其中第 7 条按【M0 实测修正】把引号短语在 Go 侧展开为相邻 bigram 的 AND，**不是**交给 FTS5 原生短语查询）；`internal/db/fts.go` 的 `fts_enabled` 开关与 `rebuild` 原语，含 `WithFTSOff` —— 把 5.4.5 的"关→插入→rebuild→恢复"四步收成一个调用，**恢复由 defer 保证，调用方没有机会忘记**（不恢复＝此后所有保存都不再进 FTS，属静默数据丢失）。

> `scripts/spikes/spikeutil/matchexpr.go` 里仍有一份 **M0 烟囱的旧实现**，其第 7 条是修正前的写法。这是刻意的（烟囱须能原样重跑，见 15.3 / 2.4），文件头已标注作废，**严禁复制到生产代码**。

**M1.3 已落地的内容**：`scripts/bench/`（9.6 基准脚本入库）。入口是 `node scripts/bench/run.mjs`，跑 Go 侧实测程序 `scripts/bench/db` 并汇总成 JSON 报告（`tmp/bench/report.json`，`tmp/` 已被 `.gitignore` 忽略）。9.6 阈值表 11 行拆为 12 项，**每项只有 pass / fail / skipped 三态**：DB 层可测的 7 项实测判定；依赖后续阶段能力的 5 项（冷启动的倒排表、保存的提及扫描、前端首屏 LCP、目标机 HTTPS、离线保存可靠性）**一律标 skipped 并写明归属阶段**，不存在"测不了就算通过"的分支。加 `--strict` 可让 skipped 也判失败（M4.1 全量基准用）。

**M2 第 1 批（M2.0 认证骨架 + M2.1 文件夹与模板）已落地的内容**：`internal/config/`（11.4.2 配置分层）、`internal/apierr/`（3.2 错误码）、`internal/auth/`（bcrypt + HS256 JWT + Cookie）、`internal/middleware/`（鉴权 / CSRF / 登录限流）、`internal/routes/`（路由装配）、`internal/handlers/` 与 `internal/services/` 的认证 / 文件夹 / 模板部分；`cmd/server/main.go` 改为 gin 入口（含优雅退出）。共 **17 个端点**：6.1 的 5 个认证端点、`GET /api/ping`（5.17.2）、6.3 的 7 个文件夹端点与 4 个模板端点，另在首次启动创建 `key='inbox'` 的收件箱系统文件夹（5.2 + 7.4）与四份内置模板（5.15.3）。

> **依赖提示**：本批新增 gin / jwt / crypto / time 四个直接依赖，`go.sum` 校验和需由本地执行一次 `go mod tidy` 生成（沙箱无 Go 工具链）。

**验证步骤**：见 **`docs/M1.0_M1.1_验证步骤.md`**、**`docs/M1.2_验证步骤.md`**、**`docs/M1.3_验证步骤.md`**、**`docs/M2.0_M2.1_验证步骤.md
docs/M2.2_M2.3_M2.7_验证步骤.md`、`docs/M2.4_M2.5_验证步骤.md`**（均为 Windows PowerShell + Linux bash 双平台教程，判据相同；验证程序在 `scripts/verify/`，一条 `go run` 即可；基准入口 `node scripts/bench/run.mjs`。运行时数据落在 `<项目根>/tmp/`，已被 `.gitignore` 忽略）。

## 一、三条置顶提示（11.2.3，按此顺序）

1. **双击 = 前台进程，关掉窗口即停止服务。** 需要长期后台运行请自行配置系统服务（Windows `sc.exe` / 任务计划程序，Linux systemd，macOS launchd），本方案不内置服务注册逻辑。
2. **首次访问请打开 `http://localhost:8080`。**
3. **数据全部在 `./data` 目录**（`DATA_DIR` 默认值，基准是**可执行文件所在目录**，不是工作目录）。备份就是复制这个目录；服务运行中请勿直接复制，用 5.12 的备份功能。

## 二、已知边界（5.17.0，必须事前知道，不得让用户事后才发现）

这三条是"数据可靠性"的边界声明。用户只有**事前**知道才会改用手动备份；事后才知道就是数据丢失事故。

1. **草稿不跨设备。** 草稿存在浏览器 localStorage。离线改了 A 笔记、然后换一台设备打开，看到的是服务端旧内容，**本地草稿不会跟过去**。这是"服务端唯一数据源 + 不做离线优先"（11.6 / 14.4）的直接结论，不是缺陷。
2. **离线期间粘贴 / 拖放的图片会丢失。** 附件上传不进 outbox（5.10.2），二进制无法塞进 localStorage 配额。此路径已做到提前拦截 + 明确告知，但做不到保留图片本身。
3. **关闭页面后没有任何后台能力。** 本系统不引入 Service Worker（14.4），标签页一旦关闭，探活循环、退避计时、重试**全部随之消失**。恢复的唯一途径是下次打开页面时的草稿恢复（5.13 + 5.17.4）。

## 三、多设备同步的已知边界（11.6）

服务端是**唯一权威数据源**，不存在 Joplin / Trilium 那类数据同步问题。

**本系统不支持实时协同编辑**（1.0）。多设备同时编辑由乐观锁（5.2）与冲突弹窗（3.1 / 4.12）处理：后保存者收到 409 并看到服务端最新内容，由**用户**选择保留哪一边。跨设备的一致性靠"下次打开或保存时的 409"保证，这是 1.0 的既定设计，不是缺陷。

**不要误以为能实时同步。** 也不存在 WebSocket 推送（14.7 已排除）。

## 四、数据迁移（11.5）

迁移前先备份，迁移后先校验。顺序不可颠倒——迁移是最容易把"还能用的库"变成"用不了的库"的操作，而它发生在用户主动折腾的时候，此时最需要一份刚验证过的备份。

1. **迁移前先备份**：按 5.12.3 执行一次 `POST /api/backup` 并确认 `lastBackupOk = true`，再动数据目录。
2. **迁移后先校验**：在新机器上确认 `quick_check` 通过。
3. **迁移操作**：复制 `DATA_DIR` 整个目录（含 `notes.db`、`uploads/`），保持 `JWT_SECRET` 不变。恢复备份时**务必删除 `-wal` 与 `-shm` 文件**。
4. **目标位置不得是网络文件系统**：把 `DATA_DIR` 放到 NAS 的 SMB/NFS 挂载点上，WAL 的并发语义不成立，损坏只是时间问题。启动时已有检测并阻断（5.12.5）。

## 五、构建与运行（13 章 / 15.3）

构建顺序不可颠倒：`npm run build` 必须先于 `go build`（`//go:embed` 在编译期读目录，缺 `web/dist` 则编译直接失败）。`make build-local` / `make build` / `scripts/build.sh` 已内置 13.1.4 的兜底两步（建目录 + 写占位 `index.html`），Windows 用原始命令时需自行先建 `web/dist`。

```bash
# Linux / macOS
make build-local            # 只编本机平台（日常开发与验收用）
make build                  # 六平台交叉编译（仅发布用，11.2.2）
sh scripts/build.sh         # 无 make 时的等价入口

# Windows（默认没有 make，用原始命令，15.3.2）
npm ci --prefix web
npm run build --prefix web
set CGO_ENABLED=0
go build -ldflags="-s -w" -o notes-server.exe ./cmd/server
```

新机器恢复依赖：`go mod download` 与 `cd web && npm ci`（注意是 `ci` 不是 `install`，后者会按 `^` 解析并改动 lock，见 13.1.1）。

## 六、跑 M0 烟囱测试（2.5）

```bash
node scripts/spikes/run-all.mjs          # 全部 Go 侧 + Vite 8 烟囱（2.5，退出码即凭证）
node scripts/spikes/verify-versions.mjs  # 2.4 版本核验（只取数，无通过/失败）
npm test --prefix web                    # markdown-it 插件渲染（2.5 #4/#5/#6）
golangci-lint run ./...                  # 2.5「Go 1.27.1」赌注要求的工具链可得性
```

当前结果：**7 / 7 烟囱套件通过**（DSN-PRAGMA 11/11、JSON 3/3、tokenizer 17/17、跨池并发 7/7、FTS 性能 3/3、中文短语召回 21/21、Vite 14/14），web 测试 13/13，`golangci-lint` 0 issues。

**未完成项**：目标机 HTTPS 下载（2.5）是手工项，必须在**实际部署的机器上**执行，不是开发机。

## 七、目录结构

见方案书第十三章。要点：

- `cmd/server/` 入口（tzdata、CLI 子命令、启动自检）
- `web/embed.go` **`//go:embed all:dist` 落在这里，不在 `cmd/server/main.go`** —— 原因见下节第七条
- `internal/` 后端（config / middleware / routes / handlers / services / db / jobs / shared）
- `web/` 前端（Vite root 是 `web/`，产物 `web/dist`）
- `shared/` 前后端共用的口径真源（`types.ts` / `count.ts` / `keys.ts`，12 章手动同步）
- `scripts/spikes/` M0 一次性烟囱、`scripts/bench/` 性能基准、`scripts/acceptance/` 黑盒验收

## 八、M0 实测结论（2.5 回填，详见方案书 2.5 表）

已完成并回填的关键结论：

- **ncruces/go-sqlite3（WASM 版 SQLite）通过**：5,000 篇全量建索引 5.7 s（阈值 45 s）、20 组查询 P95 117.6 ms（阈值 150 ms）、1 万行列表面查询 P95 6.8 ms（阈值 50 ms）。
- **FTS5 自定义 tokenizer 注册通过**，但实现上有一条**必须遵守**的硬约束：逐字 bigram 的字节区间天然重叠，除首个 token 外必须带 `TOKEN_COLOCATED`，否则 FTS5 会静默丢弃除最后两个以外的全部 token（不报错、`integrity-check` 也照常通过）。
- **Vite 8（Rolldown）通过**，但 2.3 的分片写法需修正：给"仅被动态 import 的依赖"指定命名分组，会把它们变成入口的静态 chunk 并写进 `index.html` 的 `modulepreload`，首屏实测多出约 1.1 MB gzip。改为只给静态 vendor 分组后首屏为 129.6 KB gzip（入口静态闭包 = index 24.5 + vue-vendor 22.9 + md-vendor 81.8 + runtime 0.4）。`cm6-vendor` 组当前是空转的：M0 的 `App.vue` 只是占位、尚未引入编辑器，M3 接入 CodeMirror 6 后该组才会产出 chunk。
- 另两处设计层缺陷已在烟囱中暴露并修正：`notes_fts` 的 `aliases` 必须是 `notes` 的真实列（否则 5.4.5 的 `rebuild` 报 `no such column`）；`@mdit/plugin-tasklist` 0.22.x 不支持 markdown-it 15（peer 只到 ^14.1.0）。
- **`//go:embed` 的位置与方案书 11.1 的字面写法不同，必须按此实现**：13 章的目录树把入口放在 `cmd/server/main.go`，而 `//go:embed` 的模式是**相对所在包目录**解析、且**不允许 `..`**。照字面把 `//go:embed all:web/dist` 写进 `cmd/server/main.go`，编译器会去找 `cmd/server/web/dist` 并直接失败（`pattern all:web/dist: no matching files found`）。故 embed 下沉到 `web` 包（`//go:embed all:dist`），`cmd/server` 通过 `import "notes/web"` 取用。嵌入的仍是 `web/dist`，11.1 的"二进制自包含"语义不变，13.1.4 的兜底两步也仍然适用。
- **构建期硬约束已实测**：`web/dist` 缺失时 `go build` 立刻失败（不是运行时才报错），与 13.1.4 描述一致；`mkdir -p web/dist` + 占位 `index.html` 两步兜底后编译通过。六平台交叉编译（11.2）在 `CGO_ENABLED=0` 下全部产出，本机二进制 10.6 MB（`-ldflags="-s -w"`）。
- **构建必须零警告**，两处为此调整：① Vite 8 的 `advancedChunks` 已改名 `codeSplitting`（否则打印 deprecation）；② mermaid 的异步 chunk 为 662 kB，超过默认 500 kB 阈值会报警，故 `build.chunkSizeWarningLimit` 抬到 700。**首屏体积的真正闸门不是这个阈值**，而是烟囱脚本读 `manifest.json` 算入口静态闭包并断言 gzip < 250 KB（实测 129.6 KB），阈值只兜"异步块异常膨胀"一类回归，不是静音。
- **产物里有两个 katex chunk，属预期、不要去 dedupe**：我们锁的是 `katex@0.18.11`，mermaid 自带 `katex@0.16.47`（其 `dependencies` 写死 `^0.16.47`）。两者大版本不同，放进 `resolve.dedupe` 会破坏 mermaid。它们都是异步 chunk，不影响首屏。
- **中文短语召回 20/20 = 100%**（阈值 90%），5.4.4 第 2/3/4/6 条的查询串改写规则已实现并验证（`spikeutil.BuildMatchExpr`）。但**顺带测出 5.4.4 第 7 条不成立**：带引号的短语交给 FTS5 原生短语查询时，正序 `"笔记软件"` 与逆序 `"软件笔记"` 在只含「笔记软件」的文档上**都命中第 1 名**——因为 `TOKEN_COLOCATED` 让同段 bigram 共享 position，短语查询退化为 AND，不表达"相邻同序"。方案书已修正为：引号短语在 Go 侧按相邻 bigram 展开为 AND 组合。
- **`golangci-lint` 配置必须写 `version: "2"`**：当前 latest 是 v2.14.0，它拒绝无 version 字段的 v1 格式（报 `unsupported version of the configuration: ""`），且 v1 的 `run.skip-dirs` / `issues.exclude-rules` 已改为 `linters.exclusions.*`。本仓库 `.golangci.yml` 已按 v2 落地并跑到 0 issues。
