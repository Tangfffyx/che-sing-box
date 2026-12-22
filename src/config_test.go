package main

// 配置生成：9 个协议的各种组合生成的配置都必须通过 sing-box check。
// 需要环境变量 CHE_TEST_SINGBOX 指向带 mieru 的 sing-box（CI 会自动下载）；没有时跳过。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testState(t *testing.T) *State {
	t.Helper()
	cheDir = t.TempDir()
	s := newState()
	priv, pub := realityKeypair()
	s.Nodes = []Node{
		{ID: "anytls-443", Proto: "anytls", Port: 443, SNI: "www.bing.com", Salt: "a"},
		{ID: "hy2-443", Proto: "hysteria2", Port: 443, SNI: "www.bing.com", Salt: "b", ObfsType: "gecko", ObfsPass: "obfs1234", HopStart: 30000, HopEnd: 33000},
		{ID: "hy2-8443", Proto: "hysteria2", Port: 8443, SNI: "www.bing.com", Salt: "b2", ObfsType: "salamander", ObfsPass: "obfs1234"},
		{ID: "hy2-2053", Proto: "hysteria2", Port: 2053, SNI: "www.bing.com", Salt: "b3"},
		{ID: "reality-8443", Proto: "vless-reality", Port: 8443, SNI: "www.microsoft.com", Salt: "c", RealityPrivate: priv, RealityPublic: pub, ShortID: "abcd1234"},
		{ID: "mieru-8080", Proto: "mieru", Port: 8080, Salt: "d"},
		{ID: "ss-8880", Proto: "shadowsocks", Port: 8880, Salt: "e", SSKey: "MDEyMzQ1Njc4OWFiY2RlZg=="},
		{ID: "tuic-2083", Proto: "tuic", Port: 2083, SNI: "www.bing.com", Salt: "f"},
		{ID: "trojan-2053", Proto: "trojan", Port: 2053, SNI: "www.bing.com", Salt: "g"},
		{ID: "ws-2087", Proto: "vless-ws", Port: 2087, SNI: "ws.example.com", Path: "/abc123", CDN: "104.16.1.1", Salt: "i"},
		{ID: "socks-1080", Proto: "socks", Port: 1080, Salt: "h"},
	}
	if err := ensureCerts(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func singboxForTest(t *testing.T) string {
	bin := os.Getenv("CHE_TEST_SINGBOX")
	if bin == "" {
		t.Skip("未设置 CHE_TEST_SINGBOX，跳过 sing-box check")
	}
	return bin
}

func checkState(t *testing.T, s *State) {
	t.Helper()
	bin := singboxForTest(t)
	data, err := renderConfig(s)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(cheDir, "config.json")
	os.WriteFile(p, data, 0o600)
	if err := checkConfig(bin, p); err != nil {
		t.Fatalf("sing-box check 未通过：%v\n%s", err, data)
	}
}

func TestConfigAllProtocols(t *testing.T) {
	orig := hasIPv4Route
	defer func() { hasIPv4Route = orig }()
	for _, v4 := range []bool{true, false} {
		hasIPv4Route = func() bool { return v4 }
		checkState(t, testState(t))
	}
}

func TestConfigEmptyAndSingle(t *testing.T) {
	s := testState(t)
	all := s.Nodes
	s.Nodes = nil
	checkState(t, s)
	for _, n := range all {
		s.Nodes = []Node{n}
		checkState(t, s)
	}
}

func TestConfigRedLines(t *testing.T) {
	s := testState(t)
	data, _ := renderConfig(s)
	text := string(data)
	for _, bad := range []string{"up_mbps", "down_mbps", "max_time_difference", "kernel_tx", "kernel_rx", "zero_rtt"} {
		if strings.Contains(text, bad) {
			t.Errorf("配置里不应出现 %s", bad)
		}
	}
	var cfg struct {
		Inbounds []map[string]any `json:"inbounds"`
		Route    struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
		NTP map[string]any `json:"ntp"`
	}
	json.Unmarshal(data, &cfg)
	if cfg.Route.Rules[0]["action"] != "sniff" {
		t.Error("路由最前面应为嗅探")
	}
	if cfg.NTP != nil {
		t.Error("本机时间准确时不应开启对时")
	}
	s.Server.NTP = true
	data, _ = renderConfig(s)
	cfg.NTP = nil
	json.Unmarshal(data, &cfg)
	if cfg.NTP["server"] != "time.apple.com" {
		t.Error("时间不准时应开启对时，服务器为 time.apple.com")
	}
	checkState(t, s)
	for _, in := range cfg.Inbounds {
		// TCP 协议开 TCP Fast Open，Hysteria2、TUIC 走 UDP 不写
		udp := in["type"] == "hysteria2" || in["type"] == "tuic"
		if tfo, _ := in["tcp_fast_open"].(bool); tfo == udp {
			t.Errorf("%s 的 tcp_fast_open 不对：%v", in["type"], in["tcp_fast_open"])
		}
		tls, _ := in["tls"].(map[string]any)
		switch in["type"] {
		case "anytls", "trojan":
			if _, ok := tls["alpn"]; ok {
				t.Errorf("%s 不应写死 alpn", in["type"])
			}
		case "hysteria2":
			if in["ignore_client_bandwidth"] != true {
				t.Error("hysteria2 应忽略客户端带宽")
			}
		case "tuic":
			if in["congestion_control"] != "bbr" {
				t.Error("tuic 应为 bbr")
			}
		case "vless":
			u := in["users"].([]any)[0].(map[string]any)
			if tr, ok := in["transport"].(map[string]any); ok { // vless-ws
				if _, has := u["flow"]; has || tr["type"] != "ws" || tr["path"] != "/abc123" || tls["enabled"] != true {
					t.Errorf("vless-ws 入站不对：%v", in)
				}
				continue
			}
			if u["flow"] != "xtls-rprx-vision" {
				t.Error("reality 应使用 vision 流控")
			}
		}
	}
}

func TestStateRoundTrip(t *testing.T) {
	s := testState(t)
	if err := saveState(s); err != nil {
		t.Fatal(err)
	}
	s2, err := loadState()
	if err != nil {
		t.Fatal(err)
	}
	if len(s2.Nodes) != len(s.Nodes) || s2.Admin() == nil || s2.Admin().Key != s.Admin().Key {
		t.Fatal("清单读写不一致")
	}
	if s2.Nodes[0].Proto != "anytls" || s2.Nodes[len(s2.Nodes)-1].Proto != "socks" {
		t.Fatal("节点应按协议顺序排列")
	}
	if err := updateState(func(s *State) error { s.Server.PublicIP = "1.2.3.4"; return nil }); err != nil {
		t.Fatal(err)
	}
	s3, _ := loadState()
	if s3.Server.PublicIP != "1.2.3.4" {
		t.Fatal("updateState 未保存")
	}
}

func TestPortTaken(t *testing.T) {
	s := testState(t)
	if !portTakenByNode(s, "trojan", 443) { // anytls-443 占了 TCP 443
		t.Error("TCP 443 应已被占用")
	}
	if portTakenByNode(s, "tuic", 8880) == false { // ss-8880 同时占 TCP 和 UDP
		t.Error("UDP 8080 应已被 SS 占用")
	}
	if portTakenByNode(s, "tuic", 2096) {
		t.Error("UDP 2096 应空闲")
	}
}

func TestHopRanges(t *testing.T) {
	s := testState(t)
	if hopRangeValid(1000, 2000, 443) || hopRangeValid(40000, 30000, 443) || hopRangeValid(30000, 40000, 35000) || !hopRangeValid(30000, 40000, 443) {
		t.Error("跳跃范围校验不对")
	}
	if !hopRangeUsed(s, 32000, 34000, "") || hopRangeUsed(s, 32000, 34000, "hy2-443") || hopRangeUsed(s, 40000, 41000, "") {
		t.Error("跳跃范围冲突判断不对")
	}
	for i := 0; i < 200; i++ {
		a, b, ok := randomHopRange(s, 443, "", nil)
		if !ok || !hopRangeValid(a, b, 443) || hopRangeUsed(s, a, b, "") {
			t.Fatalf("随机范围不合格：%d-%d", a, b)
		}
	}
}

func TestHelpers(t *testing.T) {
	if displayWidth(cG+"● 已安装"+cNC) != 8 || displayWidth("anytls") != 6 {
		t.Error("显示宽度计算不对")
	}
	if !versionNewer("1.14.9", "1.14.8") || versionNewer("1.14.8", "1.14.8") || !versionNewer("1.15.0", "1.14.10") {
		t.Error("版本比较不对")
	}
	if got := parseSelections("1+3, 3，2 1"); strings.Join(got, ",") != "1,3,2" {
		t.Error(got)
	}
	if _, bad := parseIndexes("1+9", 8); bad != "9" {
		t.Error("应识别无效编号")
	}
	priv, pub := realityKeypair()
	if p2, err := realityPublicFrom(priv); err != nil || p2 != pub {
		t.Error("由私钥算公钥不对")
	}
	if q, err := renderQR("hysteria2://abc@1.2.3.4:443/?sni=a.com#x"); err != nil || !strings.Contains(q, "▀") {
		t.Error("二维码生成失败")
	}
}

func TestTrimLog(t *testing.T) {
	cheDir = t.TempDir()
	p := filepath.Join(cheDir, "x.log")
	line := strings.Repeat("a", 99) + "\n"
	os.WriteFile(p, []byte(strings.Repeat(line, (logMaxBytes/100)+500)), 0o644)
	trimLog(p)
	st, _ := os.Stat(p)
	if st.Size() > logKeepBytes || st.Size() < logKeepBytes-200 {
		t.Fatalf("裁剪后大小 %d", st.Size())
	}
	b, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(b), "aaa") {
		t.Fatal("裁剪后应从整行开始")
	}
}

