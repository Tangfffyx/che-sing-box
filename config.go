package main

// 清单 → 完整 sing-box 配置；写入前用 sing-box check 检查，没有变化就不打扰服务。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// nodeUsers 返回可以使用某节点（直连或中转）的用户：管理员永远拥有全部节点；停用的用户不写进配置
func nodeUsers(s *State, id string) []*User {
	day := today()
	var res []*User
	if a := s.Admin(); a != nil && a.Status(day) == stNormal {
		res = append(res, a)
	}
	for i := range s.Users {
		u := &s.Users[i]
		if u.Name != adminName && u.HasNode(id) && u.Status(day) == stNormal {
			res = append(res, u)
		}
	}
	return res
}

func buildConfig(s *State) map[string]any {
	// DNS 用机器自己的（有些机器靠商家的 DNS 解锁流媒体、AI），只按本机网络选择优先 IPv4 还是 IPv6
	strategy := "prefer_ipv4"
	if !hasIPv4Route() {
		strategy = "prefer_ipv6"
	}
	inbounds := []any{}
	accounts := []string{}
	relayAccounts := map[string][]string{}
	var inboundTags []string
	for i := range s.Nodes {
		n := &s.Nodes[i]
		var creds []Cred
		for _, u := range nodeUsers(s, n.ID) {
			creds = append(creds, credFor(u, n))
		}
		for _, r := range relaysOf(s, n.ID) {
			for _, u := range nodeUsers(s, r.ID) {
				c := credForID(u, n, r.ID)
				creds = append(creds, c)
				relayAccounts[r.Landing] = append(relayAccounts[r.Landing], c.Name)
			}
		}
		if len(creds) == 0 {
			// 没有可用账号时整个入站不写：空账号的 SOCKS 会变成公开代理，SS 会退化成只凭服务器密钥就能连
			continue
		}
		inbounds = append(inbounds, buildInbound(n, creds))
		inboundTags = append(inboundTags, n.ID)
		for _, c := range creds {
			accounts = append(accounts, c.Name)
		}
	}
	outbounds, endpoints, ruleSets, rules, final := routeConfig(s, relayAccounts, inboundTags)
	route := map[string]any{
		"rules":                   rules,
		"final":                   final,
		"default_domain_resolver": "dns",
	}
	if len(ruleSets) > 0 {
		route["rule_set"] = ruleSets
	}
	cfg := map[string]any{
		"log": map[string]any{"level": "info", "output": pathSBLog(), "timestamp": true},
		"dns": map[string]any{
			"servers":    []any{map[string]any{"type": "local", "tag": "dns"}},
			"strategy":   strategy,
			"optimistic": map[string]any{"enabled": true},
		},
		"inbounds":  inbounds,
		"outbounds": outbounds,
		"route":     route,
		"experimental": map[string]any{
			"cache_file": map[string]any{"enabled": true, "path": pathCache(), "store_dns": true},
			"v2ray_api": map[string]any{
				"listen": fmt.Sprintf("127.0.0.1:%d", s.Server.APIPort),
				"stats":  map[string]any{"enabled": true, "users": accounts},
			},
		},
	}
	if len(endpoints) > 0 {
		cfg["endpoints"] = endpoints
	}
	if s.Server.NTP {
		// 只在本机时间不准时开启：sing-box 启动时要先对完时间才开始接受连接，时间服务器慢会让节点断几秒
		cfg["ntp"] = map[string]any{"enabled": true, "server": "time.apple.com", "server_port": 123, "interval": "30m"}
	}
	return cfg
}

func renderConfig(s *State) ([]byte, error) {
	b, err := json.MarshalIndent(buildConfig(s), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// checkConfig 用指定的 sing-box 检查配置文件
func checkConfig(bin, path string) error {
	out, err := exec.Command(bin, "check", "-c", path).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(ansiRegex.ReplaceAllString(string(out), ""))
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}

// applyConfig 必须在清单锁内调用。生成配置 → 和当前一样就什么都不做 → 检查 → 写入 → 热重载（失败自动重启）
func applyConfig(s *State) error {
	data, err := renderConfig(s)
	if err != nil {
		return err
	}
	os.MkdirAll(pathLogs(), 0o755)
	old, _ := os.ReadFile(pathConfig())
	if !fileExists(pathBin()) {
		// sing-box 还没装：只记下配置，装好后自动使用
		if bytes.Equal(old, data) {
			return nil
		}
		return writeFileAtomic(pathConfig(), data, 0o600)
	}
	if bytes.Equal(old, data) {
		return nil
	}
	tmp := pathConfig() + ".new"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := checkConfig(pathBin(), tmp); err != nil {
		return errors.New("配置检查未通过，已保留原配置：" + err.Error())
	}
	if len(old) > 0 {
		os.MkdirAll(pathBackup(), 0o755)
		os.WriteFile(pathBackup()+"/sing-box.json.bak", old, 0o600)
	}
	if err := writeFileAtomic(pathConfig(), data, 0o600); err != nil {
		return err
	}
	if !svcInstalled(svcSB) || !svcActive(svcSB) {
		return nil // 服务被手动停止时只更新配置，不擅自启动
	}
	settleLocked(s) // 热重载会把流量计数清零：先读走
	return reloadSingBox(false)
}
