// Command m32 是第 2 批（M3.2 列表与筛选 + M3.4 渲染管线）的黑盒验证程序。
//
// 用法：go run ./scripts/verify/m32
//
// 按项目纪律"只做黑盒验收、禁止新增白盒测试代码"，断言全部通过
//
//	· **真实 HTTP**：打 routes.New 装配出来的 gin 引擎（与生产同一条装配路径）；
//	· **独立读取源码**：前端没有可被 Go import 的形态，只能读源文件判定约定。
//
// 源码级判定只用于"前端约定"，且每条都在注释里写明**它防的是什么**——
// 读源码做断言最容易退化成"字符串在不在"，那样改坏实现也能通过。
//
// **无法自动化、已标注为手工项**（见 docs/M3.2_验证步骤.md）：
// 视觉呈现、真机滚动、ResizeObserver 实际触发、Shiki/Mermaid 的懒加载产物。
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing/fstest"
	"time"

	"notes/internal/config"
	"notes/internal/db"
	"notes/internal/routes"
	"notes/internal/services"
)

var (
	total  int
	failed int
)

func main() {
	if err := run(); err != nil {
		fmt.Println("运行失败:", err)
		os.Exit(1)
	}
	if failed > 0 {
		fmt.Printf("\n共 %d 条判定，%d 条不符合期望\n", total, failed)
		os.Exit(1)
	}
	fmt.Printf("\n共 %d 条判定，0 条失败\n", total)
	fmt.Println("结论：M3.2/M3.4 通过 —— 列表契约 / 渲染管线约定 / 列表视图约定 全部符合方案书")
}

// ── 断言工具 ─────────────────────────────────────────────────────────

func check(ok bool, name, detail string) {
	total++
	if ok {
		fmt.Printf("  %-64s OK\n", name)
		return
	}
	failed++
	fmt.Printf("  %-64s ✗ %s\n", name, detail)
}

func readFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// ── 夹具 ─────────────────────────────────────────────────────────────

type fixture struct {
	c    *http.Client
	base string
	tok  string
	db   *sql.DB
}

type resp struct {
	Status int
	Body   []byte
	Header http.Header
	Cookie string
}

func do(c *http.Client, method, u, body, cookie string) (*resp, error) {
	var r io.Reader
	if body != "" {
		r = bytes.NewBufferString(body)
	}
	req, err := http.NewRequest(method, u, r)
	if err != nil {
		return nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", "auth_token="+cookie)
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("X-Notes-Client", "1")
	}
	return send(c, req)
}

func send(c *http.Client, req *http.Request) (*resp, error) {
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	out := &resp{Status: res.StatusCode, Body: b, Header: res.Header}
	for _, ck := range res.Cookies() {
		if ck.Name == "auth_token" {
			out.Cookie = ck.Value
			break
		}
	}
	return out, nil
}

func fget(f *fixture, path string) (*resp, error) {
	return do(f.c, http.MethodGet, f.base+path, "", f.tok)
}

func fpost(f *fixture, path, body string) (*resp, error) {
	return do(f.c, http.MethodPost, f.base+path, body, f.tok)
}

func fput(f *fixture, path, body string) (*resp, error) {
	return do(f.c, http.MethodPut, f.base+path, body, f.tok)
}

// ── 运行 ─────────────────────────────────────────────────────────────

func run() error {
	dir, err := os.MkdirTemp("", "gnote-m32-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	root, err := repoRoot()
	if err != nil {
		return err
	}

	ctx := context.Background()
	store, err := db.OpenWithMigrations(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	now := services.NowISO()
	if err := services.EnsureBuiltinTemplates(ctx, store.DB, now); err != nil {
		return err
	}
	if _, err := services.EnsureInboxFolder(ctx, store.DB, now); err != nil {
		return err
	}
	if err := services.RebuildMentionIndex(ctx, store.DB); err != nil {
		return err
	}

	cfg, err := config.Load("", dir)
	if err != nil {
		return err
	}
	dist := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html></html>")}}
	engine := routes.New(routes.Deps{DB: store.DB, Secret: cfg.JWTSecret, Cfg: cfg, Dist: dist})
	srv := httptest.NewServer(engine)
	defer srv.Close()

	c := &http.Client{Timeout: 120 * time.Second}
	if r, err := do(c, http.MethodPost, srv.URL+"/api/auth/setup", `{"password":"m32-pass"}`, ""); err != nil {
		return err
	} else if r.Status != 201 && r.Status != 409 {
		return fmt.Errorf("setup 失败: status=%d", r.Status)
	}
	lr, err := do(c, http.MethodPost, srv.URL+"/api/auth/login", `{"password":"m32-pass"}`, "")
	if err != nil {
		return err
	}
	if lr.Cookie == "" {
		return fmt.Errorf("登录未拿到 Cookie")
	}
	f := &fixture{c: c, base: srv.URL, tok: lr.Cookie, db: store.DB}

	fmt.Println("=== A. 列表契约（5.2.1，真实 HTTP）===")
	partA(f)
	fmt.Println("\n=== B. 渲染管线约定（5.3 / 5.3.1-5.3.5）===")
	partB(root)
	fmt.Println("\n=== C. 列表视图约定（4.3.2 / 4.10）===")
	partC(root)
	fmt.Println("\n=== D. 前后端列表字段一致性（12 章）===")
	partD(root)
	partE(root)
	partH(root)
	partU(root)
	partQ(root)
	return nil
}

func repoRoot() (string, error) {
	d, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d, nil
		}
		p := filepath.Dir(d)
		if p == d {
			break
		}
		d = p
	}
	return "", fmt.Errorf("未找到仓库根（go.mod）")
}

// ── A. 列表契约（5.2.1）──────────────────────────────────────────────

type listItem struct {
	ID         int64  `json:"id"`
	UID        string `json:"uid"`
	Title      string `json:"title"`
	Excerpt    string `json:"excerpt"`
	IsPinned   bool   `json:"isPinned"`
	IsFavorite bool   `json:"isFavorite"`
	IsArchived bool   `json:"isArchived"`
	Icon       string `json:"icon"`
	Cover      string `json:"cover"`
	Tags       []struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Color string `json:"color"`
	} `json:"tags"`
}

type listBody struct {
	Data   []listItem `json:"data"`
	Cursor string     `json:"cursor"`
}

// unwrapData 取出 3.1 统一成功形态 `{ data, ... }` 里的 data。
//
// 【审查修正 M3.2-R14】此前把**创建类**响应按顶层对象解析（如
// `var v struct{ UID string }`），而 apierr.DataBody 的真实形态是 `{"data":{...}}`
// —— 顶层根本没有 uid / id，解析出来恒为空串 / 0。
//
// 后果比"报红"更坏，是**双向失真**：
//
//	· 正向断言（"列表里有它"）→ 永远匹配不上 → ✗，并在 A1 处 return，
//	  导致 partA 后续 20 余条断言被整段跳过（本次就是这样，A 组只跑了 2 条）；
//	· 反向断言（"它**不在**某个筛选里"）→ 空 uid 的笔记本就不在任何列表里，
//	  断言**成立** → 绿。这是彻头彻尾的假通过，比报红危险得多。
//
// 故这里强制要求 data 存在且非空，解析不出就是失败，不允许静默拿到零值。
// stripGoComments 剥掉行注释与块注释，供"源码里不得出现某写法"类断言使用。
//
// 为什么必须剥：说明沿革的注释里常常**故意写出被禁止的旧写法**（"修复前是 X"）。
// 直接对全文匹配会命中注释，于是实现正确却报红；反过来若为了让它变绿去改实现，
// 就是把对的改成错的。剥注释后匹配才真正落在代码上。
//
// 仅用于匹配，不用于解析：不处理字符串内的 //（本脚本的匹配目标都是
// import('...') 这类不含 // 的写法，且误剥也只会让判据更宽松而非更严，
// 不会出现"漏报被当成通过"的方向性错误）。
func stripComments(src string) string {
	// 块注释
	src = regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(src, "")
	// 行注释
	src = regexp.MustCompile(`(?m)//[^\n]*`).ReplaceAllString(src, "")
	return src
}

func unwrapData(b []byte) (json.RawMessage, error) {
	var v struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	if len(v.Data) == 0 || string(v.Data) == "null" {
		return nil, fmt.Errorf("响应缺少 data 字段：%s", string(b))
	}
	return v.Data, nil
}

