package main

// 中转管理：全部流量转发至落地机（本机作为中转机）、部分流量转发至落地机（按网站）、删除中转规则；
// 以及和 WARP 分流共用的规则总览、互斥确认。

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ruleOverview 直连节点分流总览：中转管理和 WARP 分流顶部共用，两边一字不差
func ruleOverview(s *State) {
	global := s.Warp.Ready() && s.Warp.Global
	if len(s.Rules) == 0 && !global {
		printf("  %s直连节点分流：%s暂无规则\n", cD, cNC)
		return
	}
	if len(s.Nodes) == 0 {
		printf("  %s当前没有节点，以下规则暂不生效%s\n", cD, cNC)
	}
	rules := append([]SplitRule(nil), s.Rules...)
	sort.SliceStable(rules, func(i, j int) bool {
		a, b := rulePresetIndex(rules[i].File), rulePresetIndex(rules[j].File)
		if a != b {
			return a < b
		}
		return rules[i].File < rules[j].File
	})
	if global {
		printf("  %s直连节点分流：%s%s全部出口流量走 WARP%s\n", cD, cNC, cC, cNC)
	} else {
		printf("  %s直连节点分流：（共 %d 条）%s\n", cD, len(rules), cNC)
	}
	for _, r := range rules {
		dest := cC + "WARP" + cNC
		switch {
		case r.Landing != "":
			dest = cB + "落地机 " + r.Landing + cNC
		case global:
			// 全局期间网站规则保留，关闭全局后恢复按网站分流
			dest = cD + "WARP（已暂停，关闭全局后恢复）" + cNC
		}
		printf("    %s → %s\n", pad(cTxt+ruleDisplay(r.File)+cNC, 16), dest)
	}
}

// confirmTakeover 同一网站只能走一边：已在另一边的规则，确认后才切换过来
func confirmTakeover(s *State, files []string, toWarp bool) bool {
	var hits []string
	for _, f := range files {
		r := s.Rule(f)
		if r == nil || (r.Landing == "") == toWarp {
			continue
		}
		if toWarp {
			hits = append(hits, fmt.Sprintf("  - %s → 落地机 %s", ruleDisplay(f), r.Landing))
		} else {
			hits = append(hits, "  - "+ruleDisplay(f))
		}
	}
	if len(hits) == 0 {
		return true
	}
	if toWarp {
		warn("以下规则当前正在走部分流量中转：")
	} else {
		warn("以下规则当前正在走 WARP 分流：")
	}
	for _, h := range hits {
		printf("  %s\n", h)
	}
	if toWarp {
		return confirmYN("是否切换为 WARP 分流？[y/N]: ")
	}
	return confirmYN("是否切换为部分流量中转？[y/N]: ")
}

// askLanding 填落地标识、粘贴对接串。落地标识相同就是同一台落地机，新对接串会更新它的信息。
func askLanding() (Landing, bool) {
	var label string
	for {
		label = prompt("落地标识（回车返回，如 香港 或 sg）: ")
		if label == "" {
			return Landing{}, false
		}
		if validLandingLabel(label) {
			break
		}
		warn("落地标识不能包含空格、@ / : 引号或 -to-。")
	}
	for {
		v := prompt("请粘贴落地机对接串（回车返回）: ")
		if v == "" {
			return Landing{}, false
		}
		if l, ok := parsePairing(v); ok {
			l.Label = label
			user := l.User
			if user == "" {
				user = "无"
			}
			param("解析成功", fmt.Sprintf("IP=%s，端口=%d，用户=%s", l.Server, l.Port, user))
			return l, true
		}
		warn("对接串格式不对，示例：socks5://账号:密码@1.2.3.4:1080")
	}
}

