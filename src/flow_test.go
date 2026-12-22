package main

// 端到端：模拟用户输入，走一遍「安装节点」「导出配置」「卸载节点」。
// 需要联网（Reality 测速、取公网 IP），设置 CHE_TEST_NET=1 才运行。

import (
	"bufio"
	"bytes"
	"os"
	"strings"
	"testing"
)

func feed(input string) *bytes.Buffer {
	stdin = bufio.NewReader(strings.NewReader(input))
	buf := &bytes.Buffer{}
	out = buf
	return buf
}

func TestNodeFlow(t *testing.T) {
	if os.Getenv("CHE_TEST_NET") == "" {
		t.Skip("设置 CHE_TEST_NET=1 运行联网端到端测试")
	}
	bin := singboxForTest(t)
	cheDir = t.TempDir()
	defer func() { out = os.Stdout }()

	// 极速配置一次装 9 个协议
	buf := feed("1+2+3+4+5+6+7+8+9\n\nws.example.com\n\n\n\n")
	installNodesMenu()
	s, _ := loadState()
	if len(s.Nodes) != 9 {
		t.Fatalf("应装 9 个节点，实际 %d\n%s", len(s.Nodes), buf.String())
	}
	if err := checkConfig(bin, pathConfig()); err != nil {
		t.Fatal(err)
	}
	text := ansiRegex.ReplaceAllString(buf.String(), "")
	for _, want := range []string{"anytls://", "hysteria2://", "vless://", "mierus://", "ss://", "tuic://", "trojan://", "socks5://", "节点已安装"} {
		if !strings.Contains(text, want) {
			t.Errorf("输出缺少 %s", want)
		}
	}
	t.Log(text)

	// 再装一个 anytls（自定义参数、回车用推荐端口和域名）
	feed("1\nc\n\n\n\n\n")
	installNodesMenu()
	s, _ = loadState()
	if len(s.Nodes) != 10 {
		t.Fatalf("应有 10 个节点，实际 %d", len(s.Nodes))
	}

	// 卸载两个节点
	feed("1+2\n\n")
	removeNodesMenu()
	s, _ = loadState()
	if len(s.Nodes) != 8 {
		t.Fatalf("应剩 8 个节点，实际 %d", len(s.Nodes))
	}
	if err := checkConfig(bin, pathConfig()); err != nil {
		t.Fatal(err)
	}
}
