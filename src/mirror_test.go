package main

// 下载加速：地址整理、大文件走加速、太慢时停下、网站名单走加速

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNormalizeMirror(t *testing.T) {
	for in, want := range map[string]string{
		" https://gh.example.com ": "https://gh.example.com/",
		"https://gh.example.com/":  "https://gh.example.com/",
		"http://1.2.3.4:8080/x":    "http://1.2.3.4:8080/x/",
		"gh.example.com":           "",
		"":                         "",
	} {
		if got := normalizeMirror(in); got != want {
			t.Errorf("%q → %q，应为 %q", in, got, want)
		}
	}
}

func TestDownloadViaMirror(t *testing.T) {
	cheDir = t.TempDir()
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "slow") {
			w.Header().Set("Content-Length", "1000")
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			time.Sleep(3 * time.Second)
			return
		}
		w.Write([]byte("SRS-data"))
	}))
	defer srv.Close()

	// 设了加速地址：GitHub 地址加在加速地址后面
	if err := saveMirror(srv.URL + "/"); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "f")
	if err := downloadGitHub("https://github.com/a/b/releases/download/v1/f.tar.gz", dst, "下载"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "SRS-data" || paths[0] != "/https://github.com/a/b/releases/download/v1/f.tar.gz" {
		t.Errorf("没有走加速地址：%v %q", paths, b)
	}
	// 网站名单也走加速
	os.MkdirAll(pathRules(), 0o755)
	fetchRule("geosite-netflix")
	if last := paths[len(paths)-1]; !strings.HasPrefix(last, "/"+ruleBaseURL) {
		t.Errorf("网站名单没有走加速：%s", last)
	}
	// 清除后改回直连
	saveMirror("")
	if currentMirror() != "" {
		t.Error("清除后应为直连")
	}

	// 太慢：超过限定时间就停下
	start := time.Now()
	err := downloadOnceLimit(srv.URL+"/slow", filepath.Join(t.TempDir(), "s"), "下载", time.Second)
	if !errors.Is(err, errTooSlow) || time.Since(start) > 2500*time.Millisecond {
		t.Errorf("应在限定时间后停下：%v %v", err, time.Since(start))
	}
}
