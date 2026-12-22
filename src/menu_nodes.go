package main

// 节点管理：节点表格、安装节点（支持多选、极速 / 自定义）、卸载节点

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func nodeMenu() {
	for {
		clearScreen()
		s, err := loadState()
		if err != nil {
			errf("%v", err)
			pause()
			return
		}
		title("节点管理", 44)
		var rows []string
		for _, p := range protos {
			var ports []string
			for _, n := range s.Nodes {
				if n.Proto == p.Name {
					ports = append(ports, strconv.Itoa(n.Port))
				}
			}
			if len(ports) > 0 {
				rows = append(rows, pad(cW+p.Name+cNC, 18)+pad(cG+"● 已安装"+cNC, 14)+cC+strings.Join(ports, ", ")+cNC)
			} else {
				rows = append(rows, pad(cD+p.Name+cNC, 18)+pad(cD+"○ 未安装"+cNC, 14)+cD+"—"+cNC)
			}
		}
		w := 44
		for _, r := range rows {
			if dw := displayWidth(r); dw > w {
				w = dw
			}
		}
		printf("  %s%s%s端口%s\n", pad(cD+"协议"+cNC, 18), pad(cD+"状态"+cNC, 14), cD, cNC)
		hr(w)
		for _, r := range rows {
			printf("  %s\n", r)
		}
		hr(w)
		printf("\n")
		menuItem("1", cC, "安装节点")
		menuItem("2", cR, "卸载节点")
		hasWS := len(cdnNodes(s)) > 0
		if hasWS {
			menuItem("3", cC, "修改优选地址")
		}
		menuBack("返回")
		printf("\n")
		switch prompt("请选择操作（回车返回）: ") {
		case "1":
			installNodesMenu()
		case "2":
			removeNodesMenu()
		case "3":
			if hasWS {
				cdnMenu()
			} else {
				flashWarn("无效输入")
			}
		case "", "0", "q", "Q":
			return
		default:
			flashWarn("无效输入")
		}
	}
}

// ---------- 端口 ----------

func portTakenByNode(s *State, proto string, port int) bool {
	return portNodeOwner(s, proto, port) != ""
}

// portNodeOwner 端口被已有节点占用时返回该节点 id（TCP、UDP 分开算）
func portNodeOwner(s *State, proto string, port int) string {
	p := protoByName(proto)
	for _, n := range s.Nodes {
		if n.Port != port {
			continue
		}
		for _, a := range protoByName(n.Proto).Layers {
			for _, b := range p.Layers {
				if a == b {
					return n.ID
				}
			}
		}
	}
	return ""
}

// systemPortOwner 端口被本机其他进程占用时返回进程名
func systemPortOwner(proto string, port int) string {
	for _, l := range protoByName(proto).Layers {
		if o := portOwner(port, l); o != "" {
			return o
		}
	}
	return ""
}

func portFree(s *State, proto string, port int) bool {
	return !portTakenByNode(s, proto, port) && systemPortOwner(proto, port) == ""
}

// portOwnerName 端口被占用时返回占用者（节点 id 或进程名），空闲时返回空
func portOwnerName(s *State, proto string, port int) string {
	if id := portNodeOwner(s, proto, port); id != "" {
		return id
	}
	return systemPortOwner(proto, port)
}

// portNote 推荐端口不是首选端口时，说明首选端口被谁占用
func portNote(s *State, proto string, port int) string {
	first := protoByName(proto).Ports[0]
	if port == first {
		return ""
	}
	if o := portOwnerName(s, proto, first); o != "" {
		return fmt.Sprintf("%d 已被 %s 占用", first, o)
	}
	return ""
}

// autoPickPort 先按顺位挑常用端口，都占满了才用 10000～50000 的随机端口。
// 经 Cloudflare 的协议只能用它支持的那几个端口，占满就返回 false。
func autoPickPort(s *State, proto string) (int, bool) {
	for _, port := range protoByName(proto).Ports {
		if portFree(s, proto, port) {
			return port, true
		}
	}
	if protoByName(proto).CDN {
		return 0, false
	}
	for i := 0; i < 40; i++ {
		port := 10000 + rand.IntN(40000)
		if portFree(s, proto, port) {
			return port, true
		}
	}
	return 0, false
}

