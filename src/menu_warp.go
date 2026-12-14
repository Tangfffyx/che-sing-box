package main

// WARP 分流：让指定网站或全部出口流量改走 Cloudflare IP

import (
	"net"
	"strconv"
	"strings"
)

func warpMenu() {
	for {
		clearScreen()
		s, err := loadState()
		if err != nil {
			errf("%v", err)
			pause()
			return
		}
		title("WARP 分流", 54)
		printf("  %s说明：让指定网站或全部出口流量改走 Cloudflare IP。%s\n\n", cD, cNC)
		hr(54)
		ep := cD + "（" + s.Warp.EndpointText() + "）" + cNC
		switch {
		case s.Warp.Ready() && s.Warp.Global:
			kv("当前状态", cG+"● 全部出口流量走 WARP"+cNC+" "+ep)
			printf("            %s所有直连出口已走 WARP，无需单独添加；选下方网站将切回按网站分流。%s\n", cD, cNC)
		case s.Warp.Ready():
			kv("当前状态", cG+"● 已就绪"+cNC+" "+ep)
		default:
			kv("当前状态", cD+"○ 未开启（选择下方任意项将自动配置）"+cNC)
		}
		printf("\n")
		ruleOverview(s)
		hr(54)
		printf("\n")
		for i, p := range rulePresets {
			menuItem(strconv.Itoa(i+1), cC, p.Name)
		}
		menuItem("7", cC, "自定义网站规则")
		warpRules := len(s.Rules) - relayRuleCount(s)
		if warpRules > 0 {
			menuItem("8", cR, "删除分流规则")
		}
		if s.Warp.Global {
			menuItem("9", cY, "关闭全部流量走 WARP")
		} else {
			menuItem("9", cG, "全部出口流量走 WARP")
		}
		printf("  %se. 高级设置%s\n", cD, cNC)
		menuBack("返回")
		printf("\n  %s提示：1-6 支持多选（如 1+3）%s\n", cD, cNC)
		v := strings.ToLower(prompt("请选择操作（回车返回）: "))
		switch v {
		case "", "0", "q":
			return
		case "7":
			addCustomRule(true)
			continue
		case "8":
			if warpRules > 0 {
				deleteWarpRules()
			} else {
				flashWarn("无效输入")
			}
			continue
		case "9":
			toggleWarpGlobal(s)
			continue
		case "e":
			warpAdvanced()
			continue
		}
		idxs, bad := parseIndexes(v, 6)
		if bad != "" || len(idxs) == 0 {
			flashWarn("只能使用 1-6，并用 + 连接。")
			continue
		}
		var files []string
		for _, i := range idxs {
			files = append(files, rulePresets[i-1].File)
		}
		printf("\n")
		if !ensureRules(files) {
			pause()
			continue
		}
		addWarpRules(s, files)
	}
}

// addWarpRules 所选网站走 WARP；开着全局时自动切回按网站分流
func addWarpRules(s *State, files []string) {
	if !confirmTakeover(s, files, true) {
		return
	}
	if !ensureWarp(s) {
		pause()
		return
	}
	wasGlobal := s.Warp.Global
	err := spin("正在应用 WARP 分流...", func() error {
		_, err := commitState(func(s *State) error {
			s.Warp.Global = false
			setRules(s, files, "")
			return nil
		})
		return err
	})
	if err != nil {
		commitFailed(err)
		return
	}
	if wasGlobal {
		flashOK("原为全部流量走 WARP，已切回按网站分流并应用所选规则。")
		return
	}
	flashOK("WARP 分流规则已应用：%s", ruleFilesText(files))
}

func toggleWarpGlobal(s *State) {
	on := !s.Warp.Global
	if on && !ensureWarp(s) {
		pause()
		return
	}
	label := "正在开启全部流量走 WARP..."
	if !on {
		label = "正在关闭全部流量走 WARP..."
	}
	var after *State
	err := spin(label, func() error {
		var err error
		after, err = commitState(func(s *State) error { s.Warp.Global = on; return nil })
		return err
	})
	if err != nil {
		commitFailed(err)
		return
	}
	switch {
	case on:
		flashOK("已开启全部出口流量走 WARP（已有中转规则仍优先生效）。")
	case len(after.Rules)-relayRuleCount(after) > 0:
		flashOK("已关闭全部流量走 WARP，恢复按网站分流。")
	default:
		flashOK("已关闭全部流量走 WARP，恢复直连。")
	}
}