func partA(f *fixture) {
	// A1/A2：摘要必须**剥离 Markdown 标记**（5.2.1）。
	//
	// 这是本批最容易被漏掉的一条：substr 之后不清洗，卡片上会直接显示
	// `## 标题` 与 `![](...)`。后端不报任何错，只有肉眼才能发现。
	content := "## 标题行\n\n这是正文 ![图片](x.png) 与 [链接](http://a)"
	r, err := fpost(f, "/api/notes", fmt.Sprintf(`{"title":"摘要用例","content":%q}`, content))
	check(err == nil, "A0 夹具：创建笔记", fmt.Sprintf("err=%v", err))
	if err != nil || r.Status != 201 {
		return
	}
	var created struct {
		UID     string `json:"uid"`
		Version int    `json:"version"`
	}
	// 创建响应是 {"data":{...}}（apierr.DataBody），不是顶层对象。
	cd, cerr := unwrapData(r.Body)
	if cerr != nil {
		check(false, "A0 夹具：解析创建响应", cerr.Error())
		return
	}
	if err := json.Unmarshal(cd, &created); err != nil {
		check(false, "A0 夹具：解析创建响应", err.Error())
		return
	}
	// 空 uid 会让后续所有比对静默失效（详见 unwrapData 注释），必须显式拦住。
	check(created.UID != "", "A0 夹具：创建响应含非空 uid（空 uid 会让后续比对全假）",
		fmt.Sprintf("uid=%q", created.UID))
	if created.UID == "" {
		return
	}

	lr, err := fget(f, "/api/notes?limit=50")
	check(err == nil && lr.Status == 200, "A1 GET /api/notes → 200", fmt.Sprintf("status=%d", statusOf(lr)))
	if err != nil || lr.Status != 200 {
		return
	}
	var body listBody
	if err := json.Unmarshal(lr.Body, &body); err != nil {
		check(false, "A1 解析列表响应", err.Error())
		return
	}
	var target *listItem
	for i := range body.Data {
		if body.Data[i].UID == created.UID {
			target = &body.Data[i]
			break
		}
	}
	check(target != nil, "A1 列表中含刚创建的笔记", "未找到")
	if target == nil {
		return
	}

	check(!strings.Contains(target.Excerpt, "##"),
		"A2 摘要不含 `##` 标题标记（5.2.1 必须清洗）", fmt.Sprintf("excerpt=%q", target.Excerpt))
	check(!strings.Contains(target.Excerpt, "!["),
		"A3 摘要不含 `![` 图片标记（折叠为其文本）", fmt.Sprintf("excerpt=%q", target.Excerpt))
	check(strings.Contains(target.Excerpt, "这是正文"),
		"A4 摘要保留正文文字（清洗不得吃掉内容）", fmt.Sprintf("excerpt=%q", target.Excerpt))
	check(len([]rune(target.Excerpt)) <= 200,
		"A5 摘要 ≤ 200 字符（substr(content,1,200)）", fmt.Sprintf("len=%d", len([]rune(target.Excerpt))))

	// A6/A7：icon / cover 必须在列表里取到（4.3.2 的卡片要用）。
	// 只取这两个 key，不返回整个 metadata —— 后者会显著放大响应体。
	_, err = fput(f, "/api/notes/"+created.UID,
		fmt.Sprintf(`{"title":"摘要用例","content":%q,"metadata":{"icon":"N","cover":"cover-uid-1"},"version":%d}`,
			content, created.Version))
	check(err == nil, "A6 夹具：写入 metadata.icon/cover", fmt.Sprintf("err=%v", err))
	if err == nil {
		lr2, err2 := fget(f, "/api/notes?limit=50")
		check(err2 == nil && lr2.Status == 200, "A6 重新拉取列表", "")
		if err2 == nil {
			var b2 listBody
			if err := json.Unmarshal(lr2.Body, &b2); err == nil {
				var t2 *listItem
				for i := range b2.Data {
					if b2.Data[i].UID == created.UID {
						t2 = &b2.Data[i]
						break
					}
				}
				check(t2 != nil && t2.Icon == "N", "A7 列表项含 icon（4.3.2 卡片要用）",
					fmt.Sprintf("icon=%q", iconOf(t2)))
				check(t2 != nil && t2.Cover == "cover-uid-1", "A7 列表项含 cover（16:9 横幅要用）",
					fmt.Sprintf("cover=%q", coverOf(t2)))
			}
		}
	}

	// A8：列表项**不得**带回整篇正文（5.2.1：只取 substr 的摘要）。
	//
	// 若把 content 塞进列表响应，一页 50 条会放大到数 MB，且前端永远用不到。
	check(!bytes.Contains(lr.Body, []byte(`"content"`)),
		"A8 列表响应不含整篇 content（只回 excerpt）", "发现 content 字段")

	// A9/A10：标签必须**逐页一次批量查询**，禁止 JOIN。
	//
	// 判据不是"有没有标签"，而是**带 3 个标签的笔记在结果里只出现一次**。
	// 用 LEFT JOIN note_tags 会让一篇占 3 行，行值游标随之重复或漏行 ——
	// 这是游标分页最容易踩的坑，且 P95 也能过，只有这个断言抓得住。
	var tagIDs []int64
	for _, name := range []string{"标签甲", "标签乙", "标签丙"} {
		tr, err := fpost(f, "/api/tags", fmt.Sprintf(`{"name":%q,"color":"#ff0000"}`, name))
		if err != nil || tr.Status != 201 {
			check(false, "A9 夹具：创建标签 "+name, fmt.Sprintf("status=%d", statusOf(tr)))
			continue
		}
		var tg struct {
			ID int64 `json:"id"`
		}
		td, terr := unwrapData(tr.Body)
		if terr != nil {
			check(false, "A9 夹具：解析标签响应 "+name, terr.Error())
			continue
		}
		if err := json.Unmarshal(td, &tg); err == nil && tg.ID > 0 {
			tagIDs = append(tagIDs, tg.ID)
		}
	}
	check(len(tagIDs) == 3, "A9 夹具：三个标签创建成功（id 非 0）", fmt.Sprintf("n=%d", len(tagIDs)))
	if len(tagIDs) == 3 {
		idsJSON, _ := json.Marshal(tagIDs)
		ur, err := fput(f, "/api/notes/"+created.UID+"/tags", fmt.Sprintf(`{"tagIds":%s}`, idsJSON))
		check(err == nil && ur.Status == 204, "A9 夹具：给笔记打三个标签",
			fmt.Sprintf("status=%d", statusOf(ur)))

		lr3, err := fget(f, "/api/notes?limit=50")
		check(err == nil && lr3.Status == 200, "A9 重新拉取列表", "")
		if err == nil {
			var b3 listBody
			if err := json.Unmarshal(lr3.Body, &b3); err == nil {
				hits := 0
				var got *listItem
				for i := range b3.Data {
					if b3.Data[i].UID == created.UID {
						hits++
						got = &b3.Data[i]
					}
				}
				// 一条笔记占一行 —— JOIN 会让它占 3 行。
				check(hits == 1, "A10 带 3 个标签的笔记在列表里只出现一次（禁止 JOIN）",
					fmt.Sprintf("出现 %d 次", hits))
				check(got != nil && len(got.Tags) == 3, "A10 标签被归并到该条（3 个）",
					fmt.Sprintf("tags=%d", len(got.Tags)))
			}
		}
	}

	// A11/A12：归档筛选语义（4.10 的 chip 表）。
	// 列表 SQL 恒带 is_archived=0；filter=archived 是唯一能看到归档的入口。
	ar, err := fpost(f, "/api/notes", `{"title":"归档用例","content":"归档"}`)
	check(err == nil && ar.Status == 201, "A11 夹具：创建待归档笔记", fmt.Sprintf("status=%d", statusOf(ar)))
	if err == nil && ar.Status == 201 {
		var ac struct {
			UID string `json:"uid"`
		}
		if ad, aerr := unwrapData(ar.Body); aerr == nil && json.Unmarshal(ad, &ac) == nil && ac.UID != "" {
			_, _ = fput(f, "/api/notes/"+ac.UID+"/archive", `{"archived":true}`)

			all, err := fget(f, "/api/notes?limit=200")
			var inAll bool
			if err == nil {
				var ba listBody
				if err := json.Unmarshal(all.Body, &ba); err == nil {
					for i := range ba.Data {
						if ba.Data[i].UID == ac.UID {
							inAll = true
						}
					}
				}
			}
			check(!inAll, "A11 归档笔记不出现在默认列表（恒带 is_archived=0）", "出现了")

			arch, err := fget(f, "/api/notes?limit=200&filter=archived")
			var inArch bool
			if err == nil && arch.Status == 200 {
				var bb listBody
				if err := json.Unmarshal(arch.Body, &bb); err == nil {
					for i := range bb.Data {
						if bb.Data[i].UID == ac.UID {
							inArch = true
						}
					}
				}
			}
			check(inArch, "A12 filter=archived 能看到归档笔记（唯一入口）",
				fmt.Sprintf("status=%d", statusOf(arch)))
		}
	}

	// A13：limit 上限（3.3 硬上限 200）。
	lim, err := fget(f, "/api/notes?limit=201")
	check(err == nil && lim.Status == 400, "A13 limit=201 → 400（3.3 硬上限 200）",
		fmt.Sprintf("status=%d", statusOf(lim)))

	// A15：收藏 / 置顶筛选**同样不含归档**（4.10 chip 表）。
	//
	// 【审查修正 M3.2-R1】后端 case "favorite" 此前只加 is_favorite = 1，
	// 漏了 is_archived = 0 —— 于是"已归档 + 已收藏"的笔记仍出现在收藏筛选里，
	// 与 4.10 明写的"收藏 / 置顶在全部基础上叠加（同样不含归档）"直接冲突。
	// 后果是用户归档后仍能在收藏里看到它，会以为归档失败了。
	// 该缺陷不报错、分页也正常、P95 也达标，只有这一条断言抓得住。
	fr2, err := fpost(f, "/api/notes", `{"title":"收藏归档用例","content":"x"}`)
	check(err == nil && fr2.Status == 201, "A15 夹具：创建待收藏且待归档的笔记",
		fmt.Sprintf("status=%d", statusOf(fr2)))
	if err == nil && fr2.Status == 201 {
		var fc struct {
			UID string `json:"uid"`
		}
		if fd, ferr := unwrapData(fr2.Body); ferr == nil && json.Unmarshal(fd, &fc) == nil && fc.UID != "" {
			_, _ = fput(f, "/api/notes/"+fc.UID+"/favorite", `{"value":true}`)
			_, _ = fput(f, "/api/notes/"+fc.UID+"/archive", `{"archived":true}`)

			fav, err := fget(f, "/api/notes?limit=200&filter=favorite")
			var inFav bool
			if err == nil && fav.Status == 200 {
				var bfx listBody
				if err := json.Unmarshal(fav.Body, &bfx); err == nil {
					for i := range bfx.Data {
						if bfx.Data[i].UID == fc.UID {
							inFav = true
						}
					}
				}
			}
			check(!inFav, "A15 已归档笔记不出现在收藏筛选（同样不含归档，4.10）", "出现了")
		}
	}

	// A15b：**反向确认** —— 未归档的收藏笔记必须仍在收藏筛选里。
	//
	// 只断言"归档的不出现"是不够的：把它修成"收藏筛选恒空"同样能满足。
	// 配一条反例，才能锁住"排除归档"而不是"排除一切"。
	fr3, err := fpost(f, "/api/notes", `{"title":"仅收藏用例","content":"y"}`)
	check(err == nil && fr3.Status == 201, "A15b 夹具：创建仅收藏的笔记",
		fmt.Sprintf("status=%d", statusOf(fr3)))
	if err == nil && fr3.Status == 201 {
		var fc3 struct {
			UID string `json:"uid"`
		}
		if fd3, ferr3 := unwrapData(fr3.Body); ferr3 == nil && json.Unmarshal(fd3, &fc3) == nil && fc3.UID != "" {
			_, _ = fput(f, "/api/notes/"+fc3.UID+"/favorite", `{"value":true}`)
			fav2, err := fget(f, "/api/notes?limit=200&filter=favorite")
			var inFav2 bool
			if err == nil && fav2.Status == 200 {
				var bfz listBody
				if err := json.Unmarshal(fav2.Body, &bfz); err == nil {
					for i := range bfz.Data {
						if bfz.Data[i].UID == fc3.UID {
							inFav2 = true
						}
					}
				}
			}
			check(inFav2, "A15b 未归档的收藏笔记仍在收藏筛选（反例，防修成恒空）", "没出现")
		}
	}

	// A14：游标分页不重不漏。
	//
	// 判据是"分页结果的 uid 集合 == 全量列表的 uid 集合"，而不是"页数对不对"：
	// 换一种错法（条数够但内容重复）时，只数页数会漏过。
	full, err := fget(f, "/api/notes?limit=200")
	if err == nil && full.Status == 200 {
		var bf listBody
		if err := json.Unmarshal(full.Body, &bf); err == nil {
			want := map[string]bool{}
			for _, it := range bf.Data {
				want[it.UID] = true
			}
			got := map[string]bool{}
			dup := 0
			cur := ""
			pages := 0
			for i := 0; i < 60; i++ {
				u := "/api/notes?limit=2"
				if cur != "" {
					u += "&cursor=" + cur
				}
				pr, err := fget(f, u)
				if err != nil || pr.Status != 200 {
					break
				}
				var bp listBody
				if err := json.Unmarshal(pr.Body, &bp); err != nil {
					break
				}
				pages++
				for _, it := range bp.Data {
					if got[it.UID] {
						dup++
					}
					got[it.UID] = true
				}
				if bp.Cursor == "" || len(bp.Data) == 0 {
					break
				}
				cur = bp.Cursor
			}
			missing := 0
			for k := range want {
				if !got[k] {
					missing++
				}
			}
			check(dup == 0 && missing == 0,
				"A14 游标分页不重不漏（禁止 JOIN 的直接后果）",
				fmt.Sprintf("pages=%d 重复=%d 遗漏=%d", pages, dup, missing))
		}
	}
}

