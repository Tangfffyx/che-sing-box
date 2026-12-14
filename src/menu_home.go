package main

// 首页、首次运行引导、安装与卸载

import (
	"fmt"
	"os"
)

func homeTitle() string { return "CHE 拼车管理 v" + Version }

func homeMenu() {
	// 首次运行：没装 sing-box 且没有保留的数据时，直接引导安装
	if isTTY() && singboxVersion() == "" && !stateExists() {
		for {
			clearScreen()
			title(homeTitle(), 56)
			printf("  %s检测到本机尚未安装 sing-box%s\n\n", cY, cNC)
			c := prompt("直接按回车立即安装（输入 m 进入完整菜单，q 退出）: ")
			if c == "q" || c == "Q" {
				return
			}
			if c == "m" || c == "M" {
				break
			}
			if c == "" {
				installSingBox()
				break
			}
			warn("输入无效：%s。请直接按回车安装，或输入 m 进入菜单 / q 退出。", c)
			pause()
		}
	}
	for {
		clearScreen()
		s, err := loadState()
		if err != nil {
			s = newState()
			flashWarn("%v", err)
		}
		title(homeTitle(), 56)
		hr(56)
		homeSummary(s)
		hr(56)

		installLabel, badge := "安装与卸载", ""
		if singboxVersion() != "" {
			installLabel = "更新与卸载"
		}
		if sbNewer(s) != "" || cheNewer(s) != "" {
			badge = "   " + cY + "↑ 有更新" + cNC
		}
		printf("\n")
		printf("  %s1.%s %s%s%s%s\n", cC, cNC, cTxt, installLabel, cNC, badge)
		menuItem("2", cC, "节点管理")
		menuItem("3", cC, "中转管理")
		menuItem("4", cC, "导出配置")
		userBadge := ""
		if n := stoppedCount(s); n > 0 {
			userBadge = "   " + cY + fmt.Sprintf("! %d停用", n) + cNC
		}
		printf("  %s5.%s %s用户管理%s%s\n", cC, cNC, cTxt, cNC, userBadge)
		menuItem("6", cC, "WARP 分流")
		menuItem("7", cC, "Telegram Bot")
		menuItem("8", cC, "系统工具")
		printf("\n")
		menuBack("退出")
		printf("\n")
		switch prompt("请选择操作: ") {
		case "1":
			installMenu()
		case "2":
			nodeMenu()
		case "4":
			exportMenu()
		case "5":
			userMenu()
		case "3":
			relayMenu()
		case "6":
			warpMenu()
		case "7":
			tgMenu()
		case "8":
			toolsMenu()
		case "0", "q", "Q":
			return
		case "":
		default:
			flashWarn("无效输入")
		}
	}
}

// homeSummary 首页 4 行摘要：零网络请求
func homeSummary(s *State) {
	ver := cY + "(未安装 sing-box)" + cNC
	if v := singboxVersion(); v != "" {
		ver = cD + "v" + v + cNC
	}
	kv("运行状态", svcStatusText(svcSB)+"  "+ver)
	dot := cD + "○" + cNC
	if len(s.Nodes) > 0 {
		dot = cG + "●" + cNC
	}
	kv("资源概览", fmt.Sprintf("%s %s节点%s%s%d%s %s·%s %s中转%s%s%d%s %s·%s %s用户%s%s%d%s",
		dot, cD, cNC, cC, len(s.Nodes), cNC, cD, cNC, cD, cNC, cB, len(s.Relays)+relayRuleCount(s), cNC, cD, cNC, cD, cNC, cW, len(s.Users), cNC))
	kv("WARP分流", warpStatusText(s))
	kv("TG Bot", tgStatusText(s))
}

