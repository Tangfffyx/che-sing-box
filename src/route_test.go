package main

// 中转与 WARP：对接串解析、落地标识、规则名、配置生成（含 sing-box check）、互斥与清理。

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParsePairing(t *testing.T) {
	cases := []struct {
		in         string
		ok         bool
		host       string
		port       int
		user, pass string
	}{
		{"socks5://u:p@1.2.3.4:1080", true, "1.2.3.4", 1080, "u", "p"},
		{"  socks5://u:p%40x@1.2.3.4:1080#香港  ", true, "1.2.3.4", 1080, "u", "p@x"},
		{"socks5://u:a/b@1.2.3.4:1080", true, "1.2.3.4", 1080, "u", "a/b"},
		{"socks5://[2001:db8::1]:1080", true, "2001:db8::1", 1080, "", ""},
		{"SOCKS5://u@example.com:9000/", true, "example.com", 9000, "u", ""},
		{"socks5://u:p@1.2.3.4", false, "", 0, "", ""},
		{"socks5://u:p@1.2.3.4:70000", false, "", 0, "", ""},
		{"http://u:p@1.2.3.4:1080", false, "", 0, "", ""},
		{"1.2.3.4:1080", false, "", 0, "", ""},
	}
	for _, c := range cases {
		l, ok := parsePairing(c.in)
		if ok != c.ok || ok && (l.Server != c.host || l.Port != c.port || l.User != c.user || l.Pass != c.pass) {
			t.Errorf("%q → %+v %v", c.in, l, ok)
		}
	}
}

func TestLandingLabelAndRuleName(t *testing.T) {
	for _, l := range []string{"香港", "sg", "jp-1", "US_2"} {
		if !validLandingLabel(l) {
			t.Errorf("%q 应合法", l)
		}
	}
	for _, l := range []string{"", "香 港", "a@b", "a/b", "a:b", `a"b`, "a'b", "x-to-y"} {
		if validLandingLabel(l) {
			t.Errorf("%q 应不合法", l)
		}
	}
	for in, want := range map[string]string{
		"openai": "geosite-openai", " geosite-openai.srs ": "geosite-openai",
		"category-ai-!cn": "geosite-category-ai-!cn",
	} {
		if got, err := normalizeRuleName(in); err != nil || got != want {
			t.Errorf("%q → %q %v", in, got, err)
		}
	}
	for _, in := range []string{"https://x/geosite-a.srs", "a b$", "中文"} {
		if _, err := normalizeRuleName(in); err == nil {
			t.Errorf("%q 应报错", in)
		}
	}
	if ruleDisplay("geosite-netflix") != "Netflix" || ruleDisplay("geosite-openai") != "自定义：openai" {
		t.Error("显示名不对")
	}
}

// fakeRule 用 sing-box 把一个小名单编译成 .srs，放到 che 的名单目录
func fakeRule(t *testing.T, bin, file string) {
	t.Helper()
	os.MkdirAll(pathRules(), 0o755)
	src := filepath.Join(t.TempDir(), "r.json")
	os.WriteFile(src, []byte(`{"version":3,"rules":[{"domain_suffix":["example.com"]}]}`), 0o644)
	if out, err := exec.Command(bin, "rule-set", "compile", "-o", rulePath(file), src).CombinedOutput(); err != nil {
		t.Fatalf("编译名单失败：%v %s", err, out)
	}
}

func fakeWarp() Warp {
	k, _ := ecdh.X25519().GenerateKey(rand.Reader)
	p, _ := ecdh.X25519().GenerateKey(rand.Reader)
	return Warp{
		PrivateKey: base64.StdEncoding.EncodeToString(k.Bytes()),
		PeerPublic: base64.StdEncoding.EncodeToString(p.PublicKey().Bytes()),
		Address:    []string{"172.16.0.2/32", "2606:4700:110:8a36::1/128"},
		Reserved:   []int{1, 2, 3},
	}
}