func TestDefaultPorts(t *testing.T) {
	cheDir = t.TempDir()
	s := newState()
	want := map[string]int{"anytls": 443, "hysteria2": 443, "vless-reality": 443, "tuic": 443, "trojan": 443, "vless-ws": 443, "mieru": 8080, "shadowsocks": 8880, "socks": 1080}
	for _, p := range protos {
		if p.Ports[0] != want[p.Name] {
			t.Errorf("%s 首选端口 %d，应为 %d", p.Name, p.Ports[0], want[p.Name])
		}
		for _, port := range p.Ports {
			if port == 80 {
				t.Errorf("%s 不应使用 80 端口", p.Name)
			}
		}
	}
	// 同为 TCP：anytls 占了 443，reality 顺延到 8443 并说明原因；UDP 的 hy2 不受影响
	s.Nodes = []Node{{ID: "anytls-443", Proto: "anytls", Port: 443}}
	if port, _ := autoPickPort(s, "hysteria2"); port != 443 || portNote(s, "hysteria2", port) != "" {
		t.Errorf("hy2 应拿到 UDP 443")
	}
	port, _ := autoPickPort(s, "vless-reality")
	if port != 8443 || portNote(s, "vless-reality", port) != "443 已被 anytls-443 占用" {
		t.Errorf("reality 端口 %d，原因 %q", port, portNote(s, "vless-reality", port))
	}
	// mieru 和 SS 一起装互不抢
	s.Nodes = append(s.Nodes, Node{ID: "mieru-8080", Proto: "mieru", Port: 8080})
	if port, _ := autoPickPort(s, "shadowsocks"); port != 8880 || portNote(s, "shadowsocks", port) != "" {
		t.Errorf("SS 应拿到 8880")
	}
}

