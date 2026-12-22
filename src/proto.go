package main

// 9 个协议的定义：入站怎么生成、3 种导出格式怎么生成。每个协议只在这里写一处。
// 参数和导出格式以旧脚本 sb.sh v8.0.5 为基础（产品红线见需求书第四、五节）；
// 之后的改动：TCP 协议开启 TCP Fast Open（2026-12-18）；增加 vless-ws（2026-12-22，经 Cloudflare 优选 IP 使用）。

import (
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

type Proto struct {
	Name   string   // 协议名
	Prefix string   // 节点 id 前缀
	Label  string   // 提示语里的叫法
	Desc   string   // 安装列表里的说明
	Layers []string // 占用的传输层
	Ports  []int    // 默认端口顺位
	TLS    bool     // 是否用自签证书
	CDN    bool     // 经 Cloudflare 连接：只能用 Ports 里的端口，不能换成随机端口
}

var (
	// 这 6 个端口 Cloudflare 都支持（HTTPS），vless-ws 只能用它们
	tlsPorts   = []int{443, 8443, 2053, 2083, 2087, 2096}
	mieruPorts = []int{8080, 8880, 2052, 2082, 2086, 2095}
	ssPorts    = []int{8880, 8080, 2052, 2082, 2086, 2095}
)

var protos = []Proto{
	{"anytls", "anytls", "AnyTLS", "推荐，轻量抗特征", []string{"tcp"}, tlsPorts, true, false},
	{"hysteria2", "hy2", "Hysteria2", "推荐，UDP 加速 / 抗丢包", []string{"udp"}, tlsPorts, true, false},
	{"vless-reality", "reality", "Reality", "免域名 TCP", []string{"tcp"}, tlsPorts, false, false},
	{"mieru", "mieru", "mieru", "免证书，抗主动探测", []string{"tcp"}, mieruPorts, false, false},
	{"shadowsocks", "ss", "Shadowsocks", "SS2022，简单高速", []string{"tcp", "udp"}, ssPorts, false, false},
	{"tuic", "tuic", "TUIC", "QUIC 低延迟 UDP", []string{"udp"}, tlsPorts, true, false},
	{"trojan", "trojan", "Trojan", "经典 TLS，兼容性好", []string{"tcp"}, tlsPorts, true, false},
	{"vless-ws", "ws", "VLESS WS", "配合 Cloudflare 优选 IP", []string{"tcp"}, tlsPorts, true, true},
	{"socks", "socks", "SOCKS", "仅推荐落地机安装，供中转对接", []string{"tcp"}, []int{1080, 8080, 8880, 2052, 2082, 2086, 2095}, false, false},
}

const ssMethod = "2022-blake3-aes-128-gcm"

// protoTCP 走 TCP 的协议（开 TCP Fast Open）；Hysteria2、TUIC 走 UDP，不涉及
func protoTCP(name string) bool {
	p := protoByName(name)
	return p != nil && p.Layers[0] == "tcp"
}

func protoByName(name string) *Proto {
	for i := range protos {
		if protos[i].Name == name {
			return &protos[i]
		}
	}
	return nil
}

func protoIndex(name string) int {
	for i := range protos {
		if protos[i].Name == name {
			return i
		}
	}
	return 99
}

func nodeID(proto string, port int) string {
	return protoByName(proto).Prefix + "-" + strconv.Itoa(port)
}

func certPath(id string) (string, string) {
	return filepath.Join(pathCerts(), id+".crt"), filepath.Join(pathCerts(), id+".key")
}

// ---------- 入站 ----------

// buildInbound 生成一个节点的 sing-box 入站，users 为可以使用这个节点的用户
func buildInbound(n *Node, creds []Cred) map[string]any {
	in := map[string]any{
		"tag":         n.ID,
		"listen":      "::",
		"listen_port": n.Port,
	}
	if protoTCP(n.Proto) {
		in["tcp_fast_open"] = true
	}
	var list []map[string]any
	for _, c := range creds {
		switch n.Proto {
		case "vless-reality":
			list = append(list, map[string]any{"name": c.Name, "uuid": c.UUID, "flow": "xtls-rprx-vision"})
		case "vless-ws":
			list = append(list, map[string]any{"name": c.Name, "uuid": c.UUID})
		case "tuic":
			list = append(list, map[string]any{"name": c.Name, "uuid": c.UUID, "password": c.Password})
		case "socks":
			list = append(list, map[string]any{"username": c.Name, "password": c.Password})
		default:
			list = append(list, map[string]any{"name": c.Name, "password": c.Password})
		}
	}
	if list == nil {
		list = []map[string]any{}
	}
	in["users"] = list
	crt, key := certPath(n.ID)
	selfTLS := func(alpn bool) map[string]any {
		t := map[string]any{"enabled": true, "server_name": n.SNI, "certificate_path": crt, "key_path": key}
		if alpn {
			t["alpn"] = []string{"h3"}
		}
		return t
	}
	switch n.Proto {
	case "anytls":
		in["type"] = "anytls"
		in["tls"] = selfTLS(false)
	case "trojan":
		in["type"] = "trojan"
		in["tls"] = selfTLS(false)
	case "hysteria2":
		// 不写带宽、强制 BBR：不写 up/down 时 ignore_client_bandwidth 才生效
		in["type"] = "hysteria2"
		in["ignore_client_bandwidth"] = true
		in["tls"] = selfTLS(true)
		if n.ObfsType != "" {
			in["obfs"] = map[string]any{"type": n.ObfsType, "password": n.ObfsPass}
		}
	case "tuic":
		in["type"] = "tuic"
		in["tls"] = selfTLS(true)
		in["congestion_control"] = "bbr"
	case "vless-reality":
		// 不填 max_time_difference（留空即关闭时间差检查），使用 vision 流控
		in["type"] = "vless"
		sid := []string{}
		if n.ShortID != "" {
			sid = []string{n.ShortID}
		}
		in["tls"] = map[string]any{
			"enabled":     true,
			"server_name": n.SNI,
			"reality": map[string]any{
				"enabled":     true,
				"handshake":   map[string]any{"server": n.SNI, "server_port": 443},
				"private_key": n.RealityPrivate,
				"short_id":    sid,
			},
		}
	case "vless-ws":
		// Cloudflare 用自签证书回源（加密模式「完全」）；vision 流控不能走 WebSocket，不写 flow
		in["type"] = "vless"
		in["tls"] = selfTLS(false)
		in["transport"] = map[string]any{"type": "ws", "path": n.Path}
	case "shadowsocks":
		in["type"] = "shadowsocks"
		in["method"] = ssMethod
		in["password"] = n.SSKey
	case "mieru":
		in["type"] = "mieru"
		in["transport"] = "TCP"
	case "socks":
		in["type"] = "socks"
	}
	return in
}

// ---------- 导出 ----------

type Export struct {
	Name    string
	Link    string // 通用链接（v2rayN / 小火箭等）；SOCKS 为对接串
	Clash   string // Clash（Mihomo）
	QX      string // Quantumult X
	IsSocks bool
}

// uriEncode 与旧脚本 jq @uri 一致：只保留 A-Z a-z 0-9 - _ . ~
func uriEncode(s string) string {
	var sb strings.Builder
	for _, c := range []byte(s) {
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			sb.WriteByte(c)
		} else {
			fmt.Fprintf(&sb, "%%%02X", c)
		}
	}
	return sb.String()
}