func TestRouteConfig(t *testing.T) {
	s := testState(t)
	bin := os.Getenv("CHE_TEST_SINGBOX")
	s.Users = append(s.Users,
		User{Name: "hann", Key: newKey(), Nodes: []string{"hy2-443-to-香港"}},
		User{Name: "joe", Key: newKey(), AllNodes: true},
		User{Name: "amy", Key: newKey(), Nodes: []string{"hy2-443"}},
	)
	upsertLanding(s, Landing{Label: "香港", Server: "1.2.3.4", Port: 1080, User: "u", Pass: "p"})
	upsertLanding(s, Landing{Label: "sg", Server: "5.6.7.8", Port: 1080})
	s.Relays = []Relay{{ID: "hy2-443-to-香港", Node: "hy2-443", Landing: "香港"}, {ID: "reality-8443-to-sg", Node: "reality-8443", Landing: "sg"}}
	setRules(s, []string{"geosite-netflix", "geosite-google"}, "sg")
	setRules(s, []string{"geosite-openai"}, "")
	s.Warp = fakeWarp()
	if bin != "" {
		for _, f := range []string{"geosite-netflix", "geosite-google", "geosite-openai"} {
			fakeRule(t, bin, f)
		}
	} else {
		os.MkdirAll(pathRules(), 0o755)
		for _, f := range []string{"geosite-netflix", "geosite-google", "geosite-openai"} {
			os.WriteFile(rulePath(f), []byte("SRS"), 0o644)
		}
	}

	cfg := buildConfig(s)
	data, _ := json.Marshal(cfg)
	js := string(data)
	// 中转账号写在源节点里，和源节点账号不同
	var hy2Users []string
	for _, in := range cfg["inbounds"].([]any) {
		if m := in.(map[string]any); m["tag"] == "hy2-443" {
			for _, u := range m["users"].([]map[string]any) {
				hy2Users = append(hy2Users, u["name"].(string))
			}
		}
	}
	// 账号名里的中文落地标识换成固定的字母数字，同一标识永远一样
	rid := asciiNodeID("hy2-443-to-香港")
	if !strings.HasPrefix(rid, "hy2-443-to-") || len(rid) != len("hy2-443-to-")+6 || rid != asciiNodeID("hy2-443-to-香港") || asciiNodeID("hy2-443-to-sg") != "hy2-443-to-sg" {
		t.Errorf("账号名转换不对：%s", rid)
	}
	want := "hy2-443,joe@hy2-443,amy@hy2-443," + rid + ",hann@" + rid + ",joe@" + rid
	if got := strings.Join(hy2Users, ","); got != want {
		t.Errorf("hy2 账号：%s", got)
	}
	// 客户端里的节点名仍显示中文；mieru 发送的用户名不含中文
	mn := Node{ID: "mieru-8080", Proto: "mieru", Port: 8080, Salt: "d"}
	e := buildExport(&mn, credForID(s.User("hann"), &mn, "mieru-8080-to-香港"), "1.2.3.4")
	mid := asciiNodeID("mieru-8080-to-香港")
	if e.Name != "hann@mieru-8080-to-香港" || !strings.Contains(e.QX, "username=hann@"+mid+",") || !strings.Contains(e.QX, "tag=hann@mieru-8080-to-香港") ||
		!strings.Contains(e.Clash, `username: "hann@`+mid+`"`) || !strings.HasPrefix(e.Link, "mierus://hann%40"+mid+":") {
		t.Errorf("mieru 中转导出：%+v", e)
	}
	if c1, c2 := credFor(s.Admin(), s.Node("hy2-443")), credForID(s.Admin(), s.Node("hy2-443"), "hy2-443-to-香港"); c1.Password == c2.Password {
		t.Error("中转节点密码应和源节点不同")
	}
	// 优先级：全部流量中转 → 部分流量中转 → WARP 按网站
	rules := cfg["route"].(map[string]any)["rules"].([]any)
	order := []string{}
	for _, r := range rules[1:] {
		order = append(order, r.(map[string]any)["outbound"].(string))
	}
	if got := strings.Join(order, ","); got != "landing-香港,landing-sg,landing-sg,warp" {
		t.Errorf("规则顺序：%s", got)
	}
	if !strings.Contains(js, `"servers":[{"tag":"dns","type":"local"}]`) || strings.Contains(js, "1.1.1.1") {
		t.Errorf("DNS 应使用机器自己的：%v", cfg["dns"])
	}
	if cfg["route"].(map[string]any)["final"] != "direct" || !strings.Contains(js, `"persistent_keepalive_interval":25`) {
		t.Error("WARP 按网站时出口默认应直连，且保活 25 秒")
	}
	if bin != "" {
		checkState(t, s)
	}

	// 每种协议都能做中转（中文落地标识写进账号名也要能通过检查）
	saved := s.Relays
	for _, n := range s.Nodes {
		s.Relays = append(s.Relays, Relay{ID: n.ID + "-to-香港", Node: n.ID, Landing: "香港"})
	}
	if bin != "" {
		checkState(t, s)
	}
	s.Relays = saved

	// 全部出口走 WARP
	s.Warp.Global = true
	s.Warp.Endpoint = "162.159.192.1:2408"
	cfg = buildConfig(s)
	rules = cfg["route"].(map[string]any)["rules"].([]any)
	last := rules[len(rules)-1].(map[string]any)
	if cfg["route"].(map[string]any)["final"] != "direct" || last["outbound"] != "warp" || last["inbound"] == nil ||
		strings.Count(mustJSON(cfg), `"outbound":"warp"`) != 1 {
		t.Errorf("全局 WARP：默认出口仍是直连（否则查不到 WARP 地址），用户流量全部走 WARP，不需要单独的网站规则：%v", rules)
	}
	if bin != "" {
		checkState(t, s)
	}

	// 没有节点：规则保留，但不连 WARP
	nodes := s.Nodes
	s.Nodes = nil
	if strings.Contains(mustJSON(buildConfig(s)), "wireguard") || !s.Warp.Global || len(s.Rules) == 0 {
		t.Error("没有节点时不应连 WARP，规则和全局开关应保留")
	}
	s.Nodes = nodes

	// 名单没下载下来：先不写这条规则，配置照样能通过
	os.Remove(rulePath("geosite-google"))
	if strings.Contains(mustJSON(buildConfig(s)), `"geosite-google"`) {
		t.Error("缺失的名单不应写进配置")
	}

	// 没有规则也没开全局：不写 WARP
	s.Warp.Global = false
	s.Rules = nil
	if strings.Contains(mustJSON(buildConfig(s)), "wireguard") {
		t.Error("不用 WARP 时不应写 WireGuard")
	}
	if bin != "" {
		checkState(t, s)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestCleanupRoutes(t *testing.T) {
	s := testState(t)
	s.Users = append(s.Users, User{Name: "hann", Key: newKey(), Nodes: []string{"hy2-443-to-香港", "anytls-443"}})
	upsertLanding(s, Landing{Label: "香港", Server: "1.2.3.4", Port: 1080})
	upsertLanding(s, Landing{Label: "sg", Server: "5.6.7.8", Port: 1080})
	upsertLanding(s, Landing{Label: "jp", Server: "9.9.9.9", Port: 1080})
	s.Relays = []Relay{{ID: "hy2-443-to-香港", Node: "hy2-443", Landing: "香港"}}
	setRules(s, []string{"geosite-netflix"}, "sg")

	// 落地标识相同就是同一台：新对接串直接更新
	upsertLanding(s, Landing{Label: "sg", Server: "6.6.6.6", Port: 2080})
	if len(s.Landings) != 3 || s.Landing("sg").Server != "6.6.6.6" {
		t.Errorf("更新落地机不对：%+v", s.Landings)
	}
	// 同一网站只有一个去向
	setRules(s, []string{"geosite-netflix"}, "")
	if len(s.Rules) != 1 || s.Rule("geosite-netflix").Landing != "" {
		t.Errorf("切换去向不对：%+v", s.Rules)
	}
	setRules(s, []string{"geosite-netflix"}, "sg")

	// 卸载源节点：中转跟着删、用户的分配跟着清；没人用的落地机自动清理
	s.Nodes = s.Nodes[:1] // 只留 anytls-443
	cleanupRoutes(s)
	if len(s.Relays) != 0 || s.User("hann").HasNode("hy2-443-to-香港") || !s.User("hann").HasNode("anytls-443") {
		t.Errorf("卸载节点后中转应删除：%+v %+v", s.Relays, s.User("hann").Nodes)
	}
	if len(s.Landings) != 1 || s.Landing("sg") == nil {
		t.Errorf("只应保留还在用的落地机：%+v", s.Landings)
	}
}
