package services

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"

	"notes/internal/apierr"
)

// 游标分页（3.3）。
//
// 编码：base64(JSON 数组)，数组元素与 ORDER BY 的排序键**一一对应、顺序一致**。
// 游标对客户端**不透明**，不得解析。
//
// 服务端**必须校验**数组长度与元素类型是否与当前端点、当前 sort 匹配，
// 不匹配返回 400 INVALID_CURSOR（而非 500）。

// SortKey 描述一个排序键的类型，用于游标元素的类型校验。
type SortKey int

const (
	SortKeyTime SortKey = iota // 时间字符串（ISO8601）
	SortKeyText                // 文本（title）
	SortKeyInt                 // 整数（id）
)

// SortSpec 是一组排序键的定义。
type SortSpec struct {
	Keys []SortKey
	// Desc 表示整体降序（行值比较的方向由 SQL 里的 < / > 决定，这里只记录语义）。
	Desc bool
}

// ListSort 是 6.2 允许的 sort 取值（白名单），白名单外返回 400 UNKNOWN_FIELD。
type ListSort string

const (
	SortUpdated ListSort = "updated"
	SortCreated ListSort = "created"
	SortTitle   ListSort = "title"
	// 【第三十八轮】SortDaily 是**每日笔记列表专用**的排序键：按映射日期
	// （`daily_notes.date`）排，而不是按笔记自己的 updated_at / created_at。
	//
	// 为什么值得单开一个键：每日笔记的**身份就是日期**（标题可以随便改，
	// 日期改不了），列表顺序唯一有意义的就是日期本身。若沿用 sort=updated，
	// 用户补写三个月前的一篇日记，它会跳到列表最前面 —— 时间线被打乱，
	// "回顾"就废了（Craft 的 Daily Notes / Logseq 的 Journal 都按日期排）。
	//
	// 与回收站列表自带 SortSpec（[deleted_at, id]，不吃 sort 参数）是同一类
	// 情形：**视图自己有唯一的正确顺序**时，不把通用排序键硬套上去。
	SortDaily ListSort = "daily"
	// 【第三十九轮】SortManual 是**手动排序**键：按 `notes.position` 升序
	// （用户拖出来的顺序），置顶仍前置（设计书 1673–1686：置顶是排序优先级）。
	//
	// 口径（用户第三十八轮提问、第三十九轮裁定"全局任意列表可拖"）：
	//   · position 是**全局一条序**，不按文件夹分段 —— 同一篇在"全部笔记"与
	//     "工作"文件夹里必须是同一个相对位置，否则"移动文件夹"要重排位置、
	//     两个列表对同一篇给出不同顺序；
	//   · 每个列表视图都是这条全局序的**过滤视图**：在标签视图里把一篇拖到
	//     最前，它全局序上落在该标签内前一篇与后一篇之间；
	//   · 方向唯一（升序），`order` 参数被忽略（见 ListNotes 里的强制）；
	//   · 每日笔记列表不参与（SortDaily 按日期，日期即身份，第 38 轮口径）。
	//
	// 数值方案与冲突重排见 migrations/005_note_position.sql 与
	// services/noteReorder.go。
	SortManual ListSort = "manual"
)

// sortSpecOf 返回该 sort 对应的游标排序键数组（3.3 的对照表）。
//
// 【M3 第 4 批 · UI 修复】首个键恒为 `is_pinned`（整数，0/1）。
//
// 原因：置顶的语义是"**在当前列表内排最前**"（排序优先级），而不是"又一个
// 筛选维度"。SQL 的 ORDER BY 因此变成 `is_pinned DESC, <排序键>, id`，
// 而 3.3 规定游标元素必须与 ORDER BY 的排序键**一一对应、顺序一致**，
// 故游标数组必须在最前面补上 is_pinned，否则末页判断与续拉会整体错位
// （多取一条截断出来的那条，其 is_pinned 不再能被游标表达）。
//
// 注意 is_pinned 段**恒为 DESC**：置顶永远在最前，不随 order=asc 反转 ——
// 升序时"置顶的仍在最前"正是置顶的定义。
func sortSpecOf(s ListSort) SortSpec {
	switch s {
	case SortCreated:
		return SortSpec{Keys: []SortKey{SortKeyInt, SortKeyTime, SortKeyInt}}
	case SortTitle:
		return SortSpec{Keys: []SortKey{SortKeyInt, SortKeyText, SortKeyInt}}
	case SortDaily:
		// 第二个键是**日期文本**（YYYY-MM-DD），字典序即时间序。
		return SortSpec{Keys: []SortKey{SortKeyInt, SortKeyText, SortKeyInt}}
	case SortManual:
		// 三个键全是整数：is_pinned、position、id。position 唯一性不保证
		// （拖拽中点插入可能撞车，撞车时按 id 决胜），故 id 仍是末键。
		return SortSpec{Keys: []SortKey{SortKeyInt, SortKeyInt, SortKeyInt}}
	default:
		return SortSpec{Keys: []SortKey{SortKeyInt, SortKeyTime, SortKeyInt}}
	}
}