func relayMenu() {
	for {
		clearScreen()
		s, err := loadState()
		if err != nil {
			errf("%v", err)
			pause()
			return
		}
		title("中转管理", 54)
		printf("  %s说明：先在落地机安装 SOCKS5 并复制对接串，再到这里粘贴即可对接。%s\n\n", cD, cNC)
		hr(54)
		if len(s.Relays) == 0 {
			printf("  %s全部流量中转：%s暂无规则\n", cD, cNC)
		} else {
			printf("  %s全部流量中转：%s\n", cD, cNC)
			// 节点名、箭头、落地机、IP 各列对齐
			w1, w2 := 0, 0
			for _, r := range s.Relays {
				w1 = max(w1, displayWidth(r.ID))
				w2 = max(w2, displayWidth("落地机 "+r.Landing))
			}
			for _, r := range s.Relays {
				addr := ""
				if l := s.Landing(r.Landing); l != nil {
					addr = cD + "（" + landingAddr(l) + "）" + cNC
				}
				printf("    %s → %s%s\n", pad(cTxt+r.ID+cNC, w1+2), pad(cB+"落地机 "+r.Landing+cNC, w2+2), addr)
			}
		}
		ruleOverview(s)
		hr(54)
		printf("\n  %s全部流量转发至落地机%s\n", cB, cNC)
		printf("    %s1.%s %s本机作为中转机%s\n", cC, cNC, cTxt, cNC)
		printf("\n  %s部分流量转发至落地机%s\n", cB, cNC)
		for i, p := range rulePresets {
			printf("    %s%d.%s %s%s%s\n", cC, i+2, cNC, cTxt, p.Name, cNC)
		}
		printf("    %s8.%s %s自定义网站规则%s\n", cC, cNC, cTxt, cNC)
		hasRelay := len(s.Relays) > 0 || relayRuleCount(s) > 0
		if hasRelay {
			printf("    %s9.%s %s删除中转规则%s\n", cR, cNC, cTxt, cNC)
		}
		printf("    %s0. 返回%s\n\n", cD, cNC)
		printf("  %s提示：2-7 支持多选（如 2+4+7）%s\n", cD, cNC)
		v := prompt("请选择操作（回车返回）: ")
		switch v {
		case "", "0", "q", "Q":
			return
		case "1":
			addFullRelay()
			continue
		case "8":
			addCustomRule(false)
			continue
		case "9":
			if hasRelay {
				deleteRelayRules()
			} else {
				flashWarn("无效输入")
			}
			continue
		}
		idxs, bad := parseIndexes(v, 7)
		if bad != "" || len(idxs) == 0 {
			flashWarn("无效输入：%s", v)
			continue
		}
		var files []string
		for _, i := range idxs {
			if i < 2 {
				flashWarn("只能使用 2-7，并用 + 连接。")
				files = nil
				break
			}
			files = append(files, rulePresets[i-2].File)
		}
		if len(files) > 0 {
			addRelayRules(s, files)
		}
	}
}

func relayRuleCount(s *State) int {
	n := 0
	for _, r := range s.Rules {
		if r.Landing != "" {
			n++
		}
	}
	return n
}

// addFullRelay 本机作为中转机：选一个节点 + 一台落地机，生成中转节点
func addFullRelay() {
	clearScreen()
	s, err := loadState()
	if err != nil {
		errf("%v", err)
		pause()
		return
	}
	title("本机作为中转机", 48)
	nodes := s.Nodes
	if len(nodes) == 0 {
		errf("当前没有节点，请先在「节点管理」里安装节点。")
		pause()
		return
	}
	printf("  %s说明：选择用户连接本机所用的节点，该节点的流量将全部转发至落地机。%s\n\n", cD, cNC)
	for i, n := range nodes {
		printf("  %s%d.%s %s%s%s\n", cC, i+1, cNC, cTxt, n.ID, cNC)
	}
	printf("\n")
	v := prompt("请选择节点编号（回车返回）: ")
	if v == "" {
		return
	}
	idx, err := strconv.Atoi(v)
	if err != nil || idx < 1 || idx > len(nodes) {
		flashWarn("无效输入：%s", v)
		return
	}
	n := nodes[idx-1]
	printf("\n")
	l, ok := askLanding()
	if !ok {
		return
	}
	id := n.ID + "-to-" + l.Label
	printf("\n")
	err = spin("正在应用中转配置...", func() error {
		_, err := commitState(func(s *State) error {
			if s.Node(n.ID) == nil {
				return fmt.Errorf("节点 %s 已不存在", n.ID)
			}
			upsertLanding(s, l)
			if s.Relay(id) == nil {
				s.Relays = append(s.Relays, Relay{ID: id, Node: n.ID, Landing: l.Label})
			}
			return nil
		})
		return err
	})
	if err != nil {
		commitFailed(err)
		return
	}
	okf("全部流量中转已添加：%s（落地 SOCKS：%s）", id, landingAddr(&l))
	say("「全部节点」的用户已自动拥有该中转节点，其他用户需在「用户管理 → 分配节点」中分配。")
	pause()
}

