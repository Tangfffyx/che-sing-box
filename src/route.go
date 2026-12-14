package main

// 出口与分流：落地机、全部流量中转、按网站分流、WARP。
// 优先级：全部流量中转的节点 → 部分流量中转 → WARP 按网站 → WARP 全局 → 直连。
// 默认出口永远是直连。

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 预设网站名单（中转管理 2～7、WARP 分流 1～6 共用）
var rulePresets = []struct{ Name, File string }{
	{"AI 服务", "geosite-category-ai-!cn"},
	{"Google", "geosite-google"},
	{"Netflix", "geosite-netflix"},
	{"Disney+", "geosite-disney"},
	{"YouTube", "geosite-youtube"},
	{"TikTok", "geosite-tiktok"},
}

// ruleDisplay 名单的显示名：预设显示中文名，自定义显示规则名
func ruleDisplay(file string) string {
	for _, p := range rulePresets {
		if p.File == file {
			return p.Name
		}
	}
	return "自定义：" + strings.TrimPrefix(file, "geosite-")
}

func rulePresetIndex(file string) int {
	for i, p := range rulePresets {
		if p.File == file {
			return i
		}
	}
	return len(rulePresets)
}

var ruleNameRe = regexp.MustCompile(`^geosite-[A-Za-z0-9._!@+-]+$`)

// normalizeRuleName 自定义规则名：openai、geosite-openai、geosite-openai.srs 都识别
func normalizeRuleName(raw string) (string, error) {
	name := strings.Join(strings.Fields(raw), "")
	if strings.Contains(name, "://") {
		return "", errors.New("请输入规则名（如 openai），不要输入完整链接。")
	}
	name = strings.TrimSuffix(name[strings.LastIndex(name, "/")+1:], ".srs")
	if !strings.HasPrefix(name, "geosite-") {
		name = "geosite-" + name
	}
	if !ruleNameRe.MatchString(name) {
		return "", fmt.Errorf("规则名格式不对：%s", raw)
	}
	return name, nil
}

func rulePath(file string) string { return filepath.Join(pathRules(), file+".srs") }

// ---------- 落地机 ----------

var badLabelRe = regexp.MustCompile(`[\s@/:"'\\]`)

func validLandingLabel(l string) bool {
	return l != "" && !badLabelRe.MatchString(l) && !strings.Contains(l, "-to-") && len(l) <= 48
}

// parsePairing 解析对接串 socks5://账号:密码@IP:端口（也支持无认证、IPv6 [::1]:端口、URL 编码）
func parsePairing(raw string) (Landing, bool) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(raw), "socks5://") {
		return Landing{}, false
	}
	rest := raw[len("socks5://"):]
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		rest = rest[:i]
	}
	var auth, hostport string
	if i := strings.LastIndexByte(rest, '@'); i >= 0 {
		auth, hostport = rest[:i], rest[i+1:]
	} else {
		hostport = rest
	}
	hostport = strings.TrimSuffix(strings.SplitN(hostport, "/", 2)[0], "/")
	host, portText, err := net.SplitHostPort(hostport)
	if err != nil || host == "" {
		return Landing{}, false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return Landing{}, false
	}
	l := Landing{Server: host, Port: port}
	if auth != "" {
		u, p, _ := strings.Cut(auth, ":")
		if l.User, err = url.PathUnescape(u); err != nil {
			l.User = u
		}
		if l.Pass, err = url.PathUnescape(p); err != nil {
			l.Pass = p
		}
	}
	return l, true
}

func landingAddr(l *Landing) string { return net.JoinHostPort(l.Server, strconv.Itoa(l.Port)) }

func landingTag(label string) string { return "landing-" + label }

// upsertLanding 落地标识相同就是同一台落地机：用新的对接串更新
func upsertLanding(s *State, l Landing) {
	if old := s.Landing(l.Label); old != nil {
		*old = l
		return
	}
	s.Landings = append(s.Landings, l)
}

// cleanupRoutes 清理失效数据：源节点已卸载的中转、没人用的落地机、没人用的网站名单文件
func cleanupRoutes(s *State) {
	var gone []string
	relays := s.Relays[:0]
	for _, r := range s.Relays {
		if s.Node(r.Node) == nil || s.Landing(r.Landing) == nil {
			gone = append(gone, r.ID)
			continue
		}
		relays = append(relays, r)
	}
	s.Relays = relays
	if len(gone) > 0 {
		removeNodeFromUsers(s, gone)
	}
	used := map[string]bool{}
	for _, r := range s.Relays {
		used[r.Landing] = true
	}
	for _, r := range s.Rules {
		if r.Landing != "" {
			used[r.Landing] = true
		}
	}
	lands := s.Landings[:0]
	for _, l := range s.Landings {
		if used[l.Label] {
			lands = append(lands, l)
		}
	}
	s.Landings = lands
	if len(s.Landings) == 0 {
		s.Landings = nil
	}
	if len(s.Relays) == 0 {
		s.Relays = nil
	}
	files := map[string]bool{}
	for _, r := range s.Rules {
		files[r.File+".srs"] = true
	}
	if ents, err := os.ReadDir(pathRules()); err == nil {
		for _, e := range ents {
			name := e.Name()
			base := strings.TrimSuffix(name, ".etag")
			// 刚下载的名单可能正等着菜单保存规则，10 分钟内的不删
			if info, err := e.Info(); !files[base] && err == nil && time.Since(info.ModTime()) > 10*time.Minute {
				os.Remove(filepath.Join(pathRules(), name))
			}
		}
	}
}

