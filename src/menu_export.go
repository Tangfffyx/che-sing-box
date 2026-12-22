package main

// 导出配置：每个节点显示通用链接、Clash、QX 三种格式；按 m 进入单独的二维码页

import (
	"strconv"
	"strings"
)

type qrItem struct{ label, uri string }

// nodeBlock 渲染一个节点的导出卡片，可扫码时返回二维码项
func nodeBlock(n *Node, u *User, ip string) (string, *qrItem) {
	e := buildExport(n, credFor(u, n), ip)
	var sb strings.Builder
	if e.IsSocks {
		sb.WriteString("\n  " + cC + "▸ " + e.Name + cNC + " " + cD + "（中转对接串，请复制粘贴到中转机）" + cNC + "\n")
		sb.WriteString("    " + cD + "对接串" + cNC + " " + e.Link + "\n")
		return sb.String(), nil
	}
	sb.WriteString("\n  " + cC + "▸ " + e.Name + cNC + "\n")
	sb.WriteString("    " + cD + "通用" + cNC + "  " + e.Link + "\n")
	sb.WriteString("    " + cD + "Clash" + cNC + " " + e.Clash + "\n")
	if e.QX != "" {
		sb.WriteString("    " + cD + "QX" + cNC + "    " + e.QX + "\n")
	}
	return sb.String(), &qrItem{e.Name, e.Link}
}

func showQRPage(items []qrItem) {
	clearScreen()
	title("节点二维码", 46)
	for _, it := range items {
		printf("\n  %s▸ %s%s\n", cC, it.label, cNC)
		if q, err := renderQR(it.uri); err == nil {
			printf("%s", q)
		} else {
			warn("链接过长，无法生成二维码，请直接复制链接。")
		}
	}
	printf("\n")
	prompt("按回车返回: ")
}

// linkLoop 显示链接正文，输入 m 进二维码页，回车返回
func linkLoop(body string, items []qrItem, pageTitle string, firstInline bool) {
	if !isTTY() {
		printf("%s\n", body)
		return
	}
	first := true
	for {
		if !(first && firstInline) {
			clearScreen()
			title(pageTitle, 50)
		}
		first = false
		printf("%s\n", body)
		if len(items) == 0 {
			pause()
			return
		}
		switch strings.ToLower(prompt("输入 m 查看二维码，回车返回: ")) {
		case "", "0", "q":
			return
		case "m":
			showQRPage(items)
		}
	}
}

func exportMenu() { exportUser(adminName, false) }

// exportUser 导出某个用户的节点；locked=false 时可输入编号切换到其他用户
func exportUser(name string, locked bool) {
	ip := ""
	for {
		clearScreen()
		s, err := loadState()
		if err != nil {
			errf("%v", err)
			pause()
			return
		}
		title("导出配置", 50)
		if ip == "" {
			if ip = publicIP(); ip == "" {
				errf("未能获取本机公网 IP，暂未生成链接和二维码。")
				warn("请检查服务器网络连接后重试。")
				pause()
				return
			}
		}
		u := s.User(name)
		if u == nil {
			u, name = s.Admin(), adminName
		}
		var sb strings.Builder
		var items []qrItem
		if st := u.Status(today()); st != stNormal {
			sb.WriteString("\n  " + cY + "!" + cNC + " 用户 " + name + " 当前为「" + st.Text() + "」，重新启用前无法连接。\n")
		}
		sb.WriteString("\n  " + cB + "直连节点" + cNC + "\n")
		count := 0
		for i := range s.Nodes {
			if !u.HasNode(s.Nodes[i].ID) {
				continue
			}
			b, q := nodeBlock(&s.Nodes[i], u, ip)
			sb.WriteString(b)
			if q != nil {
				items = append(items, *q)
			}
			count++
		}
		if count == 0 {
			if len(s.Nodes) == 0 {
				sb.WriteString("    " + cD + "暂无直连节点" + cNC + "\n")
			} else {
				sb.WriteString("    " + cD + "用户 " + name + " 暂无可用节点，请先分配节点" + cNC + "\n")
			}
		}
		var relayBlocks strings.Builder
		for _, r := range s.Relays {
			base := s.Node(r.Node)
			if base == nil || !u.HasNode(r.ID) {
				continue
			}
			rn := *base
			rn.ID = r.ID
			b, q := nodeBlock(&rn, u, ip)
			relayBlocks.WriteString(b)
			if q != nil {
				items = append(items, *q)
			}
		}
		if relayBlocks.Len() > 0 {
			sb.WriteString("\n  " + cB + "中转节点" + cNC + "\n")
			sb.WriteString(relayBlocks.String())
		}
		printf("%s\n", sb.String())
		if !isTTY() {
			return
		}
		canSwitch := !locked && len(s.Users) > 1
		if canSwitch {
			for i := range s.Users {
				label := s.Users[i].Name
				if label == adminName {
					label = "管理员"
				}
				cur := ""
				if s.Users[i].Name == name {
					cur = " " + cG + "(当前)" + cNC
				}
				printf("  %s%d.%s %s%s%s%s\n", cC, i+1, cNC, cTxt, label, cNC, cur)
			}
			printf("\n")
		}
		msg := "输入 m 查看二维码，回车返回: "
		if canSwitch {
			msg = "输入用户编号切换，输入 m 查看二维码，回车返回: "
		}
	input:
		for {
			v := strings.ToLower(prompt(msg))
			switch v {
			case "", "0", "q":
				return
			case "m":
				if len(items) == 0 {
					warn("当前暂无可生成二维码的节点。")
					continue
				}
				showQRPage(items)
				break input
			}
			if n, err := strconv.Atoi(v); err == nil && canSwitch && n >= 1 && n <= len(s.Users) {
				name = s.Users[n-1].Name
				break input
			}
			warn("无效输入：%s", v)
		}
	}
}

// cdnSteps vless-ws 装完后还要在 Cloudflare 后台做的两步，漏了就连不上
func cdnSteps(n *Node, ip string) string {
	rec := "A"
	if strings.Contains(ip, ":") {
		rec = "AAAA"
	}
	return "\n  " + cY + "!" + cNC + " " + n.ID + " 还需在 Cloudflare 后台完成两步：\n" +
		"    1. DNS 添加 " + rec + " 记录：" + cC + n.SNI + cNC + " → " + cC + ip + cNC + "，点亮小云朵\n" +
		"    2. SSL/TLS 加密模式设为「完全」\n"
}

// showAfterInstall 装完节点后显示本次新装节点的链接（默认不刷二维码，按 m 进入二维码页）
func showAfterInstall(ids []string) {
	s, err := loadState()
	if err != nil || len(ids) == 0 {
		pause()
		return
	}
	ip := publicIP()
	if ip == "" {
		warn("未能获取本机公网 IP，暂不生成链接；请检查网络后在「导出配置」中查看。")
		pause()
		return
	}
	var sb strings.Builder
	var items []qrItem
	for _, id := range ids {
		n := s.Node(id)
		if n == nil {
			continue
		}
		b, q := nodeBlock(n, s.Admin(), ip)
		sb.WriteString(b)
		if q != nil {
			items = append(items, *q)
		}
	}
	for _, id := range ids {
		if n := s.Node(id); n != nil && protoByName(n.Proto).CDN {
			sb.WriteString(cdnSteps(n, ip))
		}
	}
	linkLoop(sb.String(), items, "节点配置", true)
}