func statusOf(r *resp) int {
	if r == nil {
		return 0
	}
	return r.Status
}

func iconOf(it *listItem) string {
	if it == nil {
		return ""
	}
	return it.Icon
}

func coverOf(it *listItem) string {
	if it == nil {
		return ""
	}
	return it.Cover
}

// ── B. 渲染管线（5.3）────────────────────────────────────────────────

func partB(root string) {
	src := filepath.Join(root, "web/src")

	fence := readFile(filepath.Join(src, "markdown/fence.ts"))
	lines := readFile(filepath.Join(src, "markdown/lines.ts"))
	phase2 := readFile(filepath.Join(src, "markdown/phase2.ts"))
	lightbox := readFile(filepath.Join(src, "markdown/lightbox.ts"))
	pipeline := readFile(filepath.Join(src, "markdown/pipeline.ts"))

	check(fence != "", "B0 web/src/markdown/fence.ts 存在", "缺失")
	check(lines != "", "B0 web/src/markdown/lines.ts 存在", "缺失")
	check(phase2 != "", "B0 web/src/markdown/phase2.ts 存在", "缺失")
	check(lightbox != "", "B0 web/src/markdown/lightbox.ts 存在", "缺失")

	// B1：fence 输出 data-shiki-lang 占位（5.3.1 阶段一）。
	check(strings.Contains(fence, "data-shiki-lang"),
		"B1 fence 输出 data-shiki-lang 占位（阶段二据此高亮）", "未找到")

	// B2：mermaid 单独分支，不做高亮（5.3.3 步骤 1）。
	check(regexp.MustCompile(`(?i)mermaid`).MatchString(fence) &&
		strings.Contains(fence, "mermaid"),
		"B2 mermaid 代码块单独输出 <pre class=\"mermaid\">（不高亮）", "未找到 mermaid 分支")

	// B3：原始文本留在 textContent —— 复制按钮取 textContent 而非 innerHTML。
	// 高亮产物含大量 <span>，取 innerHTML 会得到碎片。
	check(strings.Contains(fence, "textContent") || strings.Contains(phase2, "pre.textContent"),
		"B3 复制内容取原始文本 textContent（非高亮后的 HTML）", "未找到 textContent 取值")

	// B4：复制按钮挂在外层 div，**不能**放进 <pre> 内。
	//
	// 阶段二会用 Shiki 产物整体替换 <pre> 的 innerHTML，按钮在 <pre> 内会随之消失
	// —— 表现为"第一次能复制，高亮后按钮不见了"，且不报任何错。
	check(strings.Contains(fence, "code-block") && strings.Contains(fence, "code-copy"),
		"B4 复制按钮挂在外层 .code-block（高亮替换 <pre> 后仍在）", "未找到 code-block/code-copy")

	// B4a/B4b/B4c：复制必须**真的可用**，而不只是"源码里有这两个字符串"。
	//
	// 【审查修正 M3.2-R8 —— 本批最重要的虚假 pass】
	// 修复前 fence.ts 只输出 `<button class="code-copy">复制</button>` 这段静态 HTML，
	// **没有任何 JS 绑定它**，也没有任何剪贴板调用：用户点"复制"毫无反应。
	// 而旧的 B4 只检查 code-block / code-copy 两个字符串 —— 字符串在、功能不在，
	// 断言照样绿。断言必须盯**行为**（有没有事件绑定、有没有降级路径），
	// 不能只盯"字符串在不在"，否则等于没测。
	check(strings.Contains(fence, "attachCodeCopy") && strings.Contains(fence, "addEventListener"),
		"B4a 复制按钮有事件委托绑定（不是只输出静态 HTML）", "无事件绑定")
	// 【判据必须钉住"调用形式"，不能只查标识符】
	// 变异测试实测：JSDoc 注释里也写着 `navigator.clipboard.writeText` 与
	// `data-code`，只查标识符的话，把真实调用删掉断言**仍然绿**。
	// 故这里比对带 await / 带赋值 / 带插值的完整调用形式 —— 注释里不会有。
	check(strings.Contains(fence, "await navigator.clipboard.writeText(text)") &&
		strings.Contains(fence, "const ok = document.execCommand('copy')"),
		"B4b 复制走 clipboard.writeText 且失败降级 execCommand（5.3.1）", "缺主路径或降级调用")
	check(strings.Contains(fence, `data-code="${escapeHtml(code)}"`),
		"B4c 原始文本留存于 data-code（复制不受行号 transformer 污染）", "未留存原始文本")

	// B5：行号必须 **1-based**（与 5.7.2 的 lineNo 一致）。
	//
	// 后端 taskService 用 LineNo = i+1，taskHandler 校验 lineNo < 1 → 400。
	// 前端输出 0-based 会让预览勾选改到**上一行**，且不报错。
	check(strings.Contains(lines, "token.map[0] + 1") || strings.Contains(fence, "token.map[0] + 1"),
		"B5 data-line 为 1-based（map[0]+1，与后端 lineNo 一致）", "未找到 +1 换算")

	// B6：任务 checkbox 必须**可点击**（覆盖插件默认 disabled）。
	//
	// 只打开 CSS pointer-events 不够：disabled 的 input 不派发 click。
	check(strings.Contains(pipeline, "disabled: false"),
		"B6 tasklist 传 disabled:false（预览区可勾选，5.3.1）", "未找到 disabled: false")

	// B7：checkbox 带 data-line（5.3.1 定位源码行）。
	check(strings.Contains(lines, "checkbox_input"),
		"B7 checkbox 被打上 data-line（勾选后据此改正文）", "未处理 checkbox_input")

	// B8：Mermaid suppressErrors —— 语法错误显示红框而非整页崩溃。
	check(strings.Contains(phase2, "suppressErrors") && strings.Contains(phase2, "true"),
		"B8 mermaid.run 带 suppressErrors:true（5.3.3）", "未找到")

	// B9：AbortController 取消上一次未完成的异步阶段（150ms 防抖配套）。
	//
	// 少了它，快速输入会堆积渲染任务，后完成的覆盖先完成的 —— 正文与高亮错位。
	check(strings.Contains(phase2, "signal") && strings.Contains(phase2, "aborted"),
		"B9 阶段二支持 AbortSignal 取消（5.3.1 渲染时机约束）", "未检查 signal")

	// B10：KaTeX 失败降级（显示原始表达式，不抛异常）。
	check(strings.Contains(phase2, "katex-error") || strings.Contains(phase2, "throwOnError"),
		"B10 KaTeX 渲染失败降级为原始表达式（5.3.5）", "无降级分支")

	// B11：lightbox —— Esc 关闭 + 焦点归还（4.12 模态框规范）。
	check(strings.Contains(lightbox, "Escape") && strings.Contains(lightbox, "trigger.focus"),
		"B11 lightbox：Esc 关闭且焦点归还触发元素（4.12）", "缺 Esc 或焦点归还")

	// B12：图片尺寸 class（5.14：imageSizes → img-small/medium/full）。
	check(strings.Contains(phase2, "img-small") && strings.Contains(phase2, "img-full"),
		"B12 按 metadata.imageSizes 追加尺寸 class（5.14）", "未找到尺寸 class")

	// B13：html:false（第 10 章 XSS 防线，硬要求）。
	check(strings.Contains(pipeline, "html: false"),
		"B13 markdown-it html:false（第 10 章 XSS 防线）", "未找到")

	// B14：Shiki 单例 + 缓存，且**不引入** @shikijs/markdown-it。
	shikiSrc := readFile(filepath.Join(src, "markdown/shiki.ts"))
	check(!strings.Contains(pipeline, "@shikijs/markdown-it"),
		"B14 未引入 @shikijs/markdown-it（与两阶段管线互斥，5.3.2）", "引入了")
	check(strings.Contains(shikiSrc, "cached"),
		"B14 Shiki highlighter 单例（避免每次预览重算）", "无缓存")

	// B15：语言集合**严格等于 5.3.2 的固定列举**。
	//
	// 【审查修正 M3.2-R5】修复前是 25 种，注释称"2.5 的 Vite 烟囱要求 ≥ 20 种"。
	// 那是误读：2.5 的"含 Shiki（≥ 20 种语言）的 demo"是**烟囱测试的验证规模**
	// （用它压测 Rolldown 的 chunk 切分），不是对生产语言集合的规范。
	// 5.3.2 才是权威：语言集合**固定为**下列 16 种，外加 plaintext 兜底。
	langBlock := regexp.MustCompile(`(?s)const LANGS = \[(.*?)\] as const`).FindStringSubmatch(shikiSrc)
	langList := []string{}
	if langBlock != nil {
		for _, m := range regexp.MustCompile(`'([a-z0-9#+\-]+)'`).FindAllStringSubmatch(langBlock[1], -1) {
			langList = append(langList, m[1])
		}
	}
	// 方案书写 js / ts，shiki 的语言 id 是 javascript / typescript。
	wantLangs := []string{"bash", "c", "cpp", "css", "diff", "go", "html", "java",
		"javascript", "json", "markdown", "python", "rust", "sql", "typescript", "yaml"}
	check(len(langList) == len(wantLangs),
		"B15 Shiki 语言集合为 5.3.2 固定的 16 种",
		fmt.Sprintf("实际 %d 种: %v", len(langList), langList))
	var missingLangs []string
	for _, w := range wantLangs {
		found := false
		for _, g := range langList {
			if g == w {
				found = true
				break
			}
		}
		if !found {
			missingLangs = append(missingLangs, w)
		}
	}
	sortStrings(missingLangs)
	check(len(missingLangs) == 0, "B15 5.3.2 列举的语言全部在集合内",
		fmt.Sprintf("缺=%v", missingLangs))

	// B16：未知语言 → plaintext 兜底（5.3.2 末句）。
	//
	// 修复前 catch 后什么都不做，块停在纯文本。视觉接近，但那是"没高亮"而不是
	// "按 plaintext 高亮"，用户也无从区分"语言不支持"与"高亮失败"。
	//
	// 【判据必须写成 `lang: 'plaintext'` 而不是 `'plaintext'`】
	// 文件里另有一处 `|| 'plaintext'`（lang 属性缺省时的默认值），只查
	// `'plaintext'` 的话，把兜底整段删掉这条断言**照样绿** ——
	// 变异测试实测确认了这一点。断言必须钉住"兜底调用"这一处具体写法。
	check(strings.Contains(phase2, "lang: 'plaintext'"),
		"B16 未知语言降级为 plaintext（5.3.2 兜底）", "无 plaintext 兜底调用")

	// B17：高亮替换 <pre> 后必须把 data-shiki-lang 透传给新节点。
	//
	// 【审查修正 M3.2-R9】此前 pre.replaceWith(rendered) 之后该属性丢失，
	// 于是第二次 enhance（例如切换主题后重跑）再也查不到这些块 ——
	// 表现为"切了主题，旧代码块颜色不跟着变"，且不报任何错。
	check(strings.Contains(phase2, "rendered.setAttribute('data-shiki-lang'"),
		"B17 高亮后透传 data-shiki-lang（主题切换可重新高亮）", "未透传")

	// B18：懒加载统一走 lazy.ts（2.3 的分片规则才好对齐）。
	//
	// 【审查修正 M3.2-R7】修复前 transformers 直接 `import('@shikijs/transformers')`，
	// 绕过了 lazy.ts —— 而 lazy.ts 里 loadShikiTransformers 已定义却无人调用。
	// 判据同样要避开注释：注释里也出现了那个 import 串，故用反向断言
	// （不得存在 `await import('` 形式的 transformers 加载）。
	check(strings.Contains(phase2, "loadShikiTransformers") &&
		!strings.Contains(phase2, "await import('@shikijs/transformers')"),
		"B18 transformers 经 lazy.ts 统一加载（2.3）", "仍在直接 import")

	// B19：禁止 shiki 全量 bundle 入口（5.3.2 明令）。
	//
	// 【审查修正 M3.2-R12】修复前是 `import('shiki').then(m => m.createHighlighter(...))`，
	// 那正是被禁止的全量入口：dist/index.mjs 含全部语言与主题的动态 import 映射，
	// 打包器会为它们一一生成 chunk（即使只取 16 种），chunk 数与 modulepreload
	// 清单都被放大。改为 shiki/core + 逐语言/逐主题的字面量动态 import。
	// 【审查修正 M3.2-R15】判据必须**先剥注释再匹配**。
	//
	// 上一版直接 `strings.Contains(shikiSrc, "import('shiki')")`，而 shiki.ts 的
	// 注释里正好写着"修复前是 `import('shiki').then(...)`"用于说明沿革 ——
	// 于是**实现完全正确、断言却报红**（本次实测就是如此）。这与前面反复修的
	// "字符串在、功能不在"是同一类问题的镜像：字符串在注释里，功能是对的。
	//
	// 剥注释后再匹配，且同时排除 shiki/core 等子路径（只禁裸 'shiki' 入口）。
	shikiCode := stripComments(shikiSrc)
	check(!regexp.MustCompile(`import\(['"]shiki['"]\)`).MatchString(shikiCode),
		"B19 不使用 shiki 全量 bundle 入口（5.3.2）", "仍在 import('shiki')")
	check(strings.Contains(shikiSrc, "import('shiki/core')") &&
		strings.Contains(shikiSrc, "createHighlighterCore"),
		"B19 使用 createHighlighterCore + fine-grained（5.3.2）", "未用 core")
	check(strings.Contains(shikiSrc, "createOnigurumaEngine(import('shiki/wasm'))"),
		"B19 引擎为 Oniguruma + 内联 wasm（shiki/wasm）", "引擎缺失")

	// B20：字面量 import 的语言集合必须与 LANGS 常量一致。
	//
	// 两处必须同步（打包器只能静态分析字面量 import，无法从 LANGS 派生）。
	// 不同步时最坏的情况是"某个语言看起来声明了、实际没打进产物"，
	// 运行时静默走 plaintext 兜底 —— 不报错，但高亮缺失。
	imported := map[string]bool{}
	for _, m := range regexp.MustCompile(`import\('shiki/langs/([a-z0-9-]+)\.mjs'\)`).
		FindAllStringSubmatch(shikiSrc, -1) {
		imported[m[1]] = true
	}
	var langDiff []string
	for _, k := range langList {
		if !imported[k] {
			langDiff = append(langDiff, "声明未导入:"+k)
		}
	}
	for k := range imported {
		found := false
		for _, g := range langList {
			if g == k {
				found = true
				break
			}
		}
		if !found {
			langDiff = append(langDiff, "导入未声明:"+k)
		}
	}
	sortStrings(langDiff)
	check(len(langDiff) == 0,
		"B20 LANGS 常量与字面量 import 一一对应（改一处要改两处）", fmt.Sprintf("%v", langDiff))

	// B21：行号 transformer 必须用 @shikijs/transformers 的**真实导出名**。
	//
	// 【审查修正 M3.2-R13】此前写作 `mod.transformerLineNumbers`，而该包的实际
	// 导出是 `transformerRenderLineNumber`（旧名已移除）。它不是编译失败，而是
	// **静默失效**：错名求值为 undefined → transformers 恒为空数组 → 行号
	// transformer 从未生效，界面上仅表现为"代码块没有行号"，不报任何错。
	//
	// 沙箱抓不到它：该包类型声明装不上，表达式退化为 any，tsc 看不见 —— 这是
	// "豁免 TS2307"这一设计的固有盲区。故只能用源码断言守住。
	//
	// 判据取**赋值语句**而非 bare 名字：注释里同样提到旧名（用于说明沿革），
	// 只查 bare 名字的话，把实现改回错名、注释照旧，断言依然绿 —— 又一处
	// "字符串在、功能不在"的假通过。B21b 是它的反向兜底。
	// phase2 在本函数开头已读入（B0 处），此处直接复用 —— 重复 := 会触发
	// "no new variables on left side of :="。
	check(regexp.MustCompile(`makeLineNumbers\s*=\s*mod\.transformerRenderLineNumber`).MatchString(phase2),
		"B21 行号 transformer 用真实导出名 transformerRenderLineNumber",
		"未找到 `makeLineNumbers = mod.transformerRenderLineNumber` 赋值")
	check(!regexp.MustCompile(`makeLineNumbers\s*=\s*mod\.transformerLineNumbers\b`).MatchString(phase2),
		"B21b 不得使用已移除的旧名 transformerLineNumbers",
		"仍存在旧名赋值")
}

