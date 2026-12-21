package main

// WARP 免费账号注册、网站名单下载与每日更新

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const warpRegURL = "https://api.cloudflareclient.com/v0a2158/reg"

// registerWarp 生成 WireGuard 密钥并向 Cloudflare 注册免费 WARP 账号
func registerWarp() (Warp, error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return Warp{}, err
	}
	body, _ := json.Marshal(map[string]any{
		"key":        base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()),
		"install_id": "", "fcm_token": "",
		"tos":    time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"type":   "Android",
		"locale": "en_US",
	})
	req, _ := http.NewRequest("POST", warpRegURL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("CF-Client-Version", "a-6.11-2223")
	req.Header.Set("User-Agent", "okhttp/3.12.1")
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return Warp{}, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return Warp{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var r struct {
		Config struct {
			ClientID  string `json:"client_id"`
			Interface struct {
				Addresses struct{ V4, V6 string } `json:"addresses"`
			} `json:"interface"`
			Peers []struct {
				PublicKey string `json:"public_key"`
			} `json:"peers"`
		} `json:"config"`
	}
	if err := json.Unmarshal(data, &r); err != nil || r.Config.Interface.Addresses.V4 == "" {
		return Warp{}, errors.New("WARP 返回数据无效")
	}
	w := Warp{PrivateKey: base64.StdEncoding.EncodeToString(priv.Bytes()), Address: []string{r.Config.Interface.Addresses.V4 + "/32"}}
	if v6 := r.Config.Interface.Addresses.V6; v6 != "" {
		w.Address = append(w.Address, v6+"/128")
	}
	w.PeerPublic = "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo="
	if len(r.Config.Peers) > 0 && r.Config.Peers[0].PublicKey != "" {
		w.PeerPublic = r.Config.Peers[0].PublicKey
	}
	if id, err := base64.StdEncoding.DecodeString(r.Config.ClientID); err == nil && len(id) >= 3 {
		w.Reserved = []int{int(id[0]), int(id[1]), int(id[2])}
	}
	return w, nil
}

// ensureWarp 还没有 WARP 账号时注册一个（带等待提示）；失败返回 false
func ensureWarp(s *State) bool {
	if s.Warp.Ready() {
		return true
	}
	var w Warp
	err := spin("正在向 Cloudflare 注册免费 WARP 凭证...", func() error {
		var err error
		w, err = registerWarp()
		return err
	})
	if err != nil {
		errf("注册 WARP 失败：可能是当前机器无法连接 api.cloudflareclient.com 或请求被限频，请稍后重试。")
		techDetail("%v", err)
		return false
	}
	if err := updateState(func(st *State) error {
		w.Endpoint, w.Global = st.Warp.Endpoint, st.Warp.Global
		st.Warp = w
		return nil
	}); err != nil {
		errf("WARP 凭证保存失败。")
		techDetail("%v", err)
		return false
	}
	s.Warp = w
	return true
}

// ---------- 网站名单 ----------

const ruleBaseURL = "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/"

var errRuleNotFound = errors.New("规则库里没有这个名单")

// fetchRule 下载网站名单；本机已有且 GitHub 上没变（版本号相同）时不下载。返回是否有更新。
func fetchRule(file string) (bool, error) {
	path := rulePath(file)
	// 网站名单没有校验值，走加速地址（若设置）：最坏只是某些网站走错出口，sing-box 也只认格式正确的名单
	req, _ := http.NewRequest("GET", viaMirror(currentMirror(), ruleBaseURL+strings.ReplaceAll(file, "!", "%21")+".srs"), nil)
	if fileExists(path) {
		if tag, err := os.ReadFile(path + ".etag"); err == nil && len(tag) > 0 {
			req.Header.Set("If-None-Match", strings.TrimSpace(string(tag)))
		}
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotModified:
		return false, nil
	case resp.StatusCode == http.StatusNotFound:
		return false, errRuleNotFound
	case resp.StatusCode != http.StatusOK:
		return false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return false, err
	}
	if !bytes.HasPrefix(data, []byte("SRS")) {
		return false, errors.New("下载的名单文件格式不对")
	}
	if err := writeFileAtomic(path, data, 0o644); err != nil {
		return false, err
	}
	if tag := resp.Header.Get("ETag"); tag != "" {
		os.WriteFile(path+".etag", []byte(tag), 0o644)
	}
	return true, nil
}

// ensureRules 添加规则前确保名单已在本机（带等待提示）；失败时说明原因并返回 false
func ensureRules(files []string) bool {
	for _, f := range files {
		if fileExists(rulePath(f)) {
			continue
		}
		var err error
		spin("正在下载网站名单 "+ruleDisplay(f)+"...", func() error { _, err = fetchRule(f); return err })
		if errors.Is(err, errRuleNotFound) {
			errf("未在 SagerNet 规则库中找到：%s", strings.TrimPrefix(f, "geosite-"))
			return false
		}
		if err != nil {
			errf("网站名单下载失败，请检查服务器网络后重试。")
			techDetail("%v", err)
			return false
		}
	}
	return true
}

// updateRules 后台每天检查一次名单：没变不下载，下载失败继续用旧名单。
// sing-box 会自动读取更新后的本地名单，不用重启。
func updateRules(s *State) {
	for _, r := range s.Rules {
		fetchRule(r.File)
	}
}

// fetchMissingRules 补下载本机缺失的名单（后台每轮都查，缺了才下载）
func fetchMissingRules(s *State) {
	for _, r := range s.Rules {
		if !fileExists(rulePath(r.File)) {
			fetchRule(r.File)
		}
	}
}
