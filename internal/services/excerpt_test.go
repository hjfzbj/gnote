package services

// B5：摘要按码点截断，不得切出半个汉字。

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExcerptOfCutsOnRuneBoundary(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want int // 期望摘要的码点数（cleanExcerpt 会压缩空白，这里用无空白输入）
	}{
		{name: "短文本原样", in: "中文短句", want: 4},
		{name: "正好 200 汉字", in: strings.Repeat("中", 200), want: 200},
		{name: "201 汉字截断", in: strings.Repeat("中", 201), want: 200},
		{name: "emoji 不劈开", in: strings.Repeat("😀", 250), want: 200},
		{name: "混合文本", in: strings.Repeat("a中", 150), want: 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExcerptOf(tc.in)
			if !utf8.ValidString(got) {
				t.Fatalf("摘要不是合法 UTF-8：%q", got)
			}
			if n := utf8.RuneCountInString(got); n != tc.want {
				t.Fatalf("摘要码点数 = %d，期望 %d", n, tc.want)
			}
		})
	}
}