// customPort 自定义端口：回车用推荐端口，冲突时说明原因并推荐空闲端口
func customPort(s *State, proto string) (int, bool) {
	p := protoByName(proto)
	def, ok := autoPickPort(s, proto)
	if !ok {
		if p.CDN {
			errf("%s", cdnPortsFull(p))
			return 0, false
		}
		def = p.Ports[0]
	}
	msg := fmt.Sprintf("%s 端口（回车默认 %d）: ", p.Label, def)
	if note := portNote(s, proto, def); ok && note != "" {
		msg = fmt.Sprintf("%s 端口（回车默认 %d，%s）: ", p.Label, def, note)
	} else if len(p.Layers) == 1 && p.Layers[0] == "udp" {
		msg = fmt.Sprintf("%s 端口（回车默认 %d，可与 TCP 协议共用同一端口）: ", p.Label, def)
	}
	for {
		port, ok := askPort(msg, def)
		if !ok {
			return 0, false
		}
		reason := ""
		if p.CDN && !slices.Contains(p.Ports, port) {
			reason = fmt.Sprintf("Cloudflare 不支持端口 %d，只能用 %s", port, joinPorts(p.Ports))
		} else if id := portNodeOwner(s, proto, port); id != "" {
			reason = fmt.Sprintf("端口 %d 已被 %s 占用", port, id)
		} else if o := systemPortOwner(proto, port); o != "" {
			reason = fmt.Sprintf("端口 %d 正被系统进程 %s 占用", port, o)
		}
		if reason == "" {
			return port, true
		}
		if sug, ok := autoPickPort(s, proto); ok {
			warn("%s，已为你推荐空闲端口 %d。", reason, sug)
			def = sug
			msg = fmt.Sprintf("请输入新端口（回车使用推荐端口 %d，输入 0 返回）: ", sug)
		} else {
			warn("%s，请手动输入其他空闲端口（输入 0 返回）。", reason)
		}
	}
}

func joinPorts(ports []int) string {
	var s []string
	for _, p := range ports {
		s = append(s, strconv.Itoa(p))
	}
	return strings.Join(s, "、")
}

func cdnPortsFull(p *Proto) string {
	return fmt.Sprintf("Cloudflare 支持的端口（%s）都已被占用，请先腾出一个。", joinPorts(p.Ports))
}

// ---------- vless-ws 的域名和优选地址 ----------

var (
	domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
	wsPathRe = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)
)

// cleanHost 去掉粘贴时带上的 https://、结尾的斜杠和 IPv6 的方括号
func cleanHost(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	v = strings.TrimPrefix(strings.TrimPrefix(v, "https://"), "http://")
	v = strings.TrimRight(v, "/.")
	if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		v = v[1 : len(v)-1]
	}
	return v
}

func normalizeDomain(v string) (string, bool) {
	v = cleanHost(v)
	return v, len(v) <= 253 && domainRe.MatchString(v)
}

// normalizeCDN 优选地址：IP 或域名，不带端口
func normalizeCDN(v string) (string, bool) {
	v = cleanHost(v)
	if a, err := netip.ParseAddr(v); err == nil && a.Zone() == "" {
		return a.String(), true
	}
	return normalizeDomain(v)
}

// askCDN 填优选地址；直接回车返回空
func askCDN(msg string) string {
	for {
		v := prompt(msg)
		if v == "" {
			return ""
		}
		if a, ok := normalizeCDN(v); ok {
			return a
		}
		warn("格式不对，请只填 IP 或域名，不带端口。")
	}
}

// ---------- 各协议参数 ----------

func askSNI() string {
	sug := randomDomain()
	v := prompt(fmt.Sprintf("伪装域名 SNI（回车默认 %s，或手动输入）: ", sug))
	if v == "" {
		v = sug
	}
	param("SNI", v)
	return v
}

var shortIDRe = regexp.MustCompile(`^([0-9a-fA-F]{2}){0,8}$`)

