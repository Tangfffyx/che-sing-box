package main

// 清单 → 完整 sing-box 配置；写入前用 sing-box check 检查，没有变化就不打扰服务。

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
)

// nodeUsers 返回可以使用某节点的用户（第 1 段只有管理员；管理员永远拥有全部节点）
func nodeUsers(s *State, n *Node) []*User {
	return []*User{s.Admin()}
}

func buildConfig(s *State) map[string]any {
	dnsServer, strategy := "1.1.1.1", "prefer_ipv4"
	if !hasIPv4Route() {
		dnsServer, strategy = "2606:4700:4700::1111", "prefer_ipv6"
	}
	inbounds := []any{}
	for i := range s.Nodes {
		n := &s.Nodes[i]
		inbounds = append(inbounds, buildInbound(n, nodeUsers(s, n)))
	}
	return map[string]any{
		"log": map[string]any{"level": "info", "output": pathSBLog(), "timestamp": true},
		"dns": map[string]any{
			"servers":    []any{map[string]any{"type": "udp", "tag": "dns", "server": dnsServer}},
			"strategy":   strategy,
			"optimistic": map[string]any{"enabled": true},
		},
		"ntp":       map[string]any{"enabled": true, "server": "time.apple.com", "server_port": 123, "interval": "30m"},
		"inbounds":  inbounds,
		"outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}},
		"route": map[string]any{
			"rules":                   []any{map[string]any{"action": "sniff"}},
			"final":                   "direct",
			"default_domain_resolver": "dns",
		},
		"experimental": map[string]any{
			"cache_file": map[string]any{"enabled": true, "path": pathCache(), "store_dns": true},
		},
	}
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

// applyConfig 生成配置 → 和当前一样就什么都不做 → 检查 → 写入 → 热重载（失败自动重启）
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
	if bytes.Equal(old, data) && svcActive(svcSB) {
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
	if !svcInstalled(svcSB) {
		return nil
	}
	return reloadSingBox(false)
}