// addRelayRules 部分流量中转：所选网站走落地机
func addRelayRules(s *State, files []string) {
	printf("\n")
	if !confirmTakeover(s, files, false) {
		return
	}
	printf("  %s说明：所选网站的流量将转发至落地机，请填写落地标识并粘贴对接串。%s\n\n", cD, cNC)
	l, ok := askLanding()
	if !ok {
		return
	}
	if !ensureRules(files) {
		pause()
		return
	}
	err := spin("正在应用中转规则...", func() error {
		_, err := commitState(func(s *State) error {
			upsertLanding(s, l)
			setRules(s, files, l.Label)
			return nil
		})
		return err
	})
	if err != nil {
		commitFailed(err)
		return
	}
	flashOK("部分流量中转规则已应用。")
}

// setRules 设置名单去向（landing 为空表示 WARP）；同一名单只保留一个去向
func setRules(s *State, files []string, landing string) {
	for _, f := range files {
		if r := s.Rule(f); r != nil {
			r.Landing = landing
		} else {
			s.Rules = append(s.Rules, SplitRule{File: f, Landing: landing})
		}
	}
}

// addCustomRule 自定义网站规则（中转和 WARP 共用）
func addCustomRule(toWarp bool) {
	clearScreen()
	s, err := loadState()
	if err != nil {
		errf("%v", err)
		pause()
		return
	}
	title("自定义网站规则", 50)
	if toWarp {
		printf("  %s说明：填入 SagerNet 规则名（如 openai），该网站流量将走 WARP。%s\n\n", cD, cNC)
	} else {
		printf("  %s说明：填入 SagerNet 规则名（如 openai），该网站流量将转发至所选落地机。%s\n\n", cD, cNC)
	}
	var file string
	for {
		v := prompt("请输入规则名（回车返回）: ")
		if v == "" {
			return
		}
		if file, err = normalizeRuleName(v); err == nil {
			break
		}
		warn("%v", err)
	}
	if !ensureRules([]string{file}) {
		pause()
		return
	}
	if toWarp {
		addWarpRules(s, []string{file})
		return
	}
	if !confirmTakeover(s, []string{file}, false) {
		return
	}
	l, ok := askLanding()
	if !ok {
		return
	}
	err = spin("正在应用中转规则...", func() error {
		_, err := commitState(func(s *State) error {
			upsertLanding(s, l)
			setRules(s, []string{file}, l.Label)
			return nil
		})
		return err
	})
	if err != nil {
		commitFailed(err)
		return
	}
	flashOK("自定义部分流量中转已添加：%s", ruleDisplay(file))
}

func deleteRelayRules() {
	clearScreen()
	s, err := loadState()
	if err != nil {
		errf("%v", err)
		pause()
		return
	}
	title("删除中转规则", 50)
	type item struct {
		relay string
		file  string
	}
	var items []item
	for _, r := range s.Relays {
		items = append(items, item{relay: r.ID})
		printf("  %s%d.%s %s%s%s %s（全部流量 → 落地机 %s）%s\n", cC, len(items), cNC, cTxt, r.ID, cNC, cD, r.Landing, cNC)
	}
	for _, r := range s.Rules {
		if r.Landing == "" {
			continue
		}
		items = append(items, item{file: r.File})
		printf("  %s%d.%s %s%s%s %s→ 落地机 %s%s\n", cC, len(items), cNC, cTxt, ruleDisplay(r.File), cNC, cD, r.Landing, cNC)
	}
	printf("\n")
	v := prompt("请输入要删除的编号（多个用 + 连接，回车返回）: ")
	if v == "" {
		return
	}
	idxs, bad := parseIndexes(v, len(items))
	if bad != "" || len(idxs) == 0 {
		flashWarn("无效输入：%s", bad)
		return
	}
	drop := map[string]bool{}
	for _, i := range idxs {
		drop[items[i-1].relay+"|"+items[i-1].file] = true
	}
	err = spin("正在删除中转规则并应用配置...", func() error {
		_, err := commitState(func(s *State) error {
			relays := s.Relays[:0]
			var gone []string
			for _, r := range s.Relays {
				if drop[r.ID+"|"] {
					gone = append(gone, r.ID)
					continue
				}
				relays = append(relays, r)
			}
			s.Relays = relays
			removeNodeFromUsers(s, gone)
			rules := s.Rules[:0]
			for _, r := range s.Rules {
				if r.Landing != "" && drop["|"+r.File] {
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
	flashOK("中转规则已删除。")
}

// ruleFilesText 名单列表的显示文本
func ruleFilesText(files []string) string {
	var names []string
	for _, f := range files {
		names = append(names, ruleDisplay(f))
	}
	return strings.Join(names, "、")
}