// ── C. 列表视图（4.3.2 / 4.10）───────────────────────────────────────

func partC(root string) {
	src := filepath.Join(root, "web/src")
	view := readFile(filepath.Join(src, "views/NoteListView.vue"))
	// viewNoCmt：剥掉 HTML 注释后的列表视图源码。
	//
	// 本文件的注释会**完整复述每项修复的方案**（并引用被修复前的错误写法，
	// 例如注释里就写着 `v-if="folders.length > 0"` 与「暂无文件夹」）。
	// 因此一切"存在性 / 不存在性"判据都必须跑在剥离后的文本上：
	// 否则注释里的字符串就能满足判据，实现被改坏也照样绿（假通过），
	// 或者反过来把正确实现判红（误判）。这两类错误本批都已实际发生过。
	viewNoCmt := regexp.MustCompile(`(?s)<!--.*?-->`).ReplaceAllString(view, "")
	card := readFile(filepath.Join(src, "components/NoteCard.vue"))
	router := readFile(filepath.Join(src, "router/index.ts"))

	check(view != "", "C0 NoteListView.vue 存在", "缺失")
	check(card != "", "C0 NoteCard.vue 存在", "缺失")

	// C1：无限滚动上限 2000（4.10 / 9.5），到底后提示使用搜索。
	check(regexp.MustCompile(`MAX_ITEMS\s*=\s*2000`).MatchString(view),
		"C1 无限滚动到 2000 条停止（4.10 / 9.5）", "未定义 MAX_ITEMS=2000")

	// C2：多选上限 200，与 5.2 批量接口一致。
	check(regexp.MustCompile(`MAX_SELECT\s*=\s*200`).MatchString(view),
		"C2 已选上限 200，达到时全选截断并提示（4.3.2）", "未定义 MAX_SELECT=200")

	// C3：窄容器自动降级（4.3.2），阈值必须低于**最窄档的列表容器内容宽**。
	//
	// 【M3 第 4 批】阈值口径收窄过三次：420 → 300 → **220**。前两个值都错在
	// 拿"中间栏宽"当比较对象，而真正的判据是**列表容器内容宽**
	// （中间栏宽 − 左右各 16px 内边距）：
	//   桌面（≥1081）中间栏 320px → 容器 288px
	//   平板（600–1080）中间栏 280px → 容器 248px
	// 420 与 300 都大于 288，降级在两档恒成立，卡片视图永远显示不出来
	// （验收文档条目 4 / 33 / 73）。故判据从"等于某个数"改为"**小于最窄档
	// 容器宽 248**"：中间栏将来到哪一档，这条依然盯着真正的约束。
	narrowPx := regexp.MustCompile(`NARROW_PX\s*=\s*(\d+)`).FindStringSubmatch(view)
	narrowVal := 1 << 30
	if len(narrowPx) == 2 {
		if n, err := strconv.Atoi(narrowPx[1]); err == nil {
			narrowVal = n
		}
	}
	check(narrowVal < 248,
		"C3 窄容器降级阈值低于最窄档容器宽 248px（4.3.2 / 4.4.1 第 5 条）",
		fmt.Sprintf("NARROW_PX=%d 不小于 248：桌面容器 288px / 平板 248px 下降级恒成立，卡片视图显示不出", narrowVal))
	// 降级**不改**用户偏好值：viewMode 与 narrow 必须是两个独立状态。
	check(strings.Contains(view, "effectiveMode") && strings.Contains(view, "narrow.value"),
		"C3 降级不改 preferences 值（偏好与渲染分离）", "未分离")

	// C4：中间栏顶部**不再放筛选 chip**，改为显示当前视图名。
	//
	// 【M3 第 4 批】方案书 v69 4.4.1 第 1 条 / 验收文档条目 1 明文：全部 / 收藏 /
	// 置顶 / 归档四枚 chip 与左栏"快速访问"逐项重复 —— 同一组导航在屏幕出现两次，
	// 改一处另一处不跟变，会被直接判成"筛选失效"。**整排删除**，中间栏顶部改为
	// 显示**当前视图名**（全部笔记 / 收藏 / 归档 / 文件夹名 / 标签名），筛选的
	// 唯一入口回归左栏。旧判据（断言四枚 chip 存在）是 v69 之前的口径，现反转。
	// 只做正向断言（视图名在标题位展示）：'收藏'等字样在 VIEW_TITLES、右键菜单里
	// 仍合法存在，"chip 不存在"判在这里没有牙，钉展示本身才有牙。
	check(strings.Contains(viewNoCmt, "VIEW_TITLES") && strings.Contains(viewNoCmt, "viewTitle") &&
		strings.Contains(viewNoCmt, `class="list-title"`),
		"C4 中间栏顶部显示当前视图名（chip 整排删除，筛选入口回归左栏，4.4.1）",
		"chip 删除后视图名未展示：用户无从判断当前在哪个筛选下")

	// C5：默认 card，且从 preferences 读取（跨设备同步）。
	check(regexp.MustCompile(`viewMode\s*=\s*ref<ListViewMode>\(ListViewMode\.CARD\)`).MatchString(view),
		"C5 默认视图模式为 card（4.3.2 唯一默认值）", "默认值不是 card")
	check(strings.Contains(view, "list_view_mode"),
		"C5 视图模式取自 preferences.list_view_mode（跨设备同步）", "未读 preference")

	// C6：封面只在卡片视图显示（4.3.2：列表 / 紧凑不显示封面）。
	check(strings.Contains(card, "mode === 'card'") && strings.Contains(card, "note.cover"),
		"C6 封面仅卡片视图显示（4.3.2）", "未按 mode 限制")

	// C7：标签最多 3 个，超出 +N。
	check(regexp.MustCompile(`MAX_TAGS\s*=\s*3`).MatchString(card) && strings.Contains(card, "extraTagCount"),
		"C7 标签最多显示 3 个，超出显示 +N（4.3.2）", "未限制或没有 +N")

	// C8：状态徽标（置顶 / 收藏 / 已归档）。
	check(strings.Contains(card, "置顶") && strings.Contains(card, "收藏") && strings.Contains(card, "已归档"),
		"C8 状态徽标含置顶 / 收藏 / 已归档（4.3.2）", "徽标不全")

	// C9：overscroll-behavior-y: contain（否则下拉触发浏览器原生刷新）。
	check(strings.Contains(view, "overscroll-behavior-y: contain"),
		"C9 overscroll-behavior-y: contain（4.3.2 下拉刷新）", "未设置")

	// C10：筛选无结果的空状态文案（4.10）。
	check(strings.Contains(view, "无匹配笔记"),
		"C10 筛选无结果 → \"无匹配笔记，试试清空筛选\"（4.10）", "文案缺失")

	// C11：回收站卡片 —— 剩余天数 + 恢复 / 彻底删除。
	check(strings.Contains(card, "剩余") && strings.Contains(card, "恢复") && strings.Contains(card, "彻底删除"),
		"C11 回收站卡片：剩余 N 天 + 恢复 / 彻底删除（4.3.2）", "缺回收站形态")

	// C12：/note/:uid 路由存在（否则点卡片被兜底重定向回列表，像"点了没反应"）。
	check(strings.Contains(router, "/note/:uid"),
		"C12 存在 /note/:uid 路由（点击卡片不落空）", "路由缺失")

	// C13：列表不自己做 JOIN —— 标签由服务端逐页批量查询后归并。
	check(!strings.Contains(view, "note_tags"),
		"C13 前端不自行查标签关联表（5.2.1 由服务端归并）", "前端碰了关联表")

	// C14：多选模式的四项批量操作（4.3.2）。
	//
	// 【审查修正 M3.2-R2】4.3.2 原文：多选模式要提供"批量移动 / 加标签 / 归档 /
	// 删除"。修复前只有"选择"与"全选"，四个动作一个都没有 —— 能进多选、能全选，
	// 却没有任何可执行的操作，等于半个功能。后端 POST /api/notes/batch 早已支持
	// 这四个 action，缺的只是前端接线。
	for _, act := range []string{"'move'", "'addTag'", "'archive'", "'trash'"} {
		check(strings.Contains(view, act), "C14 批量操作含 "+act+"（4.3.2）", "缺失")
	}

	// C15：到底与达 2000 上限必须是**两个**状态。
	//
	// 【审查修正 M3.2-R3】修复前共用一个 reachedCap，而提示文案固定写成
	// "更多结果请使用搜索"。于是笔记不足 2000 条时（绝大多数真实情况）用户也会
	// 看到这句提示 —— 它指向一批并不存在的结果，提示本身就变成了误导。
	check(strings.Contains(view, "reachedEnd") && strings.Contains(view, "atCap"),
		"C15 区分「到底」与「达 2000 上限」两个状态（4.10 文案不得误导）", "未区分")
	check(regexp.MustCompile(`v-if="atCap"`).MatchString(view),
		"C15 上限提示只在 atCap 时出现（不足 2000 条不提示）", "提示条件仍是合并状态")

	// C16：回收站卡片不得拿 updatedAt 冒充删除时间。
	//
	// 【审查修正 M3.2-R4】NoteListItem 根本没有 deletedAt 字段（回收站列表用的是
	// 另一个结构 TrashItem，见 5.2.2），修复前直接渲染 note.updatedAt ——
	// 用户看到的"删除于 X"其实是最后编辑时间，两者可以相差数月。
	check(!strings.Contains(card, "note.updatedAt.slice"),
		"C16 回收站卡片不拿 updatedAt 冒充删除时间（4.3.2）", "仍在用 updatedAt")
	check(strings.Contains(card, "deletedAt"),
		"C16 删除时间由独立的 deletedAt prop 承载", "无 deletedAt prop")

	// C17：首屏骨架屏（4.12：笔记列表首屏加载复用卡片轮廓，禁止空白）。
	//
	// 【审查修正 M3.2-R11】修复前首屏只有一行"加载中…"文字，且 emptyText 未
	// 排除加载态 —— items 为空 + loading 为真时会同时渲染"还没有笔记"。
	// 于是每次打开列表（含切筛选后的 reload）都会闪一下"还没有笔记"再跳成列表，
	// 用户看到的是"先说没有、又冒出来"，比空白更容易被当成数据错乱。
	check(strings.Contains(view, "showSkeleton") && strings.Contains(view, "card-skeleton"),
		"C17 首屏有骨架屏（4.12 禁止空白）", "无骨架屏")
	check(regexp.MustCompile(`v-if="showSkeleton"`).MatchString(view),
		"C17 骨架屏仅在首屏出现（items 为空且加载中）", "未与首屏绑定")

	// C18：加载中不显示空状态文案。
	//
	// 判据必须钉住 `if (loading.value) return ''` 这一句：只查"还没有笔记"
	// 的话，把守卫删掉这条断言照样绿（变异测试思路，与 B16 同）。
	check(regexp.MustCompile(`if \(loading\.value\) return ''`).MatchString(view),
		"C18 加载中不判空（不闪「还没有笔记」）", "空状态未排除加载态")

	// C19：禁止"双重 data"—— api 层已剥 `{ data }` 外壳，调用方不得再取 `.data`。
	//
	// 【审查修正 M3.2-R18】这是本批**最严重的缺陷**，且完全静默：
	// `api.get<ApiResponse<T[]>>()` + `res.data` 恒为 undefined，于是列表永远为空、
	// 批量目标永远为空、偏好视图模式永远取不到，界面只显示"还没有笔记"，
	// **不抛异常、不显示任何错误**。用户会以为是"没有数据"，实际是解析错位。
	//
	// 它躲过了全部既有断言：A 组测的是后端 HTTP 契约（脚本自己解析，不经过前端），
	// C 组只做源码约定检查，没有一条覆盖"调用方与 api 层的形态约定"。
	// 故在此用源码断言钉死：**泛型里不得出现 ApiResponse<>，且不得再取 .data**。
	viewCode := stripComments(view)
	check(!regexp.MustCompile(`api\.(get|post|put|del)<ApiResponse<`).MatchString(viewCode),
		"C19 api 调用不得把泛型再包一层 ApiResponse（api 层已剥 data）",
		"存在 api.get<ApiResponse<...>>：拿到的 .data 恒为 undefined")

	// C20：列表必须走 getList（否则 cursor 被丢，只会加载第一页）。
	//
	// 与 C19 同源但独立：即使修好了泛型，若仍用 api.get 拿列表，cursor 一样丢失。
	check(regexp.MustCompile(`api\.getList<`).MatchString(viewCode),
		"C20 列表走 getList（cursor 是 data 的兄弟字段，api.get 会丢）",
		"未使用 api.getList")

	// C21：三态视图必须有**各自**的样式规则，不得共用同一条选择器。
	//
	// 【审查修正 M3.2-R22】原实现 `.card-list, .card-compact { ... }` 一条规则管两种
	// 视图，实测现象是"切到紧凑只少了摘要，其余与列表完全一样" —— 用户切换后看不到
	// 变化。只查"三个 class 都出现"抓不到它（共用选择器时三个名字也都出现了），
	// 故判据钉住**不允许出现合并选择器**这一本质。
	cardCode := stripComments(readFile(filepath.Join(src, "components/NoteCard.vue")))
	check(!regexp.MustCompile(`\.card-list\s*,\s*\.card-compact\s*\{`).MatchString(cardCode),
		"C21 列表与紧凑不得共用同一条样式规则（否则切换后无视觉差异）",
		"存在 .card-list, .card-compact 合并选择器")

	for _, m := range []string{"card", "list", "compact"} {
		check(regexp.MustCompile(`\.card-`+m+`\s*\{`).MatchString(cardCode),
			"C21 "+m+" 视图有独立样式规则", "缺少 .card-"+m+" 的独立规则")
	}

	// C21c-e：差异必须落在**结构**上，只改 padding / radius 会被判为"三态看起来一样"。
	// 判据取自实测反馈（"卡片和列表呈现完全一致，差别仅在内边距"）。
	check(regexp.MustCompile(`\.card-list\s+\.card-main\s*\{[^}]*flex-direction:\s*row`).MatchString(cardCode),
		"C21c 列表视图的 .card-main 横排（否则与卡片同为竖排，看不出区别）",
		"列表未改为横排")
	check(regexp.MustCompile(`\.card-list\s*\{[^}]*background:\s*transparent`).MatchString(cardCode),
		"C21d 列表视图无背景（否则仍是卡片框）", "列表仍有背景")
	check(regexp.MustCompile(`\.card-compact\s*\{[^}]*background:\s*transparent`).MatchString(cardCode),
		"C21e 紧凑视图无背景", "紧凑仍有背景")

	// C21f：列表项必须禁止收缩。
	//
	// 【审查修正 M3.2-R28】`.list-body` 是 flex column，子项默认 flex-shrink:1；
	// 而 `.card` 带 overflow:hidden，按 CSS 规范其自动最小尺寸解析为 0，于是卡片可被
	// 压缩到任意矮、内容被裁掉。笔记少时不触发，**笔记多了超出容器后才出现**
	// （实测："笔记多了以后内边距贴底，甚至被底边截断"）。
	check(regexp.MustCompile(`\.list-body\s*>\s*\*\s*\{[^}]*flex:\s*0\s+0\s+auto`).MatchString(view),
		"C21f 列表项 flex: 0 0 auto（否则卡片被压缩且 overflow:hidden 裁掉内容）",
		".list-body > * 未禁止收缩 —— 笔记多时卡片会被截断")

	// C21g：多选入口不得放在默认隐藏的容器里。
	//
	// 【审查修正 M3.2-R30】"选择"按钮原本放在 `.list-selectbar` **内部**，而该容器
	// 默认 `display: none`、仅 selectMode=true 时显示 —— 于是按钮自己也是隐藏的，
	// 用户永远点不到，也就永远进不了多选模式（实测："右上角有选择、移动，我没看到"）。
	// 这是死锁：显示容器的前提是 selectMode，而 selectMode 只能靠容器里的按钮切换。
	//
	// 注意判据：**不**检查"selectbar 不许隐藏"（容器默认隐藏本身是正确的，
	// 它只承载进入多选后的操作项），只检查"切换按钮不许在容器里"。
	//
	// 【M3 第 4 批 · UI 修复】批量操作拆成两条后，默认隐藏的容器是吸底操作条
	// `.list-actbar`（`v-if="selectMode"`），切换收敛为 `toggleSelectMode()`
	// （退出时还要清空选中集与区间锚点）。判据随实现更新为函数形态，
	// "入口不在默认隐藏容器里"的断言不变 —— 入口在常驻标题栏（选择 / 完成）。
	check(strings.Count(view, "selectMode.value = !selectMode.value") >= 1 &&
		!regexp.MustCompile(`(?s)\.list-actbar[\s\S]{0,400}?selectMode\.value = !selectMode\.value`).MatchString(view) &&
		!regexp.MustCompile(`(?s)\.list-selectbar[\s\S]{0,400}?selectMode\.value = !selectMode\.value`).MatchString(view),
		"C21g 「选择」按钮不在默认隐藏的多选容器内部（避免死锁）",
		"「选择」按钮仍被包在默认隐藏的容器里，用户永远点不到")

	// C22：渲染管线必须有宿主，否则本批能力完全不可验证。
	//
	// 【审查修正 M3.2-R23】enhance / attachCodeCopy / attachLightbox 原本**没有任何调用方**
	// —— 要等 M3.3 的编辑器容器。结果是 M3.2 交付的渲染能力在界面上完全看不到，
	// 用户实测"代码没高亮、没有复制按钮"，无法区分"没实现"与"没接上"。
	stub := stripComments(readFile(filepath.Join(src, "views/NoteStubView.vue")))
	check(regexp.MustCompile(`enhance\(`).MatchString(stub),
		"C22 详情预览调用了 enhance（阶段二高亮/公式/mermaid 有宿主）", "未调用 enhance")
	check(regexp.MustCompile(`attachCodeCopy\(`).MatchString(stub),
		"C22 详情预览挂载了代码复制（5.3.1）", "未挂载 attachCodeCopy")
	check(regexp.MustCompile(`attachLightbox\(`).MatchString(stub),
		"C22 详情预览挂载了图片灯箱（4.12）", "未挂载 attachLightbox")

	// C21h：空态判空前必须先确认"确实取到过一次结果"。
	//
	// 【审查修正 M3.2-R31】修复前只看 loading，而**首帧** loading 仍为 false
	//（onMounted 还没跑），于是组件第一次渲染就把 items=[] 判为空并显示
	//"还没有笔记"，下一帧才换成骨架屏 —— 实测每次刷新/切筛选都闪一下空态。
	// 只查"源码里有骨架屏"抓不到它（骨架屏一直在），要查的是判空条件。
	// 取 >= 2 而不是 >= 1：showSkeleton 与 emptyText **两处**都必须有该守卫。
	// 只查"存在"的话，改坏其中任意一处仍会全绿。
	//
	// 判据跑在 viewNoCmt 上（已剥 HTML 注释），理由见该变量处。
	check(strings.Count(viewNoCmt, "!loadedOnce.value") >= 2,
		"C21h 空态判空前先确认已取到过结果（不得首帧闪「还没有笔记」）",
		fmt.Sprintf("loadedOnce 守卫仅 %d 处，showSkeleton 与 emptyText 需各一处",
			strings.Count(viewNoCmt, "!loadedOnce.value")))

	// C22b：批量操作必须有成功反馈。
	//
	// 【审查修正 M3.2-R32】batch() 成功后原本只 reload()，界面无任何提示，
	// 而"移动"在"全部"筛选下不改变可见条目 —— 实测"点了移动没反应"。
	check(regexp.MustCompile(`notify\(resultText\(`).MatchString(viewNoCmt),
		"C22b 批量操作后显式告知结果（移动在全部筛选下不改变可见条目）", "无成功反馈")

	// C22c：目标为空时控件不得**整体**消失。
	//
	// 【审查修正 M3.2-R32 续】判的是"整体是否隐藏"，不是"有没有 v-if"。
	// 修复后的实现在 `<select>` 上仍保留 `v-if="folders.length > 0"`，
	// 但按钮在 v-if **之外**、带 :disabled 且配了 v-else 提示 —— 这是**正确**的
	//（控件常驻 + 置灰 + 给出原因）。若照"不许出现该 v-if"来判，
	// 正确实现会被判红。判据因此钉在"常驻 + 置灰 + 说明原因"三点上：
	// 一旦回退成整块 v-if，v-else 提示即消失，本条立刻转红。
	//
	// 【M3 第 4 批 · UI 修复】目标选择从行内下拉改为 **PickerDialog 模态**
	// （条目 5：行内下拉是最占宽度的控件，320px 里放不下），select + v-else
	// 的结构随之不存在。理由改挂操作条上的**常驻可见行**（`.act-hint`）——
	// 不能只靠 `:title`：disabled 按钮在 Chrome 不弹原生 tooltip（鼠标事件被
	// 抑制），"置灰 + 无可见理由"等于把原因藏起来。判据随结构更新，三点不变。
	check(regexp.MustCompile(`v-if="folders\.length === 0 \|\| tags\.length === 0"`).MatchString(viewNoCmt) &&
		strings.Contains(viewNoCmt, `class="act-hint"`) &&
		strings.Contains(viewNoCmt, "{{ batchHint }}") &&
		strings.Contains(viewNoCmt, "batchHint = computed") &&
		regexp.MustCompile(`miss\.push\('文件夹'\)`).MatchString(viewNoCmt) &&
		regexp.MustCompile(`miss\.push\('标签'\)`).MatchString(viewNoCmt) &&
		regexp.MustCompile(`:disabled="[^"]*folders\.length === 0`).MatchString(viewNoCmt) &&
		regexp.MustCompile(`:disabled="[^"]*tags\.length === 0`).MatchString(viewNoCmt),
		"C22c 移动/加标签：目标为空时控件常驻但置灰并说明原因（不得整体隐藏）",
		"未做到「常驻+置灰+可见理由」，或仍整块 v-if 隐藏")

	// C21i/j/k：骨架屏的**平顺性**三项（实测"屏闪 / 抖动 / 黑影"）。
	//
	// 【审查修正 M3.2-R33】R11/R31 只解决了"不闪空态文案"，没解决切换本身。
	// 骨架屏的作用是**占位**：占位形状不像、高度不接近、颜色过重，数据回来
	// 那一刻就会整体重排 + 一片暗块闪动，用户看到的就是"屏闪、抖动、黑影"。
	// 三条各自对应一个现象，且都必须钉在**本质**上，不能只查关键词。
	//
	// 判据同样跑在 viewNoCmt 上 —— 本文件注释会复述修复方案（含 `card-${mode}`
	// 与 shimmer 等字样），只查 bare 名字的话实现改坏照样绿。
	// 例外：CSS 里的 `.card-skeleton.card-card` 等选择器不在 HTML 注释内，
	// 但注释块中确实出现过 `card-${mode}` 字面量，故仍用剥离后文本。

	// C21i：骨架屏必须与真实卡片**同构** —— 继承当前视图模式的排布。
	// 只查"有 card-skeleton"抓不到它：修复前也有，只是竖排三条线。
	//
	// 【判据修正 M3.3】`${...}` 在 RE2 里不是字面量：`$` 是"文本末尾"锚点，
	// 后面的 `{effectiveMode}` 无法解析成重复算子才退化成字面量 —— 于是整个
	// 正则要求 `card-` 之后立刻到文本末尾，**恒不匹配**，判据恒红。
	// 必须转义成 `\$`（用 strings.Contains 更直白，这里保留正则只为与相邻判据同构）。
	check(regexp.MustCompile(`class="card card-skeleton"`).MatchString(viewNoCmt) &&
		strings.Contains(viewNoCmt, ":class=\"`card-${effectiveMode}`\""),
		"C21i 骨架屏继承当前视图模式（与真实卡片同构，不得一律竖排）",
		"骨架屏未绑定 card-${effectiveMode}，切到列表/紧凑态时会整体重排")

	// C21j：高度贴近真实卡片 —— 三态各自有 min-height。
	// 只查"有 min-height"不够：三态高度不同，缺任一态都会在该态下抖动。
	check(strings.Count(viewNoCmt, "card-skeleton.card-card") >= 1 &&
		strings.Count(viewNoCmt, "card-skeleton.card-list") >= 1 &&
		strings.Count(viewNoCmt, "card-skeleton.card-compact") >= 1 &&
		regexp.MustCompile(`(?s)\.card-skeleton\.card-card\s*\{[^}]*min-height`).MatchString(viewNoCmt) &&
		regexp.MustCompile(`(?s)\.card-skeleton\.card-list\s*\{[^}]*min-height`).MatchString(viewNoCmt) &&
		regexp.MustCompile(`(?s)\.card-skeleton\.card-compact\s*\{[^}]*min-height`).MatchString(viewNoCmt),
		"C21j 骨架屏三态各有 min-height（占位高度贴近真实卡片，减少抖动）",
		"骨架屏未逐态设 min-height")

	// C21k：填充色用专用 --c-skeleton；动画走 **opacity 脉冲**（合成层），
	// 不用 `background-position` 的 shimmer（重绘属性）。
	//
	// 反例（都是实际发生过的）：
	//  - `background: var(--c-border)` —— border 色作大面积填充偏重，如"黑影"；
	//  - shimmer 的 `background-position` 是**重绘**属性：15 个骨架块
	//    （5 条 × 3 行）加载期间每帧各重绘一次，还与首屏数据请求、markdown
	//    渲染抢同一帧。
	//
	// 【M3 第 4 批 · 性能】验收文档条目 42 明文：shimmer（background-position）
	// 改 **opacity 脉冲**（合成层属性，GPU 处理、不重绘）—— 骨架屏要的是
	// "在动"这个信号，不是精确的扫光位置。旧判据"必须 shimmer、不得 sk-pulse"
	// 是条目 42 之前的视觉口径，现按条目 42 反转；"不用 --c-border 作大面积
	// 填充"这条（黑影）不变，且仍钉在 `.sk-line` 规则体上（注释复述不误满足）。
	// 注意：判据跑在 viewNoCmt 上，而 `.sk-line` 规则体**内部**的注释复述了
	// "background-position"字样（记录本轮为何改掉它），故不存在性断言额外跑在
	// **再剥 CSS 注释**的文本上（viewCss）—— 否则注释本身就会让判据恒红。
	// NoteListView.vue 无 `/*` 属性值陷阱，剥离安全；只影响本条的局部变量。
	viewCss := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(viewNoCmt, "")
	check(!regexp.MustCompile(`(?s)\.sk-line\s*\{[^}]*var\(--c-border\)`).MatchString(viewCss) &&
		regexp.MustCompile(`(?s)\.sk-line\s*\{[^}]*var\(--c-skeleton\)`).MatchString(viewCss) &&
		regexp.MustCompile(`(?s)\.sk-line\s*\{[^}]*animation:\s*sk-pulse`).MatchString(viewCss) &&
		!regexp.MustCompile(`(?s)\.sk-line\s*\{[^}]*background-position`).MatchString(viewCss) &&
		regexp.MustCompile(`(?s)@keyframes\s+sk-pulse\s*\{[^}]*opacity`).MatchString(viewCss),
		"C21k 骨架屏用专用色 + opacity 脉冲动画（不用 border 色、不用 background-position 重绘）",
		"仍用 --c-border 或 background-position shimmer，会重现「黑影」或每帧重绘")

	// C21l：骨架屏与"加载中…"互斥，且**旧内容还在时不得插入该行**。
	//
	// 两者同时出现时，数据回来后下方凭空少一行文字，整块内容往上跳一次。
	//
	// 【第九轮】原来只钉 `loading && !showSkeleton`。切筛选（全部笔记 ↔ 收藏）
	// 时 `showSkeleton` 已是 false（`loadedOnce` 仍为真）而 `loading` 为真，于是
	// 旧列表下方被插入一行"加载中…"，数据回来后它消失 —— 正是用户报的"抖一下、
	// 黑影"。故守卫再加 `items.length === 0`：只有**首屏无内容**时才允许出现。
	check(regexp.MustCompile(`v-if="loading && !showSkeleton && items\.length === 0"`).MatchString(viewNoCmt),
		"C21l 骨架屏显示时不叠加「加载中…」，且旧内容仍在时不插入该行（避免位移 / 抖动）",
		"缺少 items.length === 0 守卫：切筛选时会在旧列表下方凭空插一行，数据回来后又消失")
}

