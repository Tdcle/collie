package collie

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSnapshotExcerpt(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"formatted", "## **日报**\n\n- `origin/main` 上的 [更新](https://example.org/news)\n| 项目 | 结果 |\n| :--- | ---: |\n| 总计 | 4 |", "日报 origin/main 上的 更新 项目 结果 总计 4"},
		{"rich blocks", "处理前\n```metrics\n时间 | 12:00\n```\n> ~~~steps\n> [x] done\n> ~~~\n**处理后**", "处理前 [代码块] [代码块] 处理后"},
		{"long fence", "````go\na\n```\nb\n````\n保留", "[代码块] 保留"},
		{"unclosed", "**结果\n```metrics\n未完成 | 1", "结果 [代码块]"},
		{"code only", "```go\nreturn 1\n```", "[代码块]"},
		{"clip after formatting", "**" + strings.Repeat("测", 90) + "**", strings.Repeat("测", 80) + " …"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := snapshotExcerpt(tc.text)
			if got != tc.want || !utf8.ValidString(got) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
