-- 005_note_position.sql —— 手动排序：notes.position（第三十九轮）
--
-- 背景（用户第三十八轮提问"列表里能不能把某篇上移/下移"，第三十九轮裁定"做，
-- 全局任意列表可拖"）：
--
--   行业两派：① 查询结果型（Evernote / Bear / Apple Notes / Joplin）——第二栏是
--   筛选 + 分页的**结果**，顺序由排序键决定，不支持手动拖动；② 组织即列表型
--   （OneNote 页面 / Google Keep / Obsidian 文件树 / Notion 数据库）——列表本身
--   就是组织结构，支持手动排序。本项目第二栏属第①派的形态，但用户明确要求第②派
--   的能力，故落地手动排序，且口径取**全局一条序**：
--
--   · 为什么是全局一条序而不是"每个文件夹一条"：同一篇笔记在"全部笔记"与"工作"
--     文件夹里必须是同一个相对位置。per-folder position 会让"移动文件夹"这个动作
--     不得不重排位置（且两个列表对同一篇给出不同顺序，用户无法预测）；
--   · 每个列表视图（全部 / 文件夹 / 标签 / 收藏 / 归档）都是这条全局序的**过滤
--     视图**。在标签视图里把一篇拖到最前，它在全局序上落在"该标签内前一篇"与
--     "后一篇"之间 —— 这正是"排到这个列表最前"的自然语义；
--   · 置顶仍前置（设计书 1673–1686：置顶是**排序优先级**，覆盖一切排序键），
--     置顶段内部也按 position 排；
--   · 每日笔记列表**不参与**（SortDaily 按日期，日期即身份，第 38 轮口径）。
--
-- 数值方案：整数 + 1000 间隔。插入取两邻中点；间隔耗尽（差 < 2）时对
-- [prev, next] 窗口做一次局部重排（ services/noteReorder.go ）。
-- 初始值用 `id * 1000`：id 唯一且单调，天然有序、间隔均匀，且**一行 UPDATE
-- 完成** —— 若用 COUNT(*) 相关子查询是 O(n²)，1 万篇的库迁移要跑一亿次计数。

ALTER TABLE notes ADD COLUMN position INTEGER NOT NULL DEFAULT 0;

UPDATE notes SET position = id * 1000;

-- MAX(position) 走索引：每次新建都要"当前最大值 + 1000"（见 services/noteWrite.go）。
-- 不带部分索引条件：彻底删除后的行不占位置，但 MAX 仍要能扫到它们上方的最大值，
-- 用全量索引最直白（position 是单调增长列，这棵树很瘦）。
CREATE INDEX idx_notes_position ON notes(position);

-- 手动序列表专用：ORDER BY is_pinned DESC, position, id **全索引满足，零临时排序**。
--   · is_archived 打头：列表恒带 is_archived = 0/1（5.2.1），等值后索引内即有序；
--   · is_pinned DESC 作为第二键：与 ORDER BY 首键同向，置顶段不必单独排序；
--   · 部分索引 WHERE deleted_at IS NULL：列表恒带该条件，与 idx_notes_trash 同族。
-- 设计容量（9.1：常态 1 万、上限 5 万）内这棵树的写入放大可忽略。
CREATE INDEX idx_notes_manual ON notes(is_archived, is_pinned DESC, position, id)
  WHERE deleted_at IS NULL;