// buildNode 按极速 / 自定义收集一个协议的参数；用户中途返回时 ok=false
func buildNode(work *State, proto string, custom bool) (Node, bool) {
	p := protoByName(proto)
	n := Node{Proto: proto, Salt: randHex(16), CreatedAt: nowText()}
	var ok bool
	pickPort := func() bool {
		if custom {
			n.Port, ok = customPort(work, proto)
			return ok
		}
		if n.Port, ok = autoPickPort(work, proto); !ok {
			if p.CDN {
				errf("%s", cdnPortsFull(p))
				return false
			}
			errf("未能自动找到空闲端口，请稍后重试或改用自定义参数手动指定端口。")
			return false
		}
		return true
	}
	switch proto {
	case "anytls", "trojan", "tuic":
		if !pickPort() {
			return n, false
		}
		if custom {
			n.SNI = askSNI()
		} else {
			n.SNI = randomDomain()
			udp := ""
			if proto == "tuic" {
				udp = "UDP "
			}
			say("极速配置 %s：端口 %s%d，SNI %s", p.Label, udp, n.Port, n.SNI)
		}
	case "hysteria2":
		if !pickPort() {
			return n, false
		}
		n.ID = nodeID(proto, n.Port)
		if !custom {
			n.SNI = randomDomain()
			n.ObfsType, n.ObfsPass = "gecko", bytesToAlnum(randBytes(16))
			if a, b, ok := randomHopRange(work, n.Port, n.ID, nil); ok {
				n.HopStart, n.HopEnd = a, b
			}
			hop := ""
			if n.HopStart > 0 {
				hop = fmt.Sprintf("，端口跳跃 %d-%d", n.HopStart, n.HopEnd)
			}
			say("极速配置 Hysteria2：端口 UDP %d，SNI %s，混淆 gecko%s", n.Port, n.SNI, hop)
			break
		}
		n.SNI = askSNI()
		switch prompt("混淆类型（1=gecko，2=salamander，3=不启用，回车默认 1）: ") {
		case "2":
			n.ObfsType = "salamander"
		case "3":
			n.ObfsType = ""
		default:
			n.ObfsType = "gecko"
		}
		if n.ObfsType != "" {
			for {
				v := prompt("混淆密码（至少 4 位，回车随机生成）: ")
				if v == "" {
					v = bytesToAlnum(randBytes(16))
				} else if len(v) < 4 {
					warn("混淆密码至少需要 4 个字符（兼容 Quantumult X 要求），请重新输入或回车随机生成。")
					continue
				}
				n.ObfsPass = v
				break
			}
			param("混淆类型", n.ObfsType)
			param("混淆密码", n.ObfsPass)
		}
		if strings.EqualFold(prompt("启用端口跳跃（回车默认开启，输入 n 关闭）: "), "n") {
			break
		}
		a, b, ok := randomHopRange(work, n.Port, n.ID, nil)
		def := ""
		if ok {
			def = fmt.Sprintf("%d-%d", a, b)
		}
		for {
			v := prompt(fmt.Sprintf("端口跳跃范围（回车默认 %s）: ", def))
			if v == "" {
				v = def
			}
			m := regexp.MustCompile(`^(\d+)-(\d+)$`).FindStringSubmatch(v)
			if m == nil {
				warn("范围格式不对，应为 起始-结束，如 42310-45545。")
				continue
			}
			a, _ = strconv.Atoi(m[1])
			b, _ = strconv.Atoi(m[2])
			if !hopRangeValid(a, b, n.Port) {
				warn("范围无效：起始 ≥1024、结束 ≤65535、结束大于起始，且不能包含监听端口 %d。", n.Port)
				continue
			}
			if hopRangeUsed(work, a, b, n.ID) {
				warn("范围 %d-%d 已被其他 Hysteria2 节点占用，请换一个范围。", a, b)
				continue
			}
			n.HopStart, n.HopEnd = a, b
			break
		}
	case "vless-reality":
		if !pickPort() {
			return n, false
		}
		n.ShortID = hex.EncodeToString(randBytes(4))
		if !custom {
			n.RealityPrivate, n.RealityPublic = realityKeypair()
			n.SNI = speedPickDomain(false)
			if n.SNI == "" {
				n.SNI = "www.microsoft.com"
			}
			say("极速配置 Reality：端口 %d，SNI %s", n.Port, n.SNI)
			break
		}
		if v := prompt("Private Key（回车自动生成）: "); v == "" {
			n.RealityPrivate, n.RealityPublic = realityKeypair()
		} else {
			pub, err := realityPublicFrom(v)
			if err != nil {
				warn("Private Key 格式不对，请回车自动生成或粘贴正确的私钥。")
				return n, false
			}
			n.RealityPrivate, n.RealityPublic = v, pub
		}
		param("Private Key", n.RealityPrivate)
		param("Public Key", n.RealityPublic)
		for {
			v := prompt("Short ID（回车随机生成）: ")
			if v == "" {
				break
			}
			if !shortIDRe.MatchString(v) {
				warn("Short ID 应为 0～16 位十六进制字符（位数为偶数），如 a1b2c3d4。")
				continue
			}
			n.ShortID = strings.ToLower(v)
			break
		}
		param("Short ID", n.ShortID)
		menuItem("1", cC, "自动测速选择推荐域名（推荐）")
		menuItem("2", cC, "手动输入域名")
		if prompt("请选择域名填写方式（回车默认 1）: ") == "2" {
			v := prompt("请输入 Reality 域名（回车返回）: ")
			if v == "" {
				return n, false
			}
			n.SNI = v
			param("SNI", v)
		} else if n.SNI = speedPickDomain(true); n.SNI == "" {
			warn("自动测速失败，请稍后重试或手动输入域名。")
			return n, false
		}
	case "vless-ws":
		if !pickPort() {
			return n, false
		}
		for {
			v := prompt("Cloudflare 域名（如 ws.example.com，回车返回）: ")
			if v == "" {
				return n, false
			}
			if n.SNI, ok = normalizeDomain(v); ok {
				break
			}
			warn("域名格式不对，示例：ws.example.com")
		}
		n.CDN = askCDN("优选地址（IP 或域名，回车跳过）: ")
		n.Path = "/" + bytesToAlnum(randBytes(12))
		if !custom {
			say("极速配置 VLESS WS：端口 %d，路径 %s", n.Port, n.Path)
			break
		}
		for {
			v := prompt(fmt.Sprintf("路径（回车默认 %s）: ", n.Path))
			if v == "" {
				break
			}
			if !strings.HasPrefix(v, "/") {
				v = "/" + v
			}
			if wsPathRe.MatchString(v) {
				n.Path = v
				break
			}
			warn("路径只能包含字母、数字和 - _ . ~ /")
		}
		param("路径", n.Path)
	case "shadowsocks":
		checkTime("Shadowsocks 2022")
		if !pickPort() {
			return n, false
		}
		n.SSKey = base64.StdEncoding.EncodeToString(randBytes(16))
		if !custom {
			say("极速配置 Shadowsocks 2022：端口 %d", n.Port)
		}
	case "mieru":
		checkTime("mieru")
		if !pickPort() {
			return n, false
		}
		if !custom {
			say("极速配置 mieru：端口 %d", n.Port)
		}
	case "socks":
		if !pickPort() {
			return n, false
		}
		if !custom {
			say("极速配置 SOCKS5（落地机）：端口 %d", n.Port)
		}
	}
	n.ID = nodeID(proto, n.Port)
	return n, true
}

