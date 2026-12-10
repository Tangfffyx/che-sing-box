package main

// Telegram Bot 菜单：设为主控机 / 接入主控机、生成用户查流量链接、测试消息、停用与卸载

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// tgStatusText 首页 TG 一行
func tgStatusText(s *State) string {
	switch {
	case s.TG.Role == "":
		return cD + "○ 未启用" + cNC
	case !s.TG.Enabled:
		return cD + "○ 已停用" + cNC
	}
	return cG + "● " + s.TG.RoleText() + cNC + cD + " · " + s.TG.MachineName + cNC
}

// tgPlainStatus 诊断里的 TG 状态
func tgPlainStatus(s *State) string {
	switch {
	case s.TG.Role == "":
		return "未启用"
	case !s.TG.Enabled:
		return "已停用"
	}
	return s.TG.RoleText()
}

func restartChe(label string) error {
	return spin(label, func() error { return svcDo("restart", svcChe) })
}

func tgMenu() {
	for {
		clearScreen()
		s, err := loadState()
		if err != nil || !svcInstalled(svcChe) {
			title("Telegram Bot", 54)
			errf("请先在「安装与卸载」中安装 sing-box。")
			pause()
			return
		}
		title("Telegram Bot", 54)
		if s.TG.Role == "" {
			printf("  %s说明：用 Telegram 机器人查看多台机器的流量，并远程管理用户。%s\n", cD, cNC)
			printf("  %s1. 在 Telegram 找 @BotFather 发送 /newbot，创建机器人并拿到 Bot Token%s\n", cD, cNC)
			printf("  %s2. 找 @userinfobot 拿到你的 TG ID（一串数字）%s\n", cD, cNC)
			printf("  %s3. 打开你的机器人点「开始」，再在一台机器上选「把本机设为主控机」%s\n", cD, cNC)
			printf("  %s4. 其他机器选「把本机接入主控机」，粘贴主控机给出的接入串%s\n\n", cD, cNC)
			menuItem("1", cC, "把本机设为主控机")
			menuItem("2", cC, "把本机接入主控机")
			menuBack("返回")
			printf("\n")
			switch prompt("请选择操作（回车返回）: ") {
			case "1":
				setupCenter(s)
			case "2":
				setupAgent(s)
			case "", "0", "q", "Q":
				return
			default:
				flashWarn("无效输入")
			}
			continue
		}

		cfg := s.TG
		state := cG + "● 运行中" + cNC
		if !cfg.Enabled {
			state = cD + "○ 已停用" + cNC
		}
		kv("当前角色", cfg.RoleText()+"  "+state)
		kv("本机名称", cfg.MachineName)
		if cfg.Role == "center" {
			kv("机器人", "@"+cfg.BotName)
			kv("管理员", strconv.FormatInt(cfg.AdminID, 10))
			if ip := s.Server.PublicIP; ip != "" {
				kv("接入串", cC+joinString(cfg.Secret, ip, cfg.Port)+cNC)
				printf("  %s其他机器选「把本机接入主控机」粘贴接入串即可。%s\n", cD, cNC)
			}
		} else {
			kv("主控机", cfg.Center)
		}
		printf("\n")
		first := "修改主控机设置"
		if cfg.Role == "agent" {
			first = "修改接入设置"
		}
		if !cfg.Enabled {
			first = "启动" + cfg.RoleText()
		}
		menuItem("1", cC, first)
		if cfg.Enabled {
			menuItem("2", cC, "生成用户查流量链接")
			menuItem("3", cC, "给管理员发测试消息")
		}
		menuItem("4", cR, "卸载 TG Bot")
		menuBack("返回")
		printf("\n")
		switch v := prompt("请选择操作（回车返回）: "); {
		case v == "1" && !cfg.Enabled:
			if err := updateState(func(s *State) error { s.TG.Enabled = true; return nil }); err != nil {
				commitFailed(err)
				continue
			}
			if err := restartChe("正在启动" + cfg.RoleText() + "..."); err != nil {
				commitFailed(err)
				continue
			}
			flashOK("%s已启动。", cfg.RoleText())
		case v == "1" && cfg.Role == "center":
			setupCenter(s)
		case v == "1":
			setupAgent(s)
		case v == "2" && cfg.Enabled:
			bindLinkPage(s)
		case v == "3" && cfg.Enabled:
			if err := spin("正在发送测试消息...", func() error {
				return tgCall(&cfg, "/api/test", map[string]string{"name": cfg.MachineName}, nil, 20*time.Second)
			}); err != nil {
				flashWarn("发送失败：%v", err)
			} else {
				flashOK("测试消息已发送，请在 Telegram 查看。")
			}
		case v == "4":
			uninstallTG(cfg)
		case v == "" || v == "0" || v == "q" || v == "Q":
			return
		default:
			flashWarn("无效输入")
		}
	}
}