// ParseSort 校验并归一化 sort 参数；白名单外返回 400 UNKNOWN_FIELD。
func ParseSort(raw string) (ListSort, *apierr.Error) {
	switch raw {
	case "", "updated":
		return SortUpdated, nil
	case "created":
		return SortCreated, nil
	case "title":
		return SortTitle, nil
	case "daily":
		return SortDaily, nil
	case "manual":
		return SortManual, nil
	}
	return "", apierr.New(apierr.UnknownField, "未知排序字段: "+raw)
}

// EncodeCursor 把排序键数组编码为 3.3 的不透明游标。
// 返回空串表示"没有下一页"（列表末页 cursor 为 null）。
func EncodeCursor(vals []interface{}) (string, error) {
	if len(vals) == 0 {
		return "", nil
	}
	b, err := json.Marshal(vals)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// DecodeCursor 解码并校验游标。
//
// 校验规则（3.3）：长度必须与 spec 一致，元素类型必须与 spec 逐位匹配。
// 任一不符 → 400 INVALID_CURSOR。
func DecodeCursor(raw string, spec SortSpec) ([]interface{}, *apierr.Error) {
	if raw == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, apierr.New(apierr.InvalidCursor, "游标格式非法")
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(b, &arr); err != nil {
		return nil, apierr.New(apierr.InvalidCursor, "游标格式非法")
	}
	if len(arr) != len(spec.Keys) {
		return nil, apierr.New(apierr.InvalidCursor,
			"游标元素个数应为 "+strconv.Itoa(len(spec.Keys))+"，实际 "+strconv.Itoa(len(arr)))
	}
	out := make([]interface{}, 0, len(arr))
	for i, rawEl := range arr {
		// json.Unmarshal 到 interface{} 会把数字统一解析成 float64，
		// 这里额外用 UseNumber 之前的形态判断：JSON 原生类型即可区分。
		var v interface{}
		if err := json.Unmarshal(rawEl, &v); err != nil {
			return nil, apierr.New(apierr.InvalidCursor, "游标第 "+strconv.Itoa(i+1)+" 个元素非法")
		}
		switch spec.Keys[i] {
		case SortKeyInt:
			f, ok := v.(float64)
			if !ok || f != float64(int64(f)) {
				return nil, apierr.New(apierr.InvalidCursor,
					"游标第 "+strconv.Itoa(i+1)+" 个元素应为整数")
			}
			out = append(out, int64(f))
		case SortKeyTime, SortKeyText:
			s, ok := v.(string)
			if !ok {
				return nil, apierr.New(apierr.InvalidCursor,
					"游标第 "+strconv.Itoa(i+1)+" 个元素应为字符串")
			}
			out = append(out, s)
		}
	}
	return out, nil
}

// ParseLimit 校验 limit（3.3：硬上限 200，默认 50）。
func ParseLimit(raw string) (int, *apierr.Error) {
	if raw == "" {
		return 50, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, apierr.New(apierr.InvalidArgument, "limit 必须是正整数")
	}
	if n > 200 {
		return 0, apierr.New(apierr.InvalidArgument, "limit 不得超过 200（3.3）")
	}
	return n, nil
}

// ParseOrder 校验 order 参数，默认 desc。
func ParseOrder(raw string) bool {
	return strings.ToLower(raw) != "asc"
}
