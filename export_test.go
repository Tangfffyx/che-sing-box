package main

// 导出格式与旧脚本 sb.sh v8.0.5 逐字对照。
// testdata/export_golden.txt 由旧脚本的 _export_build_node_lines 用同一组参数生成。

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

const testUUID = "11111111-1111-4111-8111-111111111111"

var goldenCases = map[string]struct {
	n Node
	c Cred
}{
	"reality":  {Node{ID: "reality-443", Proto: "vless-reality", Port: 443, SNI: "www.microsoft.com", ShortID: "abcd1234", RealityPublic: "PUBKEYabc-_"}, Cred{Name: "reality-443", UUID: testUUID}},
	"anytls":   {Node{ID: "anytls-443", Proto: "anytls", Port: 443, SNI: "www.bing.com"}, Cred{Name: "hann@anytls-443", Password: "Pass123abc"}},
	"ss":       {Node{ID: "ss-80", Proto: "shadowsocks", Port: 80, SSKey: "MDEyMzQ1Njc4OWFiY2RlZg=="}, Cred{Name: "ss-80", Password: "ZmVkY2JhOTg3NjU0MzIxMA=="}},
	"trojan":   {Node{ID: "trojan-8443", Proto: "trojan", Port: 8443, SNI: "a.com"}, Cred{Name: "trojan-8443", Password: "Tro123"}},
	"hy2gecko": {Node{ID: "hy2-443", Proto: "hysteria2", Port: 443, SNI: "b.com", ObfsType: "gecko", ObfsPass: "obfsPW12", HopStart: 42310, HopEnd: 45545}, Cred{Name: "hy2-443", Password: "Hy2pass"}},
	"hy2sal":   {Node{ID: "hy2-8443", Proto: "hysteria2", Port: 8443, SNI: "b.com", ObfsType: "salamander", ObfsPass: "obfsPW12"}, Cred{Name: "hann@hy2-8443", Password: "Hy2pass"}},
	"hy2none":  {Node{ID: "hy2-2053", Proto: "hysteria2", Port: 2053, SNI: "b.com"}, Cred{Name: "hy2-2053", Password: "Hy2pass"}},
	"tuic":     {Node{ID: "tuic-443", Proto: "tuic", Port: 443, SNI: "c.com"}, Cred{Name: "tuic-443", UUID: testUUID, Password: "Tuicpass"}},
	"mieru":    {Node{ID: "mieru-80", Proto: "mieru", Port: 80}, Cred{Name: "hann@mieru-80", Password: "Mieru123"}},
	"socks":    {Node{ID: "socks-1080", Proto: "socks", Port: 1080}, Cred{Name: "socks-1080", Password: "Socks123"}},
}

func TestExportMatchesOldScript(t *testing.T) {
	f, err := os.Open("testdata/export_golden.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	count := 0
	for sc.Scan() {
		parts := strings.SplitN(sc.Text(), "|", 4)
		if len(parts) != 4 {
			continue
		}
		tc, ok := goldenCases[parts[0]]
		if !ok {
			t.Fatalf("未知用例 %s", parts[0])
		}
		e := buildExport(&tc.n, tc.c, parts[1])
		got := map[string]string{"LINK": e.Link, "CLASH": e.Clash, "QX": e.QX}[parts[2]]
		if got != parts[3] {
			t.Errorf("%s %s %s\n 旧: %s\n 新: %s", parts[0], parts[1], parts[2], parts[3], got)
		}
		count++
	}
	if count != 60 {
		t.Fatalf("对照条数 %d，应为 60", count)
	}
}

func TestSocksPairingEncoding(t *testing.T) {
	n := Node{ID: "socks-1080", Proto: "socks", Port: 1080}
	e := buildExport(&n, Cred{Name: "socks-1080", Password: "p/w+1=2"}, "127.0.0.1")
	if e.Link != "socks5://socks-1080:p%2Fw%2B1%3D2@127.0.0.1:1080" || !e.IsSocks {
		t.Fatal(e.Link)
	}
}