// askKeep 有当前值时回车保持，没有时回车返回（ok=false）
func askKeep(label, cur, example string) (string, bool) {
	msg := label + "（回车返回）: "
	if cur != "" {
		msg = label + "（回车保持当前值）: "
	} else if example != "" {
		msg = label + "（" + example + "，回车返回）: "
	}
	v := prompt(msg)
	if v == "" {
		return cur, cur != ""
	}
	return v, true
}

func askMachineName(cur string) (string, bool) {
	for {
		v, ok := askKeep("本机名称（支持中文）", cur, "如 香港CN2")
		if !ok {
			return "", false
		}
		if displayWidth(v) <= 24 && !strings.ContainsAny(v, "<>&\"") {
			return v, true
		}
		warn("名称最长 12 个汉字，不能包含 < > & 引号。")
	}
}

func setupCenter(s *State) {
	clearScreen()
	title("把本机设为主控机", 54)
	printf("  %s说明：主控机运行机器人，其他机器接入它后统一管理。%s\n", cD, cNC)
	printf("  %s请先打开你的机器人点「开始」，否则机器人无法给你发消息。%s\n\n", cD, cNC)
	cur := s.TG
	if cur.Role != "center" {
		cur = TGConfig{}
	}
	token, ok := askKeep("Bot Token", cur.Token, "")
	if !ok {
		return
	}
	var admin int64
	for {
		curID := ""
		if cur.AdminID != 0 {
			curID = strconv.FormatInt(cur.AdminID, 10)
		}
		v, ok := askKeep("管理员 TG ID", curID, "")
		if !ok {
			return
		}
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			admin = n
			break
		}
		warn("管理员 TG ID 是一串数字。")
	}
	port := cur.Port
	for {
		def := port
		if def == 0 {
			def = tgDefaultPort
		}
		v := prompt(fmt.Sprintf("主控监听端口（回车默认 %d）: ", def))
		n := def
		if v != "" {
			var err error
			if n, err = strconv.Atoi(v); err != nil || n < 1 || n > 65535 {
				warn("端口无效。")
				continue
			}
		}
		if n != cur.Port {
			if owner := portOwner(n, "tcp"); owner != "" {
				warn("端口 %d 已被 %s 占用", n, owner)
				continue
			}
		}
		port = n
		break
	}
	name, ok := askMachineName(cur.MachineName)
	if !ok {
		return
	}
	printf("\n")
	var bot string
	if err := spin("正在校验 Bot Token...", func() error {
		var err error
		bot, err = tgGetMe(token)
		return err
	}); err != nil {
		errf("Bot Token 无效，或本机连不上 Telegram，请检查后重试。")
		techDetail("%v", err)
		pause()
		return
	}
	ip := publicIP()
	if ip == "" {
		errf("取不到公网 IP，无法生成接入串，请稍后重试。")
		pause()
		return
	}
	wasCenter := s.TG.Role == "center"
	if err := updateState(func(st *State) error {
		old := st.TG
		t := TGConfig{Role: "center", Enabled: true, Token: token, BotName: bot, AdminID: admin, Port: port,
			Secret: old.Secret, MachineID: old.MachineID, MachineName: name}
		if old.Role != "center" || t.Secret == "" {
			t.Secret = randHex(16) // 原来接的是别人的主控机：换一把自己的接入密钥
		}
		if t.MachineID == "" {
			t.MachineID = randHex(4)
		}
		st.TG = t
		return nil
	}); err != nil {
		commitFailed(err)
		return
	}
	if !wasCenter {
		os.Remove(pathTG())
	}
	if err := restartChe("正在启动主控机..."); err != nil {
		commitFailed(err)
		return
	}
	s, _ = loadState()
	okf("主控机已就绪。")
	param("机器人", "@"+bot)
	param("接入串", joinString(s.TG.Secret, ip, port))
	printf("  %s其他机器选「把本机接入主控机」粘贴接入串即可；请在云服务商防火墙放行 TCP %d 端口。%s\n", cD, port, cNC)
	printf("  %s在 Telegram 打开机器人，发送 /start 即可查看。%s\n", cD, cNC)
	pause()
}

