package main

// vless-ws：安装提问、端口限制、优选地址、导出，以及模拟 Cloudflare 的真实连通测试

import (
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeCDN(t *testing.T) {
	good := map[string]string{
		"104.16.1.1": "104.16.1.1", " CF.Example.com ": "cf.example.com", "https://ws.example.com/": "ws.example.com",
		"[2606:4700::1]": "2606:4700::1", "2606:4700::1": "2606:4700::1", "a.xn--fiqs8s": "a.xn--fiqs8s",
	}
	for in, want := range good {
		if got, ok := normalizeCDN(in); !ok || got != want {
			t.Errorf("%q → %q %v，应为 %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "104.16.1.1:443", "ws.example.com:8443", "localhost", "a b.com", "1.2.3", "999.1.1.1", "a,b.com", `a".com`, "-a.com"} {
		if got, ok := normalizeCDN(in); ok {
			t.Errorf("%q 不应通过，得到 %q", in, got)
		}
	}
	if _, ok := normalizeDomain("1.2.3.4"); ok {
		t.Error("域名一栏不应接受 IP")
	}
}

func TestWSExport(t *testing.T) {
	n := Node{ID: "ws-443", Proto: "vless-ws", Port: 443, SNI: "ws.example.com", Path: "/abc"}
	c := Cred{Name: "ws-443", UUID: testUUID}
	want := map[string][3]string{
		"": {
			"vless://" + testUUID + "@ws.example.com:443?encryption=none&security=tls&sni=ws.example.com&fp=chrome&type=ws&host=ws.example.com&path=%2Fabc#ws-443",
			`- {name: "ws-443", type: vless, server: "ws.example.com", port: 443, uuid: "` + testUUID + `", network: ws, udp: true, tls: true, servername: "ws.example.com", client-fingerprint: chrome, ws-opts: {path: "/abc", headers: {Host: "ws.example.com"}}, tfo: true}`,
			"vless=ws.example.com:443, method=none, password=" + testUUID + ", obfs=wss, obfs-host=ws.example.com, obfs-uri=/abc, tls-verification=true, fast-open=true, udp-relay=true, tag=ws-443",
		},
	}
	base := want[""]
	for addr, uri := range map[string]string{"104.16.1.1": "104.16.1.1", "cf.example.com": "cf.example.com", "2606:4700::1": "[2606:4700::1]"} {
		want[addr] = [3]string{
			strings.Replace(base[0], "@ws.example.com:", "@"+uri+":", 1),
			strings.Replace(base[1], `server: "ws.example.com"`, `server: "`+addr+`"`, 1),
			strings.Replace(base[2], "vless=ws.example.com:", "vless="+uri+":", 1),
		}
	}
	for addr, w := range want {
		n.CDN = addr
		e := buildExport(&n, c, "1.2.3.4") // 本机 IP 不应出现
		if got := [3]string{e.Link, e.Clash, e.QX}; got != w {
			t.Errorf("优选地址 %q\n 应为 %q\n 实际 %q", addr, w, got)
		}
	}
}

func TestWSBuildNode(t *testing.T) {
	cheDir = t.TempDir()
	defer func() { out = os.Stdout }()
	s := newState()

	// 极速：只问域名（格式不对重问）和优选地址
	buf := feed("bad\nWS.example.com\n1.1.1.1:443\n104.16.1.1\n")
	n, ok := buildNode(s, "vless-ws", false)
	if !ok || n.SNI != "ws.example.com" || n.CDN != "104.16.1.1" || len(n.Path) != 13 || n.ID != nodeID("vless-ws", n.Port) {
		t.Fatalf("%v %#v\n%s", ok, n, buf.String())
	}
	// 优选地址可跳过；域名回车返回
	feed("ws.example.com\n\n")
	if n, ok = buildNode(s, "vless-ws", false); !ok || n.CDN != "" {
		t.Fatalf("%v %#v", ok, n)
	}
	feed("\n")
	if _, ok = buildNode(s, "vless-ws", false); ok {
		t.Fatal("域名直接回车应返回")
	}
	// 自定义：不支持的端口要重填，路径自动补 /
	buf = feed("9999\n2096\nws.example.com\n\na b\nchat\n")
	n, ok = buildNode(s, "vless-ws", true)
	if !ok || n.Port != 2096 || n.Path != "/chat" || !strings.Contains(buf.String(), "Cloudflare 不支持端口 9999") {
		t.Fatalf("%v %#v\n%s", ok, n, buf.String())
	}
	// 6 个端口都被占：直接说明，不换随机端口；其他协议不受影响
	for _, p := range tlsPorts {
		s.Nodes = append(s.Nodes, Node{ID: nodeID("trojan", p), Proto: "trojan", Port: p})
	}
	for _, custom := range []bool{false, true} {
		buf = feed("ws.example.com\n\n\n\n")
		if _, ok = buildNode(s, "vless-ws", custom); ok || !strings.Contains(buf.String(), "都已被占用") {
			t.Fatalf("端口占满应失败\n%s", buf.String())
		}
	}
	if p, ok := autoPickPort(s, "anytls"); !ok || p < 10000 {
		t.Errorf("其他协议占满后仍应用随机端口，实际 %d", p)
	}
}

func TestCDNMenu(t *testing.T) {
	cheDir = t.TempDir()
	defer func() { out = os.Stdout }()
	s := newState()
	s.Nodes = []Node{
		{ID: "ws-443", Proto: "vless-ws", Port: 443, SNI: "a.example.com", Path: "/a"},
		{ID: "ws-8443", Proto: "vless-ws", Port: 8443, SNI: "b.example.com", Path: "/b"},
	}
	if err := saveState(s); err != nil {
		t.Fatal(err)
	}
	before, _ := renderConfig(s)
	get := func() string { s, _ = loadState(); return s.Nodes[0].CDN + "|" + s.Nodes[1].CDN }

	feed("2\n1\n104.16.1.1\n\n\n")
	cdnMenu()
	if got := get(); got != "|104.16.1.1" {
		t.Fatal(got)
	}
	if after, _ := renderConfig(s); string(after) != string(before) {
		t.Error("改优选地址不应改变 sing-box 配置")
	}
	feed("2\n2\n\n\n")
	cdnMenu()
	if got := get(); got != "|" {
		t.Fatal(got)
	}
	// 只有一个节点时不用选
	updateState(func(s *State) error { s.Nodes = s.Nodes[:1]; return nil })
	feed("1\ncf.example.com\n\n")
	cdnMenu()
	if s, _ = loadState(); s.Nodes[0].CDN != "cf.example.com" {
		t.Fatal(s.Nodes[0].CDN)
	}
}

// 手机（sing-box 客户端，校验证书）→ 模拟的 Cloudflare（正规证书，回源不校验）→ che 的 vless-ws → 网站
func TestWSThroughCDN(t *testing.T) {
	bin := singboxForTest(t)
	cheDir = t.TempDir()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "hello-che") }))
	defer web.Close()

	s := newState()
	s.Server.APIPort = freePort(t)
	port := freePort(t)
	s.Nodes = []Node{{ID: nodeID("vless-ws", port), Proto: "vless-ws", Port: port, SNI: "example.com", Path: "/abc", Salt: "x"}}
	if err := ensureCerts(s); err != nil {
		t.Fatal(err)
	}
	data, err := renderConfig(s)
	if err != nil {
		t.Fatal(err)
	}
	run := func(name string, data []byte) {
		p := filepath.Join(cheDir, name)
		os.WriteFile(p, data, 0o600)
		cmd := exec.Command(bin, "run", "-c", p)
		lf, _ := os.Create(p + ".log")
		cmd.Stdout, cmd.Stderr = lf, lf
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			cmd.Process.Kill()
			cmd.Wait()
			if t.Failed() {
				b, _ := os.ReadFile(p + ".log")
				t.Logf("%s 日志：\n%s", name, b)
			}
		})
	}
	os.MkdirAll(filepath.Join(cheDir, "logs"), 0o755)
	run("server.json", data)

	origin, _ := url.Parse("https://127.0.0.1:" + itoa(port))
	rp := httputil.NewSingleHostReverseProxy(origin)
	rp.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: "example.com"}}
	upgraded := make(chan string, 8)
	cdn := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case upgraded <- r.Host + r.URL.Path + " " + r.Header.Get("Upgrade"):
		default:
		}
		rp.ServeHTTP(w, r)
	})) // 证书签给 example.com
	defer cdn.Close()
	ca := filepath.Join(cheDir, "ca.pem")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cdn.Certificate().Raw}), 0o600)

	socks := freePort(t)
	client, _ := json.Marshal(map[string]any{
		"inbounds": []any{map[string]any{"type": "socks", "listen": "127.0.0.1", "listen_port": socks}},
		"outbounds": []any{map[string]any{
			"type": "vless", "server": "127.0.0.1", "server_port": cdn.Listener.Addr().(*net.TCPAddr).Port,
			"uuid":      credFor(s.Admin(), &s.Nodes[0]).UUID,
			"tls":       map[string]any{"enabled": true, "server_name": "example.com", "certificate_path": ca},
			"transport": map[string]any{"type": "ws", "path": "/abc", "headers": map[string]any{"Host": "example.com"}},
		}},
	})
	run("client.json", client)

	proxy, _ := url.Parse("socks5://127.0.0.1:" + itoa(socks))
	hc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}, Timeout: 3 * time.Second}
	var body []byte
	for i := 0; i < 25; i++ {
		var resp *http.Response
		if resp, err = hc.Get(web.URL); err == nil {
			body, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if string(body) != "hello-che" {
		t.Fatalf("没有连通：%v %q", err, body)
	}
	if got := <-upgraded; !strings.EqualFold(got, "example.com/abc websocket") {
		t.Errorf("经过 Cloudflare 的请求不对：%s", got)
	}
}