// singboxStatusLine 「运行状态」一行：状态 + 版本 + 新版本提示
func singboxStatusLine(s *State) {
	cur := singboxVersion()
	if cur == "" {
		kv("运行状态", svcStatusText(svcSB)+"  "+cY+"(未安装 sing-box)"+cNC)
		return
	}
	suffix := ""
	if l := s.Server.LatestSingBox; l != "" && versionNewer(l, cur) {
		suffix = "  " + cY + "↑ 有新版 v" + l + cNC
	}
	kv("运行状态", svcStatusText(svcSB)+"  "+cC+"v"+cur+cNC+suffix)
}

func installMenu() {
	for {
		clearScreen()
		s, _ := loadState()
		if s == nil {
			s = newState()
		}
		pageTitle, action := "安装与卸载", "安装 sing-box"
		if singboxVersion() != "" {
			pageTitle, action = "更新与卸载", "更新 sing-box"
		}
		title(pageTitle, 46)
		hr(46)
		ver := cC + "v" + Version + cNC
		if l := cheNewer(s); l != "" {
			ver += "  " + cY + "↑ 有新版 v" + l + cNC
		}
		kv("脚本版本", ver)
		singboxStatusLine(s)
		hr(46)
		printf("\n")
		newBadge := func(v string) string {
			if v == "" {
				return ""
			}
			return "   " + cY + "↑ v" + v + cNC
		}
		printf("  %s1.%s %s%s%s%s\n", cC, cNC, cTxt, action, cNC, newBadge(sbNewer(s)))
		printf("  %s2.%s %s更新脚本%s%s\n", cC, cNC, cTxt, cNC, newBadge(cheNewer(s)))
		menuItem("3", cR, "卸载 sing-box")
		menuBack("返回")
		printf("\n")
		switch prompt("请选择操作（回车返回）: ") {
		case "1":
			installSingBox()
		case "2":
			updateScript()
		case "3":
			uninstallMenu()
		case "", "0", "q", "Q":
			return
		default:
			flashWarn("无效输入")
		}
	}
}

// sbNewer sing-box 有新版本时返回新版本号
func sbNewer(s *State) string {
	if cur := singboxVersion(); cur != "" && s.Server.LatestSingBox != "" && versionNewer(s.Server.LatestSingBox, cur) {
		return s.Server.LatestSingBox
	}
	return ""
}

// cheNewer 脚本有新版本时返回新版本号（自己编译的开发版不提示）
func cheNewer(s *State) string {
	if Version != "dev" && s.Server.LatestChe != "" && versionNewer(s.Server.LatestChe, Version) {
		return s.Server.LatestChe
	}
	return ""
}

func uninstallMenu() {
	clearScreen()
	title("卸载 sing-box", 46)
	menuItem("1", cC, "仅卸载程序（保留配置数据）")
	menuItem("2", cR, "彻底卸载并清空全部数据")
	menuBack("返回")
	printf("\n")
	switch prompt("请选择卸载方式（回车返回）: ") {
	case "1":
		printf("\n")
		if !confirmYN("确认仅卸载程序并保留配置数据？[y/N]: ") {
			return
		}
		spin("正在停止服务并卸载程序...", func() error { uninstallAll(true); return nil })
		okf("卸载完成，配置数据已保留在 %s。", cheDir)
		say("重新运行一键安装命令即可恢复使用。")
		os.Exit(0)
	case "2":
		printf("\n")
		warn("彻底卸载将删除 sing-box、配置数据及脚本本身。")
		if !confirmYes("输入 yes 确认彻底卸载（回车取消）: ") {
			return
		}
		spin("正在清理服务、端口跳跃规则与全部数据...", func() error { uninstallAll(false); return nil })
		printf("\n")
		okf("已彻底卸载并清空所有文件，无需手动清理。")
		os.Exit(0)
	}
}

// warpStatusText 首页 WARP 一行
func warpStatusText(s *State) string {
	n := len(s.Rules) - relayRuleCount(s)
	switch {
	case s.Warp.Ready() && s.Warp.Global:
		return cG + "● 全部出口流量" + cNC
	case s.Warp.Ready() && n > 0:
		return cG + "● " + fmt.Sprintf("%d 条网站规则", n) + cNC
	}
	return cD + "○ 未启用" + cNC
}
