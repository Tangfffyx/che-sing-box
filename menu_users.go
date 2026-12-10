package main

// 用户管理：用户列表、新增用户、管理用户（8 个操作）、删除用户

import (
	"fmt"
	"strconv"
	"strings"
)

// userRows 用户表格的行；numbered 时第一列为编号
func userTable(users []*User, numbered bool) {
	day := today()
	headers := []string{"用户名", "状态", "已用 / 流量上限", "到期日"}
	if numbered {
		headers = append([]string{""}, headers...)
	}
	var rows [][]string
	for i, u := range users {
		r := []string{cW + u.Name + cNC, u.Status(day).Colored(), trafficText(u), expireText(u.ExpireAt)}
		if numbered {
			r = append([]string{cC + strconv.Itoa(i+1) + "." + cNC}, r...)
		}
		rows = append(rows, r)
	}
	table(headers, rows, 56)
}

func allUsers(s *State) []*User {
	var res []*User
	for i := range s.Users {
		res = append(res, &s.Users[i])
	}
	return res
}

// freshState 结算一次流量后读清单，让页面上的数字是最新的
func freshState() (*State, error) {
	settleTraffic()
	return loadState()
}

func stoppedCount(s *State) int {
	day, n := today(), 0
	for i := range s.Users {
		if s.Users[i].Status(day) != stNormal {
			n++
		}
	}
	return n
}

func userMenu() {
	for {
		clearScreen()
		s, err := freshState()
		if err != nil {
			errf("%v", err)
			pause()
			return
		}
		title("用户管理", 56)
		userTable(allUsers(s), false)
		printf("\n")
		menuItem("1", cC, "新增用户")
		menuItem("2", cC, "管理用户")
		menuItem("3", cR, "删除用户")
		menuBack("返回")
		printf("\n")
		switch prompt("请选择操作（回车返回）: ") {
		case "1":
			addUserMenu()
		case "2":
			pickUserMenu()
		case "3":
			deleteUsersMenu()
		case "", "0", "q", "Q":
			return
		default:
			flashWarn("无效输入")
		}
	}
}

// commitUser 在锁内修改某个用户并应用配置（带等待提示）；用户已不存在时报错
func commitUser(label, name string, fn func(s *State, u *User) error) error {
	return spin(label, func() error {
		_, err := commitState(func(s *State) error {
			u := s.User(name)
			if u == nil {
				return fmt.Errorf("用户 %s 已不存在", name)
			}
			return fn(s, u)
		})
		return err
	})
}

func commitFailed(err error) {
	errf("保存失败，本次修改未生效。")
	techDetail("%v", err)
	pause()
}

// ---------- 新增用户 ----------

func addUserMenu() {
	clearScreen()
	s, err := loadState()
	if err != nil {
		errf("%v", err)
		pause()
		return
	}
	title("新增用户", 56)
	userTable(allUsers(s), false)
	printf("\n")

	var name string
askName:
	for {
		name = prompt("请输入用户名（回车返回）: ")
		switch {
		case name == "":
			return
		case !validUserName(name):
			warn("用户名仅允许字母、数字、点、下划线、短横线，最长 32 位。")
		case strings.EqualFold(name, adminName):
			warn("admin 为管理员，不能新增。")
		case s.User(name) != nil:
			warn("用户已存在：%s", name)
		default:
			break askName
		}
	}
	printf("  %s折算成单向流量填入：双向 800G 填 400，单向 500G 填 500%s\n", cY, cNC)
	var quotaGB int64
	for {
		v := prompt("请输入流量上限（GB，0 表示不限，回车返回）: ")
		if v == "" {
			return
		}
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			quotaGB = n
			break
		}
		warn("请输入整数，0 表示不限。")
	}
	printf("  %s0 不重置 · 1-29 指定日期 · 32 月底%s\n", cD, cNC)
	resetDay := askResetDay("请输入重置日: ", -1)
	expire, ok := askNewExpire()
	if !ok {
		return
	}
	u := newUser(name)
	u.QuotaGB, u.ResetDay, u.ExpireAt = quotaGB, resetDay, expire
	if len(s.Nodes) > 0 {
		printf("\n  %s分配节点%s\n", cB, cNC)
		if all, nodes, ok := selectNodes(s, nil, "请输入编号（多个用 + 连接，a 全部节点，回车跳过）: "); ok {
			u.AllNodes, u.Nodes = all, nodes
		}
	}
	printf("\n")
	err = spin("正在保存用户并应用配置...", func() error {
		_, err := commitState(func(s *State) error {
			if s.User(name) != nil {
				return fmt.Errorf("用户已存在：%s", name)
			}
			s.Users = append(s.Users, u)
			return nil
		})
		return err
	})
	if err != nil {
		commitFailed(err)
		return
	}
	okf("用户 %s 已添加。", name)
	if u.AllNodes || len(u.Nodes) > 0 {
		printf("\n")
		if confirmDefaultYes(fmt.Sprintf("是否立即导出用户 %s 的节点配置？[Y/n]: ", name)) {
			exportUser(name, true)
		}
		return
	}
	pause()
}