func speedPickDomain(show bool) string {
	var d string
	var ms int
	spin("正在并行测速挑选 Reality 推荐域名...", func() error {
		var err error
		d, ms, err = pickRealityDomain()
		return err
	})
	if d != "" && show {
		param("SNI", fmt.Sprintf("%s (%d ms)", d, ms))
	}
	return d
}

// ---------- 安装节点 ----------

func installNodesMenu() {
	printf("\n  %s可安装的协议%s %s（支持多选，用 + 连接，如 1+3）%s\n", cW, cNC, cD, cNC)
	hr(46)
	for i, p := range protos {
		printf("  %s%d.%s %s%s%s%s\n", cC, i+1, cNC, pad(p.Name, 16), cD, p.Desc, cNC)
	}
	hr(46)
	sel := prompt("请输入协议编号（回车返回）: ")
	if sel == "" {
		return
	}
	idxs, bad := parseIndexes(sel, len(protos))
	if bad != "" || len(idxs) == 0 {
		warn("输入无效：%s", bad)
		pause()
		return
	}
	printf("\n")
	custom := strings.EqualFold(prompt("回车极速配置，输入 c 自定义参数: "), "c")

	work, err := loadState()
	if err != nil {
		errf("%v", err)
		pause()
		return
	}
	var added []Node
	cleanup := func() {
		for _, n := range added {
			crt, key := certPath(n.ID)
			os.Remove(crt)
			os.Remove(key)
		}
	}
	for _, i := range idxs {
		n, ok := buildNode(work, protos[i-1].Name, custom)
		if !ok {
			cleanup()
			pause()
			return
		}
		if protos[i-1].TLS {
			crt, key := certPath(n.ID)
			if err := writeSelfSigned(n.SNI, crt, key); err != nil {
				errf("生成 %s 配置失败：证书文件未能生成。", protos[i-1].Label)
				techDetail("%v", err)
				cleanup()
				pause()
				return
			}
		}
		work.Nodes = append(work.Nodes, n)
		added = append(added, n)
	}

	var applied *State
	err = spin("正在应用节点配置...", func() error {
		applied, err = commitState(func(s *State) error {
			for _, n := range added {
				if s.Node(n.ID) != nil {
					return fmt.Errorf("节点 %s 已存在", n.ID)
				}
				s.Nodes = append(s.Nodes, n)
			}
			s.SortNodes()
			return nil
		})
		return err
	})
	if err != nil {
		warn("节点安装失败。")
		techDetail("%v", err)
		cleanup()
		pause()
		return
	}
	okf("节点已安装。")
	syncHops(applied, added)

	var ids []string
	for _, n := range added {
		ids = append(ids, n.ID)
	}
	showAfterInstall(ids)
}