// relaysOf 某节点上的全部流量中转
func relaysOf(s *State, nodeID string) []Relay {
	var res []Relay
	for _, r := range s.Relays {
		if r.Node == nodeID {
			res = append(res, r)
		}
	}
	return res
}

// allNodeIDs 直连节点 + 中转节点（分配节点、用户卡片用）
func allNodeIDs(s *State) []string {
	var ids []string
	for _, n := range s.Nodes {
		ids = append(ids, n.ID)
	}
	for _, n := range s.Nodes {
		for _, r := range relaysOf(s, n.ID) {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

// ---------- WARP ----------

const warpDefaultEndpoint = "engage.cloudflareclient.com:2408"

func (w *Warp) Ready() bool { return w.PrivateKey != "" && w.PeerPublic != "" && len(w.Address) > 0 }

func (w *Warp) EndpointText() string {
	if w.Endpoint != "" {
		return w.Endpoint
	}
	return warpDefaultEndpoint
}

// warpInUse 有节点，且有 WARP 分流规则或开了全局；没有节点时不连 WARP
func warpInUse(s *State) bool {
	if !s.Warp.Ready() || len(s.Nodes) == 0 {
		return false
	}
	if s.Warp.Global {
		return true
	}
	for _, r := range s.Rules {
		if r.Landing == "" {
			return true
		}
	}
	return false
}

func warpEndpointConfig(w *Warp) map[string]any {
	host, portText, err := net.SplitHostPort(w.EndpointText())
	port, _ := strconv.Atoi(portText)
	if err != nil {
		host, port = "engage.cloudflareclient.com", 2408
	}
	peer := map[string]any{
		"address":                       host,
		"port":                          port,
		"public_key":                    w.PeerPublic,
		"allowed_ips":                   []string{"0.0.0.0/0", "::/0"},
		"persistent_keepalive_interval": 25,
	}
	if len(w.Reserved) == 3 {
		peer["reserved"] = w.Reserved
	}
	return map[string]any{
		"type":        "wireguard",
		"tag":         "warp",
		"mtu":         1280,
		"address":     w.Address,
		"private_key": w.PrivateKey,
		"peers":       []any{peer},
	}
}

// routeConfig 生成出口和路由规则。relayAccounts：落地标识 → 走该落地机的全部流量中转账号
// inboundTags：写进配置的入站，全局 WARP 只接管它们的流量。
func routeConfig(s *State, relayAccounts map[string][]string, inboundTags []string) (outbounds, endpoints, ruleSets, rules []any, final string) {
	outbounds = []any{map[string]any{"type": "direct", "tag": "direct"}}
	rules = []any{map[string]any{"action": "sniff"}}
	final = "direct"
	usedLanding := map[string]bool{}

	// 1. 全部流量中转
	for _, l := range s.Landings {
		if acc := relayAccounts[l.Label]; len(acc) > 0 {
			rules = append(rules, map[string]any{"auth_user": acc, "outbound": landingTag(l.Label)})
			usedLanding[l.Label] = true
		}
	}
	// 2. 部分流量中转、3. WARP 按网站
	byLanding := map[string][]string{}
	var warpSets []string
	for _, r := range s.Rules {
		if !fileExists(rulePath(r.File)) {
			continue // 名单还没下载成功：先不写，避免配置检查失败
		}
		ruleSets = append(ruleSets, map[string]any{"type": "local", "tag": r.File, "format": "binary", "path": rulePath(r.File)})
		if r.Landing == "" {
			warpSets = append(warpSets, r.File)
		} else if s.Landing(r.Landing) != nil {
			byLanding[r.Landing] = append(byLanding[r.Landing], r.File)
		}
	}
	for _, l := range s.Landings {
		if sets := byLanding[l.Label]; len(sets) > 0 {
			rules = append(rules, map[string]any{"rule_set": sets, "outbound": landingTag(l.Label)})
			usedLanding[l.Label] = true
		}
	}
	if warpInUse(s) {
		endpoints = append(endpoints, warpEndpointConfig(&s.Warp))
		if len(warpSets) > 0 && !s.Warp.Global {
			rules = append(rules, map[string]any{"rule_set": warpSets, "outbound": "warp"})
		}
		// 全局 WARP 不改默认出口：sing-box 自己的域名查询走默认出口，
		// 若默认出口是 WARP，连 WARP 服务器地址都查不到，会绕成死圈。
		if s.Warp.Global && len(inboundTags) > 0 {
			rules = append(rules, map[string]any{"inbound": inboundTags, "outbound": "warp"})
		}
	}
	for _, l := range s.Landings {
		if !usedLanding[l.Label] {
			continue
		}
		o := map[string]any{"type": "socks", "tag": landingTag(l.Label), "server": l.Server, "server_port": l.Port, "version": "5"}
		if l.User != "" {
			o["username"] = l.User
			o["password"] = l.Pass
		}
		outbounds = append(outbounds, o)
	}
	return
}