// ── D. 前后端列表字段一致性（12 章）──────────────────────────────────

func partD(root string) {
	goSrc := readFile(filepath.Join(root, "internal/services/noteService.go"))
	tsSrc := readFile(filepath.Join(root, "shared/types.ts"))

	// D1：后端 NoteListItem 的 json tag 与前端 NoteListItem 字段逐项对应。
	//
	// 12 章：两份定义手动同步。字段名对不上时**不会报错**——前端读到
	// undefined，卡片上图标 / 封面 / 徽标全部消失，而列表本身是 200。
	goFields := map[string]bool{}
	block := regexp.MustCompile(`(?s)type NoteListItem struct \{(.*?)\n\}`).FindStringSubmatch(goSrc)
	if block != nil {
		for _, m := range regexp.MustCompile("`json:\"([a-zA-Z]+)").FindAllStringSubmatch(block[1], -1) {
			goFields[m[1]] = true
		}
	}
	tsBlock := regexp.MustCompile(`(?s)export interface NoteListItem \{(.*?)\n\}`).FindStringSubmatch(tsSrc)
	tsFields := map[string]bool{}
	if tsBlock != nil {
		for _, m := range regexp.MustCompile(`(?m)^\s*([a-zA-Z][a-zA-Z0-9]*)\??:`).FindAllStringSubmatch(tsBlock[1], -1) {
			tsFields[m[1]] = true
		}
	}

	check(len(goFields) > 0 && len(tsFields) > 0,
		"D0 解析出两侧 NoteListItem 字段", fmt.Sprintf("go=%d ts=%d", len(goFields), len(tsFields)))

	var missingInTS []string
	for k := range goFields {
		if !tsFields[k] {
			missingInTS = append(missingInTS, k)
		}
	}
	sortStrings(missingInTS)
	check(len(missingInTS) == 0,
		"D1 后端字段在前端都有对应（12 章手动同步）", fmt.Sprintf("前端缺=%v", missingInTS))

	// D2：卡片所需的四个字段必须都在（缺一个就是"卡片上少了东西"且不报错）。
	for _, k := range []string{"excerpt", "isPinned", "isFavorite", "isArchived", "icon", "cover", "tags"} {
		check(goFields[k] && tsFields[k], "D2 关键字段两侧都有："+k,
			fmt.Sprintf("go=%v ts=%v", goFields[k], tsFields[k]))
	}

	// D3：ListViewMode / ListFilter 三个 / 四个值（4.3.2 / 4.10）。
	for _, v := range []string{"card", "list", "compact"} {
		check(strings.Contains(tsSrc, "'"+v+"'"), "D3 ListViewMode 含 "+v, "缺失")
	}
	for _, v := range []string{"all", "favorite", "pinned", "archived"} {
		check(strings.Contains(tsSrc, "'"+v+"'"), "D4 ListFilter 含 "+v, "缺失")
	}
}