// syncHops 按清单重建端口跳跃规则；失败时关闭这些节点的跳跃，避免导出不能用的跳跃端口
func syncHops(s *State, changed []Node) {
	need := false
	for _, n := range changed {
		if n.Proto == "hysteria2" {
			need = true
		}
	}
	if !need {
		return
	}
	if err := hopSync(s); err != nil {
		hasHop := false
		for _, n := range changed {
			if n.HopStart > 0 {
				hasHop = true
			}
		}
		if !hasHop {
			return
		}
		warn("本机不允许修改防火墙（常见于部分容器机），端口跳跃已关闭，节点照常可用。")
		techDetail("%v", err)
		updateState(func(st *State) error {
			for i := range st.Nodes {
				for _, n := range changed {
					if st.Nodes[i].ID == n.ID {
						st.Nodes[i].HopStart, st.Nodes[i].HopEnd = 0, 0
					}
				}
			}
			return nil
		})
		return
	}
	for _, n := range changed {
		if n.HopStart > 0 {
			okf("端口跳跃已启用：UDP %d-%d -> %d（%s）。", n.HopStart, n.HopEnd, n.Port, n.ID)
		}
	}
}

// ---------- 修改优选地址 ----------

func cdnNodes(s *State) []Node {
	var list []Node
	for _, n := range s.Nodes {
		if protoByName(n.Proto).CDN {
			list = append(list, n)
		}
	}
	return list
}

// setCDN 只改导出用的地址，sing-box 配置不变，不重载
func setCDN(id, addr string) error {
	return updateState(func(s *State) error {
		n := s.Node(id)
		if n == nil {
			return fmt.Errorf("节点 %s 已不存在", id)
		}
		n.CDN = addr
		return nil
	})
}