// askResetDay 读重置日；keep >= 0 时回车保持该值，否则必须输入
func askResetDay(msg string, keep int) int {
	for {
		v := prompt(msg)
		if v == "" && keep >= 0 {
			return keep
		}
		if n, err := strconv.Atoi(v); err == nil && (n == 0 || n == 32 || (n >= 1 && n <= 29)) {
			return n
		}
		warn("请输入 0、1-29 或 32。")
	}
}

// askNewExpire 新增用户时读到期日：0 永久，其余必须晚于今天；回车返回
func askNewExpire() (string, bool) {
	day := today()
	for {
		v := prompt("请输入到期日（格式：YYYY-MM-DD，输入 0 表示永久，回车返回）: ")
		switch v {
		case "":
			return "", false
		case "0":
			return "", true
		}
		d, ok := normalizeDate(v)
		if !ok {
			warn("日期不合法（示例：2026-12-05，输入 0 表示永久，回车返回），请重新输入。")
			continue
		}
		if d <= day {
			warn("到期日必须晚于今天（今天为 %s），输入 0 表示永久，请重新输入。", day)
			continue
		}
		return d, true
	}
}

// selectNodes 选择分配节点：a 全部节点、0 清除全部、数字多选；回车 ok=false
func selectNodes(s *State, cur *User, msg string) (all bool, nodes []string, ok bool) {
	mark := func(b bool) string {
		if b {
			return " " + cG + "●" + cNC
		}
		return ""
	}
	printf("  %sa.%s %s全部节点%s%s\n", cC, cNC, cTxt, cNC, mark(cur != nil && cur.AllNodes))
	ids := allNodeIDs(s)
	for i, id := range ids {
		on := cur != nil && !cur.AllNodes && cur.HasNode(id)
		printf("  %s%d.%s %s%s%s%s\n", cC, i+1, cNC, cTxt, id, cNC, mark(on))
	}
	if cur != nil {
		printf("  %s0.%s %s清除全部节点%s\n", cR, cNC, cTxt, cNC)
	}
	printf("\n")
	for {
		v := strings.ToLower(prompt(msg))
		switch {
		case v == "":
			return false, nil, false
		case v == "a":
			return true, nil, true
		case v == "0" && cur != nil:
			return false, nil, true
		}
		idxs, bad := parseIndexes(v, len(ids))
		if bad != "" || len(idxs) == 0 {
			warn("输入无效：%s", bad)
			continue
		}
		for _, i := range idxs {
			nodes = append(nodes, ids[i-1])
		}
		return false, nodes, true
	}
}

// ---------- 管理用户 ----------

func pickUserMenu() {
	clearScreen()
	s, err := loadState()
	if err != nil {
		errf("%v", err)
		pause()
		return
	}
	title("管理用户", 56)
	users := allUsers(s)
	userTable(users, true)
	printf("\n")
	v := prompt("请选择用户（回车返回）: ")
	if v == "" {
		return
	}
	idxs, bad := parseIndexes(v, len(users))
	if bad != "" || len(idxs) != 1 {
		flashWarn("无效输入：%s", v)
		return
	}
	manageUser(users[idxs[0]-1].Name)
}

