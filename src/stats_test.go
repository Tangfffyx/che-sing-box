package main

// 流量统计：真的启动 sing-box，经 SOCKS 代理下载数据，再读统计接口核对（需要 CHE_TEST_SINGBOX）。

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestTrafficQuery(t *testing.T) {
	bin := singboxForTest(t)
	dir := t.TempDir()
	web := serveWeb(t)
	sk := freePort(t)
	api := freePort(t)
	cfg := fmt.Sprintf(`{"log":{"level":"warn"},
 "inbounds":[{"type":"socks","listen":"127.0.0.1","listen_port":%d,"users":[{"username":"hann@socks-1080","password":"p1"},{"username":"socks-1080","password":"p2"}]}],
 "outbounds":[{"type":"direct","tag":"direct"}],
 "experimental":{"v2ray_api":{"listen":"127.0.0.1:%d","stats":{"enabled":true,"users":["hann@socks-1080","socks-1080"]}}}}`, sk, api)
	p := filepath.Join(dir, "c.json")
	os.WriteFile(p, []byte(cfg), 0o600)
	cmd := exec.Command(bin, "run", "-c", p)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	for i := 0; i < 50; i++ {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", api)); err == nil {
			c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	get := func(user, pass string) {
		if err := socksGet(user, pass, sk, web); err != nil {
			t.Fatal(err)
		}
	}
	get("hann@socks-1080", "p1")
	get("hann@socks-1080", "p1")
	get("socks-1080", "p2")
	time.Sleep(300 * time.Millisecond)
	got, err := queryTraffic(api)
	if err != nil {
		t.Fatal(err)
	}
	if h := got["hann@socks-1080"]; h.Down < 2<<20 || h.Up == 0 {
		t.Errorf("hann 流量不对：%+v", h)
	}
	if a := got["socks-1080"]; a.Down < 1<<20 || a.Down >= 2<<20 {
		t.Errorf("admin 流量不对：%+v", a)
	}
	again, err := queryTraffic(api)
	if err != nil || len(again) != 0 {
		t.Errorf("读完应清零：%v %v", again, err)
	}
	t.Logf("%+v", got)
}

func mustListen(t *testing.T, port int) net.Listener {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// serveWeb 起一个本机网页，每次返回 1 MB
func serveWeb(t *testing.T) int {
	port := freePort(t)
	go http.Serve(mustListen(t, port), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strings.Repeat("x", 1<<20)))
	}))
	return port
}

// socksGet 经 SOCKS5 代理下载一次本机网页
func socksGet(user, pass string, socksPort, webPort int) error {
	tr := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "socks5", User: url.UserPassword(user, pass), Host: fmt.Sprintf("127.0.0.1:%d", socksPort)})}
	defer tr.CloseIdleConnections()
	resp, err := (&http.Client{Transport: tr, Timeout: 5 * time.Second}).Get(fmt.Sprintf("http://127.0.0.1:%d/", webPort))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}