func cdnMenu() {
	pick := ""
	for {
		clearScreen()
		s, err := loadState()
		if err != nil {
			errf("%v", err)
			pause()
			return
		}
		title("修改优选地址", 46)
		nodes := cdnNodes(s)
		if len(nodes) == 0 {
			return
		}
		if len(nodes) == 1 {
			pick = nodes[0].ID
		}
		n := s.Node(pick)
		if n == nil {
			for i, m := range nodes {
				printf("  %s%d.%s %s%s\n", cC, i+1, cNC, pad(cTxt+m.ID+cNC, 12), cD+m.exportHost("")+cNC)
			}
			printf("\n")
			v := prompt("请选择节点编号（回车返回）: ")
			if v == "" || v == "0" {
				return
			}
			i, err := strconv.Atoi(v)
			if err != nil || i < 1 || i > len(nodes) {
				flashWarn("无效输入：%s", v)
				continue
			}
			pick = nodes[i-1].ID
			continue
		}
		kv("节点", cC+n.ID+cNC)
		kv("域名", cC+n.SNI+cNC)
		if n.CDN == "" {
			kv("优选地址", cD+"未设置（直接连接域名）"+cNC)
		} else {
			kv("优选地址", cC+n.CDN+cNC)
		}
		printf("\n")
		menuItem("1", cC, "修改优选地址")
		if n.CDN != "" {
			menuItem("2", cR, "清除（改回连接域名）")
		}
		menuBack("返回")
		printf("\n")
		addr := ""
		switch v := prompt("请选择操作（回车返回）: "); {
		case v == "1":
			if addr = askCDN("新的优选地址（IP 或域名，回车返回）: "); addr == "" {
				continue
			}
		case v == "2" && n.CDN != "":
		case v == "" || v == "0" || v == "q" || v == "Q":
			if len(nodes) == 1 {
				return
			}
			pick = ""
			continue
		default:
			flashWarn("无效输入")
			continue
		}
		if err := setCDN(n.ID, addr); err != nil {
			commitFailed(err)
			continue
		}
		flashOK("已保存，请到「导出配置」重新导入该节点。")
	}
}

// ---------- 卸载节点 ----------

func removeNodesMenu() {
	s, err := loadState()
	if err != nil {
		errf("%v", err)
		pause()
		return
	}
	if len(s.Nodes) == 0 {
		warn("当前没有可卸载的节点。")
		pause()
		return
	}
	printf("\n  %s已安装节点（多个用 + 连接，如 1+2）%s\n", cR, cNC)
	for i, n := range s.Nodes {
		printf("  %s%d.%s %s%s%s\n", cC, i+1, cNC, cTxt, n.ID, cNC)
	}
	printf("\n")
	sel := prompt("请输入要卸载的编号（回车返回）: ")
	if sel == "" {
		return
	}
	idxs, bad := parseIndexes(sel, len(s.Nodes))
	if bad != "" || len(idxs) == 0 {
		warn("输入无效：%s", bad)
		pause()
		return
	}
	var removed []Node
	var goneRelays []string
	for _, i := range idxs {
		removed = append(removed, s.Nodes[i-1])
		for _, r := range relaysOf(s, s.Nodes[i-1].ID) {
			goneRelays = append(goneRelays, r.ID)
		}
	}
	var applied *State
	err = spin("正在卸载节点并应用配置...", func() error {
		applied, err = commitState(func(st *State) error {
			keep := st.Nodes[:0]
			var ids []string
			for _, n := range st.Nodes {
				drop := false
				for _, r := range removed {
					if r.ID == n.ID {
						drop = true
					}
				}
				if drop {
					ids = append(ids, n.ID)
				} else {
					keep = append(keep, n)
				}
			}
			st.Nodes = keep
			removeNodeFromUsers(st, ids)
			return nil
		})
		return err
	})
	if err != nil {
		warn("节点卸载失败。")
		techDetail("%v", err)
		pause()
		return
	}
	for _, n := range removed {
		crt, key := certPath(n.ID)
		os.Remove(crt)
		os.Remove(key)
	}
	for _, n := range removed {
		if n.Proto == "hysteria2" && n.HopStart > 0 {
			if err := hopSync(applied); err != nil {
				warn("端口跳跃规则清理失败。")
				techDetail("%v", err)
			}
			break
		}
	}
	okf("节点已卸载。")
	if len(goneRelays) > 0 {
		say("同时删除了基于这些节点的中转节点：%s", strings.Join(goneRelays, "、"))
	}
	pause()
}