func deleteWarpRules() {
	clearScreen()
	s, err := loadState()
	if err != nil {
		errf("%v", err)
		pause()
		return
	}
	title("删除分流规则", 50)
	var files []string
	for _, r := range s.Rules {
		if r.Landing == "" {
			files = append(files, r.File)
			printf("  %s%d.%s %s%s%s\n", cC, len(files), cNC, cTxt, ruleDisplay(r.File), cNC)
		}
	}
	printf("\n")
	v := prompt("请输入要删除的编号（多个用 + 连接，回车返回）: ")
	if v == "" {
		return
	}
	idxs, bad := parseIndexes(v, len(files))
	if bad != "" || len(idxs) == 0 {
		flashWarn("无效输入：%s", bad)
		return
	}
	drop := map[string]bool{}
	for _, i := range idxs {
		drop[files[i-1]] = true
	}
	err = spin("正在删除分流规则并应用配置...", func() error {
		_, err := commitState(func(s *State) error {
			rules := s.Rules[:0]
			for _, r := range s.Rules {
				if r.Landing == "" && drop[r.File] {
					continue
				}
				rules = append(rules, r)
			}
			s.Rules = rules
			return nil
		})
		return err
	})
	if err != nil {
		commitFailed(err)
		return
	}
	flashOK("已删除指定 WARP 分流。")
}

func warpAdvanced() {
	clearScreen()
	s, err := loadState()
	if err != nil {
		errf("%v", err)
		pause()
		return
	}
	title("WARP 高级设置", 50)
	printf("  %s说明：若默认连接不稳定，可更换 Cloudflare 优选地址或重新注册免费凭证。%s\n\n", cD, cNC)
	menuItem("1", cC, "修改 WARP 连接地址（优选 IP:端口）")
	menuItem("2", cC, "重新注册免费 WARP 凭证")
	menuBack("返回")
	printf("\n")
	switch prompt("请选择（回车返回）: ") {
	case "1":
		if !s.Warp.Ready() {
			flashWarn("请先启用 WARP（选择任意网站或全部流量走 WARP）。")
			return
		}
		var ep string
		for {
			v := prompt("请输入新的连接地址（格式 host:port，如 162.159.192.1:2408，回车取消）: ")
			if v == "" {
				return
			}
			host, port, err := net.SplitHostPort(v)
			if n, e := strconv.Atoi(port); err == nil && host != "" && e == nil && n >= 1 && n <= 65535 {
				ep = net.JoinHostPort(host, port)
				break
			}
			warn("格式无效，应为 host:port。")
		}
		if err := spin("正在应用 WARP 连接地址...", func() error {
			_, err := commitState(func(s *State) error { s.Warp.Endpoint = ep; return nil })
			return err
		}); err != nil {
			commitFailed(err)
			return
		}
		flashOK("WARP 连接地址已更新为 %s。", ep)
	case "2":
		s.Warp = Warp{Endpoint: s.Warp.Endpoint, Global: s.Warp.Global}
		var w Warp
		err := spin("正在向 Cloudflare 注册免费 WARP 凭证...", func() error {
			var err error
			w, err = registerWarp()
			return err
		})
		if err != nil {
			errf("注册 WARP 失败：可能是当前机器无法连接 api.cloudflareclient.com 或请求被限频，请稍后重试。")
			techDetail("%v", err)
			pause()
			return
		}
		if err := spin("正在应用新的 WARP 凭证...", func() error {
			_, err := commitState(func(st *State) error {
				w.Endpoint, w.Global = st.Warp.Endpoint, st.Warp.Global
				st.Warp = w
				return nil
			})
			return err
		}); err != nil {
			commitFailed(err)
			return
		}
		flashOK("已重新注册 WARP 凭证。")
	}
}