func setupAgent(s *State) {
	clearScreen()
	title("把本机接入主控机", 54)
	printf("  %s说明：粘贴主控机 che 里显示的接入串（che:// 开头），本机即接入统一管理。%s\n\n", cD, cNC)
	cur := s.TG
	if cur.Role != "agent" {
		cur = TGConfig{}
	}
	secret, addr := cur.Secret, cur.Center
	for {
		msg := "接入串（回车返回）: "
		if addr != "" {
			msg = "接入串（回车保持当前值）: "
		}
		v := prompt(msg)
		if v == "" {
			if addr == "" {
				return
			}
			break
		}
		var err error
		if secret, addr, err = parseJoinString(v); err == nil {
			break
		}
		warn("%v", err)
		secret, addr = cur.Secret, cur.Center
	}
	name, ok := askMachineName(cur.MachineName)
	if !ok {
		return
	}
	printf("\n")
	wasCenter := s.TG.Role == "center"
	if err := updateState(func(st *State) error {
		id := st.TG.MachineID
		if id == "" {
			id = randHex(4)
		}
		st.TG = TGConfig{Role: "agent", Enabled: true, Center: addr, Secret: secret, MachineID: id, MachineName: name}
		return nil
	}); err != nil {
		commitFailed(err)
		return
	}
	if err := restartChe("正在启动被控机..."); err != nil {
		commitFailed(err)
		return
	}
	if wasCenter {
		os.Remove(pathTG())
	}
	okf("已接入主控机 %s。", addr)
	printf("  %s连上后，机器人会通知管理员「新机器已接入：%s」。%s\n", cD, name, cNC)
	pause()
}

func bindLinkPage(s *State) {
	clearScreen()
	title("生成用户查流量链接", 54)
	printf("  %s说明：链接 10 分钟内有效、只能用一次。对方点开或把链接发给机器人即可绑定，只能看到自己的流量和到期日。%s\n\n", cD, cNC)
	var users []*User
	for i := range s.Users {
		if s.Users[i].Name != adminName {
			users = append(users, &s.Users[i])
		}
	}
	if len(users) == 0 {
		warn("当前没有可绑定的用户，请先在「用户管理」中新增用户。")
		pause()
		return
	}
	for i, u := range users {
		printf("  %s%d.%s %s%s%s\n", cC, i+1, cNC, cTxt, u.Name, cNC)
	}
	menuBack("返回")
	printf("\n")
	v := prompt("请选择用户（回车返回）: ")
	n, err := strconv.Atoi(v)
	if v == "" || v == "0" {
		return
	}
	if err != nil || n < 1 || n > len(users) {
		flashWarn("无效输入：%s", v)
		return
	}
	u := users[n-1]
	var r struct {
		Link string `json:"link"`
	}
	cfg := s.TG
	printf("\n")
	if err := spin("正在生成链接...", func() error {
		return tgCall(&cfg, "/api/bindlink", TGBindToken{Machine: cfg.MachineID, User: u.Name, UID: u.UID}, &r, 15*time.Second)
	}); err != nil {
		errf("链接生成失败：%v", err)
		pause()
		return
	}
	okf("查流量链接已生成（10 分钟内有效）：")
	param("用户", u.Name)
	param("链接", r.Link)
	pause()
}

func uninstallTG(cfg TGConfig) {
	clearScreen()
	title("卸载 TG Bot", 50)
	if cfg.Enabled {
		menuItem("1", cC, "仅停用（保留配置与绑定）")
	}
	menuItem("2", cR, "彻底卸载")
	menuBack("返回")
	printf("\n")
	switch prompt("请选择操作（回车返回）: ") {
	case "1":
		if !cfg.Enabled {
			flashWarn("无效输入")
			return
		}
		if err := updateState(func(s *State) error { s.TG.Enabled = false; return nil }); err != nil {
			commitFailed(err)
			return
		}
		if err := restartChe("正在停用 TG Bot..."); err != nil {
			commitFailed(err)
			return
		}
		flashOK("TG Bot 已停用，配置与绑定已保留。")
	case "2":
		warn("彻底卸载将删除 TG Bot 的全部设置和绑定。")
		if !confirmYN("确认彻底卸载？[y/N]: ") {
			return
		}
		if err := updateState(func(s *State) error { s.TG = TGConfig{}; return nil }); err != nil {
			commitFailed(err)
			return
		}
		if err := restartChe("正在卸载 TG Bot..."); err != nil {
			commitFailed(err)
			return
		}
		os.Remove(pathTG())
		flashOK("TG Bot 已彻底卸载。")
	}
}