// userCard 用户卡片：状态、流量上限、账期、流量明细、分配节点
func userCard(s *State, u *User, withNodes bool) {
	st := u.Status(today())
	lines := []string{
		pad(cD+"用户状态"+cNC, 10) + cW + u.Name + cNC + "  " + st.Colored(),
		pad(cD+"流量上限"+cNC, 10) + cW + trafficText(u) + cNC,
		pad(cD+"账期设置"+cNC, 10) + pad(cD+"重置日"+cNC+" "+cC+resetDayText(u.ResetDay)+cNC, 15) +
			cD + "到期日" + cNC + " " + cC + expireText(u.ExpireAt) + cNC,
		pad(cD+"流量明细"+cNC, 10) + pad(cD+"上传"+cNC+" "+cC+formatTraffic(u.Up)+cNC, 15) +
			pad(cD+"下载"+cNC+" "+cC+formatTraffic(u.Down)+cNC, 15) +
			pad(cD+"修正"+cNC+" "+cC+formatTraffic(u.Adjust)+cNC, 15) +
			cD + "合计" + cNC + " " + cW + formatTraffic(u.Used()) + cNC,
	}
	if withNodes {
		label := pad(cD+"分配节点"+cNC, 10)
		switch {
		case u.Name == adminName || u.AllNodes:
			lines = append(lines, label+cTxt+"全部节点"+cNC)
		default:
			var ids []string
			for _, id := range allNodeIDs(s) {
				if u.HasNode(id) {
					ids = append(ids, id)
				}
			}
			if len(ids) == 0 {
				lines = append(lines, label+cD+"无"+cNC)
			}
			for i, id := range ids {
				if i == 0 {
					lines = append(lines, label+cTxt+id+cNC)
				} else {
					lines = append(lines, strings.Repeat(" ", 10)+cTxt+id+cNC)
				}
			}
		}
	}
	w := 56
	for _, l := range lines {
		if dw := displayWidth(l); dw > w {
			w = dw
		}
	}
	hr(w)
	for _, l := range lines {
		printf("  %s\n", l)
	}
	hr(w)
}

func manageUser(name string) {
	for {
		clearScreen()
		s, err := freshState()
		if err != nil {
			errf("%v", err)
			pause()
			return
		}
		u := s.User(name)
		if u == nil {
			flashWarn("用户 %s 已不存在。", name)
			return
		}
		isAdmin := name == adminName
		st := u.Status(today())
		title("管理用户", 56)
		userCard(s, u, true)
		printf("\n")
		toggle := "停用用户"
		if st != stNormal {
			toggle = "启用用户"
		}
		menuItem("1", cC, toggle)
		if !isAdmin {
			menuItem("2", cC, "分配节点")
		}
		menuItem("3", cC, "套餐设置")
		menuItem("4", cC, "清零流量")
		menuItem("5", cC, "修正流量")
		menuItem("6", cC, "一键续期")
		menuItem("7", cC, "导出配置")
		menuItem("8", cC, "重置密钥")
		menuBack("返回")
		printf("\n")
		switch prompt("请选择操作（回车返回）: ") {
		case "1":
			toggleUser(u, st)
		case "2":
			if isAdmin {
				flashWarn("无效输入")
				continue
			}
			assignNodesPage(s, u)
		case "3":
			packagePage(s, u)
		case "4":
			clearTrafficPage(s, u)
		case "5":
			adjustPage(s, u)
		case "6":
			renewPage(s, u)
		case "7":
			exportUser(name, true)
		case "8":
			resetKeyPage(u)
		case "", "0", "q", "Q":
			return
		default:
			flashWarn("无效输入")
		}
	}
}

func toggleUser(u *User, st UserStatus) {
	name := u.Name
	printf("\n")
	if st == stNormal {
		if !confirmYN(fmt.Sprintf("确认停用用户 %s？[y/N]: ", name)) {
			return
		}
		if err := commitUser("正在停用用户并应用配置...", name, func(s *State, u *User) error { u.Manual = true; return nil }); err != nil {
			commitFailed(err)
			return
		}
		flashOK("已停用用户 %s。", name)
		return
	}
	if u.Expired(today()) {
		flashWarn("无法启用：该用户已过期（%s），请先续期或修改到期日。", u.ExpireAt)
		return
	}
	if u.OverQuota() {
		flashWarn("无法启用：该用户已超流量，请先清零流量或调大流量上限。")
		return
	}
	if !confirmYN(fmt.Sprintf("确认启用用户 %s？[y/N]: ", name)) {
		return
	}
	if err := commitUser("正在启用用户并应用配置...", name, func(s *State, u *User) error { u.Manual = false; return nil }); err != nil {
		commitFailed(err)
		return
	}
	flashOK("已启用用户 %s。", name)
}

