package main

// 导出配置：每个节点显示通用链接、Clash、QX 三种格式；按 m 进入单独的二维码页

import (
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

func exportMenu() {
	s, err := loadState()
	if err != nil {
		errf("%v", err)
		pause()
		return
	}
	clearScreen()
	title("导出配置", 50)
	ip := publicIP()
	if ip == "" {
		errf("未能获取本机公网 IP，暂未生成链接和二维码。")
		warn("请检查服务器网络连接后重试。")
		pause()
		return
	}
	admin := s.Admin()
	var sb strings.Builder
	var items []qrItem
	sb.WriteString("\n  " + cB + "直连节点" + cNC + "\n")
	if len(s.Nodes) == 0 {
		sb.WriteString("    " + cD + "暂无直连节点" + cNC + "\n")
	}
	for i := range s.Nodes {
		b, q := nodeBlock(&s.Nodes[i], admin, ip)
		sb.WriteString(b)
		if q != nil {
			items = append(items, *q)
		}
	}
	linkLoop(sb.String(), items, "导出配置", true)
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
	linkLoop(sb.String(), items, "节点配置", true)
}
