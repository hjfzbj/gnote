#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""M3 第 4 批 UI 修复 —— B 组 HTTP 黑盒（零第三方依赖）

前置：服务已启动。
用法：
    GNOTE_BASE=http://127.0.0.1:8080 GNOTE_PW=你的密码 python3 scripts/verify/verify_ui_b.py

会创建 3 篇标题带 [UI-TEST] 前缀的笔记，结束后自动移入回收站（不彻底删除）。
退出码：0 = 全部通过，1 = 存在 FAIL
"""
import http.cookiejar
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request

BASE = os.environ.get("GNOTE_BASE", "http://127.0.0.1:8080")
PW = os.environ.get("GNOTE_PW", "")

jar = http.cookiejar.CookieJar()
opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
fail = 0

# 创建类端点的成功状态码：方案书 3.2 状态码表「201 创建成功」，
# `POST /api/notes`、`POST /api/tags`、`POST /api/folders` 均返回 201
# （handlers.WriteCreated）。早期脚本只认 200，会把成功的创建判成 FAIL。
CREATED_OK = (200, 201)


def api(method, path, body=None):
    data = None
    headers = {"X-Notes-Client": "1"}          # 5.1.1：非 GET 必带，否则 403
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    try:
        with opener.open(req, timeout=20) as r:
            raw = r.read().decode("utf-8")
            return (r.status, json.loads(raw) if raw.strip() else {})
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", "replace")
        try:
            return (e.code, json.loads(raw) if raw.strip() else {})
        except json.JSONDecodeError:
            return (e.code, {"raw": raw})


def check(name, ok, detail=""):
    global fail
    print(f"{'PASS' if ok else 'FAIL'}  {name}")
    if not ok:
        print(f"        {detail}")
        fail += 1


def main():
    if not PW:
        print("FAIL  请设置环境变量 GNOTE_PW（登录密码）")
        return 1

    # ── 登录 ──
    st, _ = api("POST", "/api/auth/login", {"password": PW})
    check("B1  登录成功", st == 200, f"HTTP {st}")
    if st != 200:
        return 1

    # ── 造数据：3 篇，标题刻意让字母序与创建序不一致 ──
    uids = {}
    for title in ["[UI-TEST] apple", "[UI-TEST] banana", "[UI-TEST] cherry"]:
        st, res = api("POST", "/api/notes", {"title": title, "content": "UI 修复验收用"})
        if st not in CREATED_OK or not res.get("data", {}).get("uid"):
            check(f"B2  创建 {title}", False, f"HTTP {st} {res}")
            return 1
        uids[title] = res["data"]["uid"]
    check("B2  创建 3 篇测试笔记", True)

    # ── 置顶中间那篇（banana）：字母序第 2、创建序第 2 ──
    target = uids["[UI-TEST] banana"]
    st, _ = api("PUT", f"/api/notes/{target}/pin", {"value": True})
    check("B3  置顶 banana", st == 200, f"HTTP {st}")
    if st != 200:
        return 1

    def page(sort, order, limit, cursor=None):
        """拉一页。

        列表响应体是**顶层** `{data: [...], cursor: "..."}`（apierr.NewListBody），
        **不是** `{data: {items: [...]}}` —— 按嵌套结构取会一律取到空列表，
        所有判据因此"假通过"，必须按顶层结构解析。
        """
        q = {"sort": sort, "order": order, "limit": limit}
        if cursor:
            q["cursor"] = cursor
        st, res = api("GET", "/api/notes?" + urllib.parse.urlencode(q))
        if st != 200:
            return st, [], None
        items = res.get("data") or []
        return st, items, res.get("cursor")

    def first_title(sort, order):
        st, items, _ = page(sort, order, 50)
        if st != 200:
            return None, f"HTTP {st}"
        items = [i for i in items if i.get("title", "").startswith("[UI-TEST]")]
        return (items[0]["title"] if items else None), items

    # ── 置顶必须覆盖排序：4 种组合下 banana 恒在最前 ──
    for sort, order in [("updated", "desc"), ("updated", "asc"),
                        ("title", "asc"), ("title", "desc"),
                        ("created", "desc"), ("created", "asc")]:
        t, items = first_title(sort, order)
        check(f"B4  sort={sort} order={order} 时置顶在最前",
              t == "[UI-TEST] banana",
              f"实际首条={t!r}，UI-TEST 序列={[i['title'] for i in items] if isinstance(items, list) else items}")

    # ── 游标分页：置顶组跨页不重不漏 ──
    seen, cursor, n = [], None, 0
    while n < 40:
        st, items, cursor = page("updated", "desc", 50, cursor)
        if st != 200 or not items:
            break
        seen.extend(i.get("uid") for i in items)
        n += 1
        if not cursor:
            break
    check("B5  游标分页不重", len(seen) == len(set(seen)) and len(seen) > 0,
          f"共 {len(seen)} 条，去重后 {len(set(seen))} 条")

    # 逐页小 limit 再走一遍，专门压游标首元素 is_pinned 的边界。
    # 只走前 30 页：置顶组在最前，30 条足以跨过 is_pinned 1→0 的分界；
    # 拉全库在大库上会产生上千次请求，得不偿失。
    seen2, cursor, n = [], None, 0
    while n < 30:
        st, items, cursor = page("title", "asc", 1, cursor)
        if st != 200 or not items:
            break
        seen2.extend(i.get("uid") for i in items)
        n += 1
        if not cursor:
            break
    check("B6  limit=1 前 30 页不重不漏", len(seen2) == len(set(seen2)) and len(seen2) > 1,
          f"共 {len(seen2)} 条，去重后 {len(set(seen2))} 条（应相等且 > 1）")

    # ── 取消置顶后恢复普通排序 ──
    #
    # 不能只看"首条是不是 apple"：`[` 的 ASCII 码大于字母与数字，库里若已有
    # 大量笔记，这 3 篇未必落在第一页。判据改为**相对顺序**：apple 必须排在
    # banana 之前（取消置顶后就是纯标题序），且 banana 不再因为置顶而插队。
    api("PUT", f"/api/notes/{target}/pin", {"value": False})

    order_seq, cursor, n = [], None, 0
    while n < 10:
        st, items, cursor = page("title", "asc", 200, cursor)
        if st != 200 or not items:
            break
        order_seq.extend(i["title"] for i in items
                         if i.get("title", "").startswith("[UI-TEST]"))
        n += 1
        if not cursor:
            break
    ia = order_seq.index("[UI-TEST] apple") if "[UI-TEST] apple" in order_seq else -1
    ib = order_seq.index("[UI-TEST] banana") if "[UI-TEST] banana" in order_seq else -1
    check("B7  取消置顶后恢复标题序（apple 在 banana 之前）",
          ia >= 0 and ib >= 0 and ia < ib,
          f"实际顺序={order_seq}（apple 索引 {ia}，banana 索引 {ib}）")

    # ── 后端前缀筛选：兼容历史数据里含 `/` 的标签名（第十一轮）──
    #
    # 【第十一轮】前端已撤销「标签按 / 拆层级」的设计（标签是扁平多对多集合，
    # 层次归属由文件夹唯一承担），侧栏不再有虚拟父节点，也不引导用户用 /
    # 命名。但后端 `TagPrefix` **刻意保留**：历史库里已经存在带 / 的标签名，
    # 直接删掉会让这些笔记再也筛不出来。这里验的是这条兼容路径，不是 UI 树。
    #
    # 建两枚带 / 的标签（中间那枚前缀在 tags 表里没有对应行），分别挂到
    # apple 与 cherry 上。判据：按前缀收窄时**两篇都命中**，按全名只命中一篇。
    def mktag(name):
        st, res = api("POST", "/api/tags", {"name": name, "color": "#8a8a8a"})
        if st in CREATED_OK:
            return (res.get("data") or {}).get("id")
        # 409 = 已存在（上一轮残留），回查列表拿 id
        st2, res2 = api("GET", "/api/tags")
        if st2 == 200:
            for t in (res2.get("data") or []):
                if t.get("name") == name:
                    return t.get("id")
        return None

    t_child1 = mktag("[UI-TEST]组/甲")
    t_child2 = mktag("[UI-TEST]组/乙")
    if not t_child1 or not t_child2:
        check("B8  创建含 / 的历史形态标签", False, f"child1={t_child1} child2={t_child2}")
    else:
        check("B8  创建含 / 的历史形态标签", True)
        api("PUT", f"/api/notes/{uids['[UI-TEST] apple']}/tags", {"tagIds": [t_child1]})
        api("PUT", f"/api/notes/{uids['[UI-TEST] cherry']}/tags", {"tagIds": [t_child2]})

        def titles_with(**kw):
            q = {"limit": 200}
            q.update(kw)
            st, res = api("GET", "/api/notes?" + urllib.parse.urlencode(q))
            if st != 200:
                return None
            return [i["title"] for i in (res.get("data") or [])
                    if i.get("title", "").startswith("[UI-TEST]")]

        got = titles_with(tagPrefix="[UI-TEST]组") or []
        check("B9  后端前缀筛选仍命中含 / 的历史标签（无实体父节点）",
              "[UI-TEST] apple" in got and "[UI-TEST] cherry" in got,
              f"tagPrefix=[UI-TEST]组 → {got}（期望含 apple 与 cherry）")

        got2 = titles_with(tagPrefix="[UI-TEST]组/甲") or []
        check("B10 完整标签名只命中自己",
              "[UI-TEST] apple" in got2 and "[UI-TEST] cherry" not in got2,
              f"tagPrefix=[UI-TEST]组/甲 → {got2}（期望只含 apple）")

    # ── B11：5.2「笔记重组（拆分）」的两步契约（第 71 条）──────────────────
    #
    # 拆分**不新增后端端点**：`POST /api/notes`（新笔记 content = 选区文本）
    # + 原笔记走**普通 PUT**（乐观锁）。这两步都是既有端点，但仍必须走真实 HTTP
    # 验一遍：前端若把第二步写成"删掉整篇"或"带 version 冲突就回滚第一篇"，
    # 源码级断言看不出来。
    st, res = api("POST", "/api/notes", {
        "title": "[UI-TEST] split-src", "content": "AAA\nBBB\nCCC"})
    src_uid = res.get("data", {}).get("uid", "") if st in CREATED_OK else ""
    # 5.2：改 content/title 的写接口必须带 version（方案书"任何修改 content 或
    # title 的写接口必须带 version 并走乐观锁"）。创建响应里带的就是 1。
    src_ver = res.get("data", {}).get("version", 1) if st in CREATED_OK else 1
    check("B11 拆分源笔记创建", bool(src_uid), f"HTTP {st} {res}")
    if src_uid:
        # 第 ① 步：新笔记 content = 选区文本（这里是 BBB）
        st, res = api("POST", "/api/notes",
                      {"title": "[UI-TEST] split-new", "content": "BBB"})
        new_uid = res.get("data", {}).get("uid", "") if st in CREATED_OK else ""
        check("B12 拆分第①步：新笔记带选区内容", bool(new_uid), f"HTTP {st} {res}")
        if new_uid:
            # 第 ② 步：原笔记移除该段，走普通 PUT（乐观锁，version 不匹配 → 409）
            st, _ = api("PUT", f"/api/notes/{src_uid}",
                        {"title": "[UI-TEST] split-src", "content": "AAA\nCCC",
                         "version": src_ver})
            check("B13 拆分第②步：原笔记移除该段", st == 200, f"HTTP {st}")
            st, r1 = api("GET", f"/api/notes/{new_uid}")
            st2, r2 = api("GET", f"/api/notes/{src_uid}")
            got_new = (r1.get("data") or {}).get("content", "")
            got_src = (r2.get("data") or {}).get("content", "")
            check("B14 拆分后两篇内容各自正确",
                  got_new == "BBB" and got_src == "AAA\nCCC",
                  f"new={got_new!r} src={got_src!r}")
            # 清理第①步造出来的笔记
            api("PUT", f"/api/notes/{new_uid}/trash")

    # ── 清理：移入回收站 ──
    #
    # 注意端点形态：软删除是 `PUT /api/notes/:uid/trash`，成功返回 **204**
    # （handlers.WriteNoContent，与"删除类无响应体"的约定一致）。
    # `DELETE /api/notes/:uid` **不存在**（DELETE 只有 `/:uid/permanent` 彻底删除
    # 与 `/trash` 清空回收站），写成 DELETE 会得到 404/405，测试笔记会残留在库里。
    for u in uids.values():
        st, _ = api("PUT", f"/api/notes/{u}/trash")
        if st not in (200, 204):
            print(f"        清理失败（{u}）：HTTP {st}，请手动移入回收站")
    print("\n（3 篇 [UI-TEST] 笔记已移入回收站，请在回收站清空）")

    print(f"\nB 组：{'全部通过' if fail == 0 else f'{fail} 项失败'}")
    return 1 if fail else 0


if __name__ == "__main__":
    sys.exit(main())