func subPage(s *State, u *User, t string) {
	clearScreen()
	title(t, 56)
	userCard(s, u, false)
	printf("\n")
}

func assignNodesPage(s *State, u *User) {
	clearScreen()
	title("分配节点", 56)
	userCard(s, u, true)
	printf("\n")
	if len(s.Nodes) == 0 {
		warn("当前没有任何节点，请先在「节点管理」中安装。")
		pause()
		return
	}
	all, nodes, ok := selectNodes(s, u, "请输入编号（多个用 + 连接，回车返回）: ")
	if !ok {
		return
	}
	if err := commitUser("正在应用节点分配...", u.Name, func(s *State, u *User) error {
		u.AllNodes, u.Nodes = all, nodes
		return nil
	}); err != nil {
		commitFailed(err)
		return
	}
	flashOK("节点分配已更新。")
}

func packagePage(s *State, u *User) {
	subPage(s, u, "套餐设置")
	q := "不限"
	if u.QuotaGB > 0 {
		q = strconv.FormatInt(u.QuotaGB, 10) + " GB"
	}
	printf("  当前流量上限：%s%s%s\n", cC, q, cNC)
	printf("  %s折算成单向流量填入：双向 800G 填 400，单向 500G 填 500%s\n", cY, cNC)
	quota := u.QuotaGB
	for {
		v := prompt("请输入流量上限（GB，0 表示不限，回车保持当前值）: ")
		if v == "" {
			break
		}
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			quota = n
			break
		}
		warn("请输入整数，0 表示不限。")
	}
	printf("\n  当前重置日：%s%s%s\n", cC, resetDayText(u.ResetDay), cNC)
	printf("  %s0 不重置 · 1-29 指定日期 · 32 月底%s\n", cD, cNC)
	reset := askResetDay("请输入重置日（回车保持当前值）: ", u.ResetDay)
	printf("\n  当前到期日：%s%s%s\n", cC, expireText(u.ExpireAt), cNC)
	expire := u.ExpireAt
	for {
		v := prompt("请输入到期日（YYYY-MM-DD，0 表示永久，回车保持当前值）: ")
		if v == "" {
			break
		}
		if v == "0" {
			expire = ""
			break
		}
		if d, ok := normalizeDate(v); ok {
			expire = d
			break
		}
		warn("日期不合法（示例：2026-12-05，输入 0 表示永久，回车保持当前值），请重新输入。")
	}
	if quota == u.QuotaGB && reset == u.ResetDay && expire == u.ExpireAt {
		flashWarn("未检测到改动。")
		return
	}
	printf("\n")
	if err := commitUser("正在保存套餐设置...", u.Name, func(s *State, u *User) error {
		if u.ResetDay != reset {
			u.LastReset = "" // 改了重置日：从当月重新建账，不追溯清零
		}
		u.QuotaGB, u.ResetDay, u.ExpireAt = quota, reset, expire
		return nil
	}); err != nil {
		commitFailed(err)
		return
	}
	flashOK("套餐设置已保存。")
}

func clearTrafficPage(s *State, u *User) {
	subPage(s, u, "清零流量")
	if !confirmYes("输入 yes 确认清零该用户流量（回车取消）: ") {
		return
	}
	if err := commitUser("正在清零流量...", u.Name, func(s *State, u *User) error { u.ClearTraffic(); return nil }); err != nil {
		commitFailed(err)
		return
	}
	flashOK("已清零流量。")
}

func adjustPage(s *State, u *User) {
	subPage(s, u, "修正流量")
	printf("  %s在已用流量上增加或减少：5GB 表示增加 5GB，-100MB 表示减少 100MB%s\n", cY, cNC)
	var b int64
	for {
		v := prompt("请输入修正流量（带单位 MB/GB/TB，回车返回）: ")
		if v == "" {
			return
		}
		var ok bool
		if b, ok = parseTraffic(v); ok && b != 0 {
			break
		}
		warn("输入无效（示例：5GB、-100MB），请重新输入。")
	}
	if err := commitUser("正在保存流量修正...", u.Name, func(s *State, u *User) error { u.AddAdjust(b); return nil }); err != nil {
		commitFailed(err)
		return
	}
	flashOK("流量修正已保存。")
}