func TestCustomPortPrompt(t *testing.T) {
	cheDir = t.TempDir()
	defer func() { out = os.Stdout }()
	s := newState()
	s.Nodes = []Node{{ID: "anytls-443", Proto: "anytls", Port: 443}}
	buf := feed("\n\n")
	if port, ok := customPort(s, "vless-reality"); !ok || port != 8443 {
		t.Fatalf("回车应使用 8443，实际 %d", port)
	}
	customPort(s, "hysteria2")
	text := ansiRegex.ReplaceAllString(buf.String(), "")
	for _, want := range []string{"Reality 端口（回车默认 8443，443 已被 anytls-443 占用）", "Hysteria2 端口（回车默认 443，可与 TCP 协议共用同一端口）"} {
		if !strings.Contains(text, want) {
			t.Errorf("缺少提示：%s\n%s", want, text)
		}
	}
}

// 用户进出配置：停用的用户不写进配置；没有可用账号的节点整个不写；统计接口只认本机
func TestConfigUsers(t *testing.T) {
	s := testState(t)
	today = func() string { return "2026-12-10" }
	defer func() { today = func() string { return "2026-12-10" } }()
	s.Users = append(s.Users,
		User{Name: "hann", Key: newKey(), Nodes: []string{"anytls-443", "socks-1080"}},
		User{Name: "bob", Key: newKey(), AllNodes: true, ExpireAt: "2026-12-10"},  // 已过期
		User{Name: "amy", Key: newKey(), AllNodes: true, QuotaGB: 1, Up: 2 * gib}, // 超流量
		User{Name: "joe", Key: newKey(), AllNodes: true},
	)
	cfg := buildConfig(s)
	names := map[string][]string{}
	for _, in := range cfg["inbounds"].([]any) {
		m := in.(map[string]any)
		for _, u := range m["users"].([]map[string]any) {
			n, _ := u["name"].(string)
			if n == "" {
				n = u["username"].(string)
			}
			names[m["tag"].(string)] = append(names[m["tag"].(string)], n)
		}
	}
	if got := strings.Join(names["anytls-443"], ","); got != "anytls-443,hann@anytls-443,joe@anytls-443" {
		t.Errorf("anytls 账号：%s", got)
	}
	if got := strings.Join(names["mieru-8080"], ","); got != "mieru-8080,joe@mieru-8080" {
		t.Errorf("mieru 账号：%s", got)
	}
	api := cfg["experimental"].(map[string]any)["v2ray_api"].(map[string]any)
	if !strings.HasPrefix(api["listen"].(string), "127.0.0.1:") || len(api["stats"].(map[string]any)["users"].([]string)) != 24 {
		t.Errorf("统计接口配置不对：%v", api)
	}
	checkState(t, s)

	// 管理员也停用、其他人也都停用：没有账号的节点整个不写（防止 SOCKS 变成公开代理）
	s.Admin().Manual = true
	s.User("hann").Manual = true
	s.User("joe").Manual = true
	cfg = buildConfig(s)
	if n := len(cfg["inbounds"].([]any)); n != 0 {
		t.Errorf("全部停用后不应有入站，实际 %d", n)
	}
	checkState(t, s)
}