// hostForURI 给 IPv6 加方括号
func hostForURI(ip string) string {
	if strings.Contains(ip, ":") && !strings.HasPrefix(ip, "[") {
		return "[" + ip + "]"
	}
	return ip
}

func buildExport(n *Node, c Cred, ip string) Export {
	ip = n.exportHost(ip)
	host := hostForURI(ip)
	name := c.Display // 客户端里显示的节点名（可含中文）；mieru、SOCKS 发送的用户名用 c.Name
	if name == "" {
		name = c.Name
	}
	p := n.Port
	e := Export{Name: name}
	switch n.Proto {
	case "vless-reality":
		const flow = "xtls-rprx-vision"
		e.Link = fmt.Sprintf("vless://%s@%s:%d?encryption=none&flow=%s&security=reality&sni=%s&fp=chrome&pbk=%s&sid=%s&type=tcp#%s",
			c.UUID, host, p, uriEncode(flow), uriEncode(n.SNI), uriEncode(n.RealityPublic), uriEncode(n.ShortID), uriEncode(name))
		e.Clash = fmt.Sprintf(`- {name: "%s", type: vless, server: "%s", port: %d, uuid: "%s", network: tcp, udp: true, tls: true, flow: %s, servername: "%s", reality-opts: {public-key: "%s", short-id: "%s"}, client-fingerprint: chrome}`,
			name, ip, p, c.UUID, flow, n.SNI, n.RealityPublic, n.ShortID)
		e.QX = fmt.Sprintf("vless=%s:%d, method=none, password=%s, obfs=over-tls, obfs-host=%s, reality-base64-pubkey=%s, reality-hex-shortid=%s, vless-flow=%s, fast-open=true, udp-relay=true, tag=%s",
			host, p, c.UUID, n.SNI, n.RealityPublic, n.ShortID, flow, name)
	case "vless-ws":
		// 客户端看到的是 Cloudflare 的正规证书，正常校验，不跳过
		e.Link = fmt.Sprintf("vless://%s@%s:%d?encryption=none&security=tls&sni=%s&fp=chrome&type=ws&host=%s&path=%s#%s",
			c.UUID, host, p, uriEncode(n.SNI), uriEncode(n.SNI), uriEncode(n.Path), uriEncode(name))
		e.Clash = fmt.Sprintf(`- {name: "%s", type: vless, server: "%s", port: %d, uuid: "%s", network: ws, udp: true, tls: true, servername: "%s", client-fingerprint: chrome, ws-opts: {path: "%s", headers: {Host: "%s"}}}`,
			name, ip, p, c.UUID, n.SNI, n.Path, n.SNI)
		e.QX = fmt.Sprintf("vless=%s:%d, method=none, password=%s, obfs=wss, obfs-host=%s, obfs-uri=%s, tls-verification=true, fast-open=true, udp-relay=true, tag=%s",
			host, p, c.UUID, n.SNI, n.Path, name)
	case "anytls":
		// 密码不做 URL 编码：AnyTLS 客户端不会解码 userinfo；密码只含字母数字
		e.Link = fmt.Sprintf("anytls://%s@%s:%d?sni=%s&fp=chrome&insecure=1#%s", c.Password, host, p, uriEncode(n.SNI), uriEncode(name))
		e.Clash = fmt.Sprintf(`- {name: "%s", type: anytls, server: "%s", port: %d, password: "%s", client-fingerprint: chrome, udp: true, sni: "%s", skip-cert-verify: true}`,
			name, ip, p, c.Password, n.SNI)
		e.QX = fmt.Sprintf("anytls=%s:%d, password=%s, over-tls=true, tls-host=%s, tls-verification=false, fast-open=true, udp-relay=true, tag=%s", host, p, c.Password, n.SNI, name)
	case "shadowsocks":
		pw := n.SSKey + ":" + c.Password
		e.Link = fmt.Sprintf("ss://%s@%s:%d#%s", base64.StdEncoding.EncodeToString([]byte(ssMethod+":"+pw)), host, p, uriEncode(name))
		e.Clash = fmt.Sprintf(`- {name: "%s", type: ss, server: "%s", port: %d, cipher: %s, password: "%s", udp: true}`, name, ip, p, ssMethod, pw)
		e.QX = fmt.Sprintf("shadowsocks=%s:%d, method=%s, password=%s, fast-open=true, udp-relay=true, tag=%s", host, p, ssMethod, pw, name)
	case "trojan":
		e.Link = fmt.Sprintf("trojan://%s@%s:%d?security=tls&sni=%s&allowInsecure=1#%s", uriEncode(c.Password), host, p, uriEncode(n.SNI), uriEncode(name))
		e.Clash = fmt.Sprintf(`- {name: "%s", type: trojan, server: "%s", port: %d, password: "%s", client-fingerprint: chrome, udp: true, sni: "%s", skip-cert-verify: true}`,
			name, ip, p, c.Password, n.SNI)
		e.QX = fmt.Sprintf("trojan=%s:%d, password=%s, over-tls=true, tls-host=%s, tls-verification=false, fast-open=true, udp-relay=true, tag=%s", host, p, c.Password, n.SNI, name)
	case "hysteria2":
		hop := ""
		if n.HopStart > 0 {
			hop = fmt.Sprintf("%d-%d", n.HopStart, n.HopEnd)
		}
		q := "sni=" + uriEncode(n.SNI) + "&insecure=1"
		if n.ObfsType != "" {
			q += "&obfs=" + uriEncode(n.ObfsType) + "&obfs-password=" + uriEncode(n.ObfsPass)
		}
		if hop != "" {
			q += "&mport=" + uriEncode(hop)
		}
		// 按 Hysteria2 官方 URI 规范：主端口保持监听端口，跳跃范围放 mport
		e.Link = fmt.Sprintf("hysteria2://%s@%s:%d/?%s#%s", uriEncode(c.Password), host, p, q, uriEncode(name))
		e.Clash = fmt.Sprintf(`- {name: "%s", type: hysteria2, server: "%s", port: %d, password: "%s", sni: "%s", skip-cert-verify: true`, name, ip, p, c.Password, n.SNI)
		if n.ObfsType != "" {
			e.Clash += fmt.Sprintf(`, obfs: %s, obfs-password: "%s"`, n.ObfsType, n.ObfsPass)
		}
		if hop != "" {
			e.Clash += fmt.Sprintf(`, ports: "%s", hop-interval: 30`, hop)
		}
		e.Clash += "}"
		e.QX = fmt.Sprintf("hysteria2=%s:%d, password=%s, tls-host=%s, tls-verification=false, udp-relay=true", host, p, c.Password, n.SNI)
		if hop != "" {
			e.QX += fmt.Sprintf(", port-hopping=%s, port-hopping-interval=30", hop)
		}
		switch n.ObfsType {
		case "gecko":
			e.QX += ", gecko-password=" + n.ObfsPass
		case "salamander":
			e.QX += ", salamander-password=" + n.ObfsPass
		}
		e.QX += ", tag=" + name
	case "tuic":
		// Quantumult X 不支持 TUIC，只给通用和 Clash
		e.Link = fmt.Sprintf("tuic://%s:%s@%s:%d?sni=%s&alpn=%s&allow_insecure=1&congestion_control=bbr&udp_relay_mode=native#%s",
			c.UUID, uriEncode(c.Password), host, p, uriEncode(n.SNI), uriEncode("h3"), uriEncode(name))
		e.Clash = fmt.Sprintf(`- {name: "%s", type: tuic, server: "%s", port: %d, uuid: "%s", password: "%s", alpn: [h3], disable-sni: false, reduce-rtt: false, udp-relay-mode: native, congestion-controller: bbr, skip-cert-verify: true, sni: "%s"}`,
			name, ip, p, c.UUID, c.Password, n.SNI)
	case "mieru":
		e.Link = fmt.Sprintf("mierus://%s:%s@%s?profile=%s&port=%d&protocol=TCP", uriEncode(c.Name), uriEncode(c.Password), host, uriEncode(name), p)
		e.Clash = fmt.Sprintf(`- {name: "%s", type: mieru, server: "%s", port: %d, transport: TCP, udp: true, username: "%s", password: "%s"}`, name, ip, p, c.Name, c.Password)
		e.QX = fmt.Sprintf("mieru=%s:%d, username=%s, password=%s, fast-open=true, udp-relay=true, udp-over-tcp=true, tag=%s", host, p, c.Name, c.Password, name)
	case "socks":
		e.IsSocks = true
		e.Link = fmt.Sprintf("socks5://%s:%s@%s:%d", uriEncode(c.Name), uriEncode(c.Password), host, p)
	}
	// Clash：TCP 协议加上 tfo: true（TCP Fast Open）
	if protoTCP(n.Proto) && strings.HasSuffix(e.Clash, "}") {
		e.Clash = strings.TrimSuffix(e.Clash, "}") + ", tfo: true}"
	}
	return e
}

// exportHost 导出里的连接地址：vless-ws 连优选地址（没填就连域名），其他协议连本机公网 IP
func (n *Node) exportHost(ip string) string {
	switch {
	case !protoByName(n.Proto).CDN:
		return ip
	case n.CDN != "":
		return n.CDN
	}
	return n.SNI
}