func renewPage(s *State, u *User) {
	subPage(s, u, "一键续期")
	if u.ExpireAt == "" {
		warn("永久用户无需续期。")
		pause()
		return
	}
	day := today()
	base := u.ExpireAt
	if u.Expired(day) {
		base = day
		warn("用户已过期：按今天起算续期，并自动清零流量。")
	}
	printf("  当前到期日：%s%s%s    续期起点：%s%s%s\n\n", cC, u.ExpireAt, cNC, cW, base, cNC)
	menuItem("1", cC, "续期一个月")
	menuItem("2", cC, "续期一个季度")
	menuItem("3", cC, "自定义续期月数")
	menuBack("返回")
	printf("\n")
	var months int
	switch prompt("请选择操作（回车返回）: ") {
	case "1":
		months = 1
	case "2":
		months = 3
	case "3":
		for {
			v := prompt("请输入续期月数（回车返回）: ")
			if v == "" {
				return
			}
			if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 1200 {
				months = n
				break
			}
			warn("请输入正整数。")
		}
	case "", "0", "q", "Q":
		return
	default:
		flashWarn("无效输入")
		return
	}
	newExp, _ := addMonths(base, months)
	printf("\n")
	param("续期后到期日", newExp)
	if !confirmYN("确认续期？[y/N]: ") {
		return
	}
	manual := u.Manual
	if err := commitUser("正在应用续期...", u.Name, func(s *State, u *User) error { return renew(u, months, today()) }); err != nil {
		commitFailed(err)
		return
	}
	if manual {
		flashWarn("续期已完成；该用户为手动停用，如需恢复请手动启用。")
		return
	}
	flashOK("续期已完成。")
}

func resetKeyPage(u *User) {
	name := u.Name
	printf("\n")
	warn("此操作会重置该用户所有节点的密码，旧节点立即失效。")
	if !confirmYN(fmt.Sprintf("确认重置用户 %s 的密钥？[y/N]: ", name)) {
		return
	}
	if err := commitUser("正在重置密钥并应用配置...", name, func(s *State, u *User) error { u.Key = newKey(); return nil }); err != nil {
		commitFailed(err)
		return
	}
	okf("用户 %s 的密钥已重置。", name)
	printf("\n")
	if confirmDefaultYes("是否立即导出新配置？[Y/n]: ") {
		exportUser(name, true)
	}
}

// ---------- 删除用户 ----------

func deleteUsersMenu() {
	clearScreen()
	s, err := loadState()
	if err != nil {
		errf("%v", err)
		pause()
		return
	}
	title("删除用户", 56)
	var users []*User
	for i := range s.Users {
		if s.Users[i].Name != adminName {
			users = append(users, &s.Users[i])
		}
	}
	if len(users) == 0 {
		warn("当前没有可删除的用户。")
		pause()
		return
	}
	userTable(users, true)
	printf("\n")
	v := prompt("请选择要删除的用户（多个用 + 连接，回车返回）: ")
	if v == "" {
		return
	}
	idxs, bad := parseIndexes(v, len(users))
	if bad != "" || len(idxs) == 0 {
		flashWarn("无效输入：%s", bad)
		return
	}
	var names []string
	for _, i := range idxs {
		names = append(names, users[i-1].Name)
	}
	printf("\n  %s即将删除以下用户：%s\n", cY, cNC)
	for _, n := range names {
		printf("    - %s%s%s\n", cW, n, cNC)
	}
	printf("\n")
	if !confirmYes("输入 yes 确认删除（回车取消）: ") {
		return
	}
	err = spin("正在删除用户并应用配置...", func() error {
		_, err := commitState(func(s *State) error {
			keep := s.Users[:0]
			for _, u := range s.Users {
				drop := false
				for _, n := range names {
					if u.Name == n {
						drop = true
					}
				}
				if !drop {
					keep = append(keep, u)
				}
			}
			s.Users = keep
			return nil
		})
		return err
	})
	if err != nil {
		commitFailed(err)
		return
	}
	flashOK("已删除用户：%s", strings.Join(names, " "))
}
