package main

// 联网测试（CHE_TEST_NET=1）：网站名单下载与"没变不下载"、WARP 注册并真的经 WARP 上网。

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRuleFetchNet(t *testing.T) {
	if os.Getenv("CHE_TEST_NET") == "" {
		t.Skip("设置 CHE_TEST_NET=1 运行")
	}
	cheDir = t.TempDir()
	os.MkdirAll(pathRules(), 0o755)
	for _, p := range rulePresets {
		if changed, err := fetchRule(p.File); err != nil || !changed {
			t.Fatalf("%s 下载失败：%v %v", p.File, changed, err)
		}
	}
	// 第二次：GitHub 上没变，不重新下载
	if changed, err := fetchRule("geosite-netflix"); err != nil || changed {
		t.Errorf("没变时不应重新下载：%v %v", changed, err)
	}
	if _, err := fetchRule("geosite-不存在的名单xyz"); err != errRuleNotFound {
		t.Errorf("不存在的名单应报找不到：%v", err)
	}
}

func TestWarpNet(t *testing.T) {
	if os.Getenv("CHE_TEST_NET") == "" {
		t.Skip("设置 CHE_TEST_NET=1 运行")
	}
	bin := singboxForTest(t)
	w, err := registerWarp()
	if err != nil {
		t.Skipf("注册 WARP 失败（Cloudflare 可能限制了这台测试机）：%v", err)
	}
	if !w.Ready() || len(w.Reserved) != 3 {
		t.Fatalf("WARP 账号不完整：%+v", w)
	}
	s := testState(t)
	sk := freePort(t)
	s.Nodes = []Node{{ID: "socks-1080", Proto: "socks", Port: sk, Salt: "h"}}
	s.Server.APIPort = freePort(t)
	s.Warp = w
	s.Warp.Global = true
	checkState(t, s)
	stop := runSingBox(t, bin, buildConfig(s), sk)
	defer stop()
	a := credFor(s.Admin(), s.Node("socks-1080"))
	tr := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "socks5", User: url.UserPassword(a.Name, a.Password), Host: fmt.Sprintf("127.0.0.1:%d", sk)})}
	var body string
	var err2 error
	for i := 0; i < 5; i++ {
		resp, err := (&http.Client{Transport: tr, Timeout: 10 * time.Second}).Get("https://www.cloudflare.com/cdn-cgi/trace")
		err2 = err
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			body = string(b)
			break
		}
		time.Sleep(2 * time.Second)
	}
	if !strings.Contains(body, "warp=on") {
		t.Errorf("全部出口走 WARP 后应显示 warp=on，实际：%q %v", body, err2)
	}
}