// partE：【第四轮代码审查补录】4.12 通用反馈组件里"写了但没落地"的几条。
//
// 4.12 是一张"全局唯一组件"表，此前核对时只逐项确认"组件存在"，没有确认
// **表里规定的用法**是否真的落地 —— 加载遮罩就是一例：批量操作只把按钮置灰，
// 没有任何"正在处理"的视觉信号。
func partE(root string) {
	lv := stripComments(readFile(filepath.Join(root, "web/src/views/NoteListView.vue")))

	// 4.12：加载遮罩用于"保存、批量操作、导入提交"，且**局部遮罩优先**。
	check(strings.Contains(lv, "list-mask") && strings.Contains(lv, "acting"),
		"G1 批量操作有局部加载遮罩（4.12）",
		"只置灰按钮：批量移动 200 条时界面完全静止，用户以为点击没生效")
	check(strings.Contains(lv, "position: relative") && strings.Contains(lv, "inset: 0"),
		"G2 遮罩是**局部**的（相对列表容器定位），不是全屏（4.12：局部优先）",
		"全屏遮罩会把左栏与筛选一起盖住")
	check(strings.Contains(lv, "var(--z-sticky, 10)"),
		"G3 遮罩走 4.6 的吸顶档令牌（10），不写死层级",
		"写死层级会与模态 / Toast 打架")

	// ── 5.13：三种空态必须分开（第五/六轮修复）──────────────────────────
	//
	// 原实现只有"还没有笔记" / "无匹配笔记"两种文案，且 `showWelcome` 只看
	// `filter === ALL` —— 于是**空文件夹**也会弹欢迎引导（引导文案是"创建
	// 第一篇笔记"），而用户库里明明有笔记，属事实矛盾。
	check(strings.Contains(lv, "这个文件夹还没有笔记") && strings.Contains(lv, "这个标签下还没有笔记"),
		"G4 空文件夹 / 空标签有独立文案（5.13：第三种空态）",
		"三者共用一句还没有笔记会让人以为整个库是空的")
	check(strings.Contains(lv, "isScoped") && strings.Contains(lv, "!isScoped.value"),
		"G5 收窄态下不显示欢迎引导（5.13：引导只用于首次使用）",
		"空文件夹里弹创建第一篇笔记与事实矛盾")
	check(strings.Contains(lv, "createNoteInScope") && strings.Contains(lv, "folderId"),
		"G6 空文件夹 / 空标签提供创建笔记按钮，且新建时带入 folderId（5.13）",
		"只给清空筛选按钮时，收窄态下 filter 本就是 ALL，点了没反应")
}

