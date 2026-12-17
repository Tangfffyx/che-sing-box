package main

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

// 输入框：删除键按字删、按显示宽度擦除，删到开头就停住
func TestEditLine(t *testing.T) {
	cases := []struct{ in, want, echo string }{
		{"美国\r", "美国", "美国\r\n"},
		{"美国\x7f\r", "美", "美国\b\b  \b\b\r\n"},
		{"ab\x7f\x7f\x7f\x7f\r", "", "ab\b \b\b \b\r\n"}, // 多按的删除键不再往回擦
		{"a\x1b[Db\r", "ab", "ab\r\n"},                   // 方向键忽略
		{"香港 sg\x15x\r", "x", "香港 sg\b \b\b \b\b \b\b\b  \b\b\b\b  \b\bx\r\n"},
	}
	for _, c := range cases {
		var w bytes.Buffer
		got, ok := editLine(bufio.NewReader(strings.NewReader(c.in)), &w)
		if !ok || got != c.want || w.String() != c.echo {
			t.Errorf("%q → %q %v，回显 %q", c.in, got, ok, w.String())
		}
	}
	if _, ok := editLine(bufio.NewReader(strings.NewReader("ab\x03")), &bytes.Buffer{}); ok {
		t.Error("Ctrl+C 应返回 ok=false")
	}
}
