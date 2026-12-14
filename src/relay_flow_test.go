package main

// 中转真实流量：本机 sing-box（che 生成的配置）→ 落地机（另一个 sing-box SOCKS）→ 网页。需要 CHE_TEST_SINGBOX。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func runSingBox(t *testing.T, bin string, cfg map[string]any, waitPort int) func() {
	t.Helper()
	delete(cfg, "ntp")
	delete(cfg, "log")
	data, _ := json.Marshal(cfg)
	p := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(p, data, 0o600)
	cmd := exec.Command(bin, "run", "-c", p)
	var logs bytes.Buffer
	cmd.Stderr = &logs
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("sing-box 日志：\n%s", logs.String())
		}
	})
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", waitPort)); err == nil {
			c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return func() { cmd.Process.Kill(); cmd.Wait() }
}

func TestRelayFlow(t *testing.T) {
	bin := singboxForTest(t)
	web := serveWeb(t)

	// 落地机：带账号的 SOCKS，统计经过它的流量
	land, landAPI := freePort(t), freePort(t)
	stop := runSingBox(t, bin, map[string]any{
		"inbounds":  []any{map[string]any{"type": "socks", "listen": "127.0.0.1", "listen_port": land, "users": []any{map[string]any{"username": "lu", "password": "lp"}}}},
		"outbounds": []any{map[string]any{"type": "direct"}},
		"experimental": map[string]any{"v2ray_api": map[string]any{"listen": fmt.Sprintf("127.0.0.1:%d", landAPI),
			"stats": map[string]any{"enabled": true, "users": []string{"lu"}}}},
	}, landAPI)
	defer stop()

	s := testState(t)
	sk := freePort(t)
	s.Nodes = []Node{{ID: "socks-1080", Proto: "socks", Port: sk, Salt: "h"}}
	s.Server.APIPort = freePort(t)
	s.Users = append(s.Users, User{Name: "hann", Key: newKey(), Nodes: []string{"socks-1080-to-sg"}})
	upsertLanding(s, Landing{Label: "sg", Server: "127.0.0.1", Port: land, User: "lu", Pass: "lp"})
	s.Relays = []Relay{{ID: "socks-1080-to-sg", Node: "socks-1080", Landing: "sg"}}

	landed := func() int64 {
		time.Sleep(300 * time.Millisecond)
		got, err := queryTraffic(landAPI)
		if err != nil {
			t.Fatal(err)
		}
		return got["lu"].Down
	}
	n := s.Node("socks-1080")
	stopChe := runSingBox(t, bin, buildConfig(s), sk)
	// 中转账号：走落地机
	c := credForID(s.User("hann"), n, "socks-1080-to-sg")
	if err := socksGet(c.Name, c.Password, sk, web); err != nil {
		t.Fatal(err)
	}
	if d := landed(); d < 1<<20 {
		t.Errorf("中转账号的流量应经过落地机，实际 %d", d)
	}
	// 直连账号：不经过落地机
	a := credFor(s.Admin(), n)
	if err := socksGet(a.Name, a.Password, sk, web); err != nil {
		t.Fatal(err)
	}
	if d := landed(); d != 0 {
		t.Errorf("直连账号不应经过落地机，实际 %d", d)
	}
	// hann 没分配直连节点：直连账号连不上
	h := credFor(s.User("hann"), n)
	if err := socksGet(h.Name, h.Password, sk, web); err == nil {
		t.Error("未分配的节点不应能连接")
	}
	stopChe()

	// 部分流量中转：命中名单的网站经过落地机（名单里放本机网页的地址）
	os.MkdirAll(pathRules(), 0o755)
	src := filepath.Join(t.TempDir(), "r.json")
	os.WriteFile(src, []byte(`{"version":3,"rules":[{"ip_cidr":["127.0.0.1/32"]}]}`), 0o644)
	if out, err := exec.Command(bin, "rule-set", "compile", "-o", rulePath("geosite-test"), src).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	s.Relays = nil
	setRules(s, []string{"geosite-test"}, "sg")
	stopChe = runSingBox(t, bin, buildConfig(s), sk)
	defer stopChe()
	if err := socksGet(a.Name, a.Password, sk, web); err != nil {
		t.Fatal(err)
	}
	if d := landed(); d < 1<<20 {
		t.Errorf("命中名单的网站应经过落地机，实际 %d", d)
	}
}