// partH：【第六轮代码审查补录】M3.4 渲染管线两条"只写了没落地"的条款。
//
// **批次归属**：M3.4（渲染管线 → 5.3）按 15.4 与 **M3.2 同属第 2 批**
// （理由是"列表摘要的标记剥离能力正是渲染管线的产物，二者技术上无法分开验收"），
// 故判据落在本脚本，而不是后端附件脚本 m28。
//
// 这两条是**纯浏览器渲染产物**，没有任何 HTTP 端点可以断言 —— 只能在源码层
// 钉住形态。与 F1 / F3 等脚本的做法一致（同样是源码级判据），不冒充黑盒。
func partH(root string) {
	anc := stripComments(readFile(filepath.Join(root, "web/src/markdown/anchor.ts")))
	att := stripComments(readFile(filepath.Join(root, "web/src/markdown/attachment.ts")))
	pv := stripComments(readFile(filepath.Join(root, "web/src/components/NotePreview.vue")))
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))

	// 5.3.1：内部锚点链接 `[文本](#标题id)` 必须前端拦截并平滑滚动，
	// **不得交给 Vue Router**（hash 变化被当成路由变化 → 页面重置 / 404）。
	check(strings.Contains(anc, "attachInternalAnchor") && strings.Contains(pv, "attachInternalAnchor"),
		"H1 内部锚点链接由前端拦截（5.3.1：不得交给 Vue Router）",
		"不拦截时点击 #id 会被路由当成页面切换")
	check(strings.Contains(anc, "scrollIntoView") && strings.Contains(anc, "preventDefault"),
		"H2 拦截后平滑滚动到目标 id（5.3.1）",
		"")
	// 5.6：锚点滚动与编辑器 ?anchor= 共用同一实现，不得各写一份。
	check(strings.Contains(anc, "export function scrollToAnchor") &&
		strings.Contains(ev, "markdown/anchor'"),
		"H3 编辑器 ?anchor= 与预览区内部锚点共用同一个滚动函数（5.6）",
		"两处各写一份会让点大纲和点正文链接滚到不同位置")

	// 5.10.1：PDF 附件用同源 iframe + sandbox 预览 + 常驻"下载 PDF"保底按钮。
	check(strings.Contains(att, "allow-same-origin"),
		"H4 PDF 预览用 iframe + sandbox=allow-same-origin（5.10.1）",
		"")
	check(!strings.Contains(att, "allow-scripts"),
		"H5 sandbox 不加 allow-scripts（5.10.1：阻止 PDF 内嵌 JS）",
		"加了 allow-scripts 等于放行 PDF 内嵌脚本")
	check(strings.Contains(att, "下载 PDF"),
		"H6 PDF 预览带常驻下载 PDF 保底按钮（5.10.1 / 4.11）",
		"浏览器无内置查看器时 iframe 空白，没有保底入口就等于看不了")
	check(!strings.Contains(att, "pdfjs"),
		"H7 未引入 pdfjs-dist（5.10.1：明确不用，与 9.6 首屏目标冲突）",
		"")
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// partQ：【第十一轮代码审查补录】渲染管线创建的 DOM 元素必须有对应 CSS。
//
// 这一类缺口是**新形态**：`markdown/*.ts` 用 `document.createElement` 造元素并
// 赋 class，但样式表在另一个文件里。只查 TS 会看到"元素造出来了"，判定已实现；
// 而它实际渲染出来是**无样式**的裸元素。lightbox（第 6 轮判为已实现）与
// PDF 预览（第 6 轮新增）都栽在这里。
func partQ(root string) {
	md := stripComments(readFile(filepath.Join(root, "web/src/styles/markdown.css")))
	pc := stripComments(readFile(filepath.Join(root, "web/src/styles/print.css")))

	// ── 5.14 / 5.3.1：lightbox ────────────────────────────────────────
	check(strings.Contains(md, ".lightbox {") && strings.Contains(md, "position: fixed"),
		"Q1 lightbox 遮罩有固定定位样式（否则只是追加到 body 末尾的裸 div）",
		"JS 造了元素但无 CSS：点击图片放大在视觉上根本不成立")
	check(strings.Contains(md, ".lightbox-open") && strings.Contains(md, "overflow: hidden"),
		"Q2 lightbox 打开时锁滚动（4.12；`lightbox-open` 类必须有规则）",
		"只有加类的动作、没有规则 = 加了等于没加")
	check(strings.Contains(md, ".lightbox-close"),
		"Q3 lightbox 关闭按钮有样式", "")

	// ── 5.10.1：PDF 预览 ──────────────────────────────────────────────
	check(strings.Contains(md, ".pdf-viewer-frame") && strings.Contains(md, "height:"),
		"Q4 PDF 预览 iframe 有显式高度（否则退化为浏览器默认约 150px）",
		"预览缩成邮票大小，事实上不成立")
	check(strings.Contains(md, ".pdf-viewer-bar") && strings.Contains(md, ".pdf-viewer-btn"),
		"Q5 PDF 保底下载按钮有样式（5.10.1：按钮常驻）", "")

	// ── 5.3.1 / 5.3.5：降级提示与错误标记 ────────────────────────────
	check(strings.Contains(md, ".mermaid-fallback-tip"),
		"Q6 渲染失败提示有样式（5.3.1：降级为源码块 + 一行提示）", "")
	check(strings.Contains(md, ".katex-error"),
		"Q7 公式错误有红色标记样式（5.3.5：原始表达式 + 红色标记）", "")

	// 打印时 lightbox 必须隐藏：它是黑色全屏遮罩，不隐藏会盖住正文。
	check(strings.Contains(pc, ".lightbox"),
		"Q8 打印时隐藏 lightbox（它是 fixed + 深色背景，会盖住正文）", "")

	// ── Q9：通用守卫 ─────────────────────────────────────────────────
	//
	// 上面八条是"已经踩过的坑"逐条钉住，但同一个坑还会以别的类名再出现一次。
	// 这条做**全量扫描**：把所有 TS 里赋给 DOM 的 class 收集起来，逐个确认
	// 在样式表里有定义。这样下次再有人造元素忘写 CSS，会被这条抓住，
	// 而不需要等到某一轮人工审查碰巧看到。
	allCSS := ""
	for _, f := range []string{
		"web/src/styles/tokens.css",
		"web/src/styles/markdown.css",
		"web/src/styles/print.css",
	} {
		allCSS += stripComments(readFile(filepath.Join(root, f)))
	}
	for _, f := range []string{
		"web/src/App.vue",
		"web/src/components/AppShell.vue",
		"web/src/components/NoteCard.vue",
		"web/src/components/NotePreview.vue",
		"web/src/components/InfoPanel.vue",
		"web/src/components/PropertyPanel.vue",
		"web/src/components/SearchPanel.vue",
		"web/src/components/ContextMenu.vue",
		"web/src/components/FloatingToolbar.vue",
		"web/src/components/WelcomeGuide.vue",
		"web/src/views/NoteEditorView.vue",
		"web/src/views/NoteListView.vue",
	} {
		src := readFile(filepath.Join(root, f))
		if m := regexp.MustCompile(`(?s)<style[^>]*>(.*?)</style>`).FindStringSubmatch(src); m != nil {
			allCSS += m[1]
		}
	}

	orphans := []string{}
	classRe := regexp.MustCompile(`\.className\s*=\s*['\"]([^'\"]+)['\"]|classList\.add\(\s*['\"]([^'\"]+)['\"]`)
	for _, f := range []string{
		"web/src/markdown/lightbox.ts",
		"web/src/markdown/attachment.ts",
		"web/src/markdown/phase2.ts",
		"web/src/markdown/fence.ts",
		"web/src/markdown/lines.ts",
		"web/src/markdown/pipeline.ts",
	} {
		src := stripComments(readFile(filepath.Join(root, f)))
		for _, mm := range classRe.FindAllStringSubmatch(src, -1) {
			cls := mm[1]
			if cls == "" {
				cls = mm[2]
			}
			for _, c := range strings.Fields(cls) {
				if !strings.Contains(allCSS, "."+c) {
					orphans = append(orphans, f+":"+c)
				}
			}
		}
	}
	check(len(orphans) == 0,
		"Q9 渲染管线赋给 DOM 的 class 全部有对应 CSS（无样式元素清单："+strings.Join(orphans, ", ")+"）",
		"JS 造元素而样式表缺规则 = 该能力在视觉上不成立")

	// ── S1：预览渲染防抖是 150 ms，不是字数统计的 200 ms ──────────────
	//
	// 5.3「渲染时机约束」与 9.5 两处明文 150 ms；4.4.2.4 / 5.8.3 的字数统计才是
	// 200 ms。两条独立口径被合并成"同一拍"后，预览比规定慢 50 ms —— 数值类差异
	// 不会让功能消失，只会让它悄悄偏离，是正向用例永远抓不到的一类。
	pv := stripComments(readFile(filepath.Join(root, "web/src/components/NotePreview.vue")))
	check(strings.Contains(pv, "RENDER_DEBOUNCE_MS = 150"),
		"S1 预览渲染防抖为 150 ms（5.3 / 9.5），且不与字数统计的 200 ms 混用",
		"写 200 ms 会让预览比规定慢 50 ms")

	// ── Q10：遮罩必须随组件卸载关闭 ──────────────────────────────────
	//
	// 遮罩是**追加到 body** 上的，不在组件 DOM 里，Vue 卸载组件不会带走它。
	// 而 `detachLightbox()` 只摘监听器、不关已打开的遮罩。
	// 在遮罩有真正的固定定位样式之后（Q1），不关就是一个盖住新页面的黑层 ——
	// 这条与 Q1 是配套的：只补样式不补关闭，等于把"看不见的缺陷"变成"看得见的"。
	np := stripComments(readFile(filepath.Join(root, "web/src/components/NotePreview.vue")))
	st := stripComments(readFile(filepath.Join(root, "web/src/views/NoteStubView.vue")))
	check(strings.Contains(np, "closeLightbox()") && strings.Contains(st, "closeLightbox()"),
		"Q10 预览组件卸载时显式关闭 lightbox（遮罩挂在 body 上，不会随组件消失）",
		"切走视图后黑色遮罩一直盖在新页面上")
}

// partU：【测试覆盖审查补录】5.3.5 公式插件的导出形态必须逐层剥 default。
//
// 这是**测试项目本身的缺口**，不是实现缺口：`docs/M3.2_验证步骤.md` 第 7 节
// 写着"本轮已改（R34）"，但脚本里**根本没有 R34 这条断言**（R 组最大到 R33）。
// 也就是说这个"实测每篇都降级"的修复项没有任何自动化判据钉住 —— 改回去也
// 不会有人发现，只能等实机看到公式没渲染。
//
// 教训：文档里写了修正编号，**必须**回头确认脚本里有同名判据。本轮审查
// 就是靠"文档引用了脚本里不存在的编号"这条线索把它找出来的。
func partU(root string) {
	fmt.Println("\n=== U. 公式插件导出形态（5.3.5，测试覆盖审查补录）===")
	pp := stripComments(readFile(filepath.Join(root, "web/src/markdown/pipeline.ts")))

	check(strings.Contains(pp, "let cur: unknown = mod") &&
		regexp.MustCompile(`for \(let i = 0; i < 3; i\+\+\)`).MatchString(pp),
		"U1 公式插件导出形态逐层剥 default（最多 3 层，5.3.5 / R34）",
		"只解一层时实测每篇都降级：该包经 TS→CJS→interop 后可能是 {default:{default:fn}}")

	// 剥的过程中必须逐层记录形态，否则失败时只剩一句"加载失败"，只能靠猜。
	check(strings.Contains(pp, "const seen: string[] = []") && strings.Contains(pp, "seen.push(typeof cur)"),
		"U2 逐层记录观察到的形态（失败时打进错误消息）",
		"不记录形态时，报错只剩一句无信息量的加载失败")

	// 必须显式校验是函数，而不是让 md.use 抛无信息量的错。
	check(strings.Contains(pp, "typeof cur === 'function'"),
		"U3 显式校验拿到的是函数（5.3.5）",
		"不校验时 md.use(undefined) 抛出的是无信息量的错误")
}
