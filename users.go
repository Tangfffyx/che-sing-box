package main

// 用户规则：状态、到期、重置日、超流量、续期。业务时间一律按东八区。
// 状态不单独存，每次按 "手动停用 > 已过期 > 超流量 > 正常" 现场算出。

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const gib = int64(1) << 30

type UserStatus int

const (
	stNormal UserStatus = iota
	stManual
	stExpired
	stQuota
)

func (st UserStatus) Text() string {
	return [...]string{"正常", "手动停用", "已过期停用", "超流量停用"}[st]
}

func (st UserStatus) Colored() string {
	switch st {
	case stNormal:
		return cG + st.Text() + cNC
	case stManual:
		return cD + st.Text() + cNC
	}
	return cR + st.Text() + cNC
}

// today 东八区今天（YYYY-MM-DD）；测试时可替换
var today = func() string { return time.Now().In(bizTZ).Format("2006-01-02") }

func (u *User) Used() int64 { return u.Up + u.Down + u.Adjust }

func (u *User) Expired(day string) bool { return u.ExpireAt != "" && day >= u.ExpireAt }

func (u *User) OverQuota() bool { return u.QuotaGB > 0 && u.Used() >= u.QuotaGB*gib }

func (u *User) Status(day string) UserStatus {
	switch {
	case u.Manual:
		return stManual
	case u.Expired(day):
		return stExpired
	case u.OverQuota():
		return stQuota
	}
	return stNormal
}

func (u *User) HasNode(id string) bool {
	if u.Name == adminName || u.AllNodes {
		return true
	}
	for _, n := range u.Nodes {
		if n == id {
			return true
		}
	}
	return false
}

func (u *User) ClearTraffic() { u.Up, u.Down, u.Adjust = 0, 0, 0 }

// AddAdjust 修正流量，总量最低扣到 0
func (u *User) AddAdjust(b int64) {
	u.Adjust += b
	if t := u.Used(); t < 0 {
		u.Adjust -= t
	}
}

func daysIn(y int, m time.Month) int {
	return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// duePeriod 按重置日算出"当前应处的账期"（YYYY-MM）；没设重置日返回空
func duePeriod(resetDay int, day string) string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil || resetDay <= 0 {
		return ""
	}
	last := daysIn(t.Year(), t.Month())
	eff := resetDay
	if resetDay == 32 || eff > last {
		eff = last
	}
	if t.Day() >= eff {
		return t.Format("2006-01")
	}
	return t.AddDate(0, 0, -t.Day()).Format("2006-01")
}

// applyRules 执行自动规则：重置日清零（刚设置重置日时只建账不追溯；已过期的不重置）
func applyRules(s *State, day string) {
	for i := range s.Users {
		u := &s.Users[i]
		due := duePeriod(u.ResetDay, day)
		if due == "" {
			continue
		}
		if u.LastReset == "" {
			u.LastReset = due
			continue
		}
		if !u.Expired(day) && u.LastReset < due {
			u.ClearTraffic()
			u.LastReset = due
		}
	}
}

// addMonths 续期：月底续到月底，其余日期不存在时落在月底
func addMonths(base string, months int) (string, error) {
	t, err := time.Parse("2006-01-02", base)
	if err != nil || months < 1 {
		return "", fmt.Errorf("日期不对")
	}
	eom := t.Day() == daysIn(t.Year(), t.Month())
	total := t.Year()*12 + int(t.Month()) - 1 + months
	y, m := total/12, time.Month(total%12+1)
	d := t.Day()
	if eom || d > daysIn(y, m) {
		d = daysIn(y, m)
	}
	return fmt.Sprintf("%04d-%02d-%02d", y, m, d), nil
}

// renew 一键续期：没过期从原到期日顺延；已过期从今天起算并清零流量
func renew(u *User, months int, day string) error {
	base, expired := u.ExpireAt, u.Expired(day)
	if expired {
		base = day
	}
	n, err := addMonths(base, months)
	if err != nil {
		return err
	}
	u.ExpireAt = n
	if expired {
		u.ClearTraffic()
		u.LastReset = ""
	}
	return nil
}

var userNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func validUserName(name string) bool { return userNameRe.MatchString(name) && len(name) <= 32 }

var dateRe = regexp.MustCompile(`^(\d{4})[-/](\d{1,2})[-/](\d{1,2})$`)

// normalizeDate 识别 2026-12-5、2026/6/5 等写法，返回 YYYY-MM-DD
func normalizeDate(v string) (string, bool) {
	m := dateRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return "", false
	}
	y, _ := strconv.Atoi(m[1])
	mo, _ := strconv.Atoi(m[2])
	d, _ := strconv.Atoi(m[3])
	if y < 1 || mo < 1 || mo > 12 || d < 1 || d > daysIn(y, time.Month(mo)) {
		return "", false
	}
	return fmt.Sprintf("%04d-%02d-%02d", y, mo, d), true
}

var trafficRe = regexp.MustCompile(`^([+-]?)(\d+(?:\.\d+)?)(mb|gb|tb)$`)

// parseTraffic 解析修正流量：带单位 MB / GB / TB，可以是负数
func parseTraffic(v string) (int64, bool) {
	m := trafficRe.FindStringSubmatch(strings.ToLower(strings.ReplaceAll(v, " ", "")))
	if m == nil {
		return 0, false
	}
	f, err := strconv.ParseFloat(m[2], 64)
	if err != nil {
		return 0, false
	}
	unit := map[string]float64{"mb": 1 << 20, "gb": 1 << 30, "tb": 1 << 40}[m[3]]
	b := int64(f*unit + 0.5)
	if m[1] == "-" {
		b = -b
	}
	return b, true
}

func resetDayText(d int) string {
	switch d {
	case 0:
		return "不重置"
	case 32:
		return "月底"
	}
	return strconv.Itoa(d) + "号"
}

func expireText(v string) string {
	if v == "" {
		return "永久"
	}
	return v
}

// trafficText 已用 / 上限
func trafficText(u *User) string {
	q := "不限"
	if u.QuotaGB > 0 {
		q = strconv.FormatInt(u.QuotaGB, 10) + " GB"
	}
	return formatTraffic(u.Used()) + " / " + q
}

// formatTraffic 流量显示：MB / GB / TB 保留一位小数
func formatTraffic(b int64) string {
	f := float64(b)
	switch {
	case b >= 1<<40:
		return fmt.Sprintf("%.1f TB", f/(1<<40))
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GB", f/(1<<30))
	}
	return fmt.Sprintf("%.1f MB", f/(1<<20))
}

// removeNodeFromUsers 卸载节点时，从各用户的指定节点里移除
func removeNodeFromUsers(s *State, ids []string) {
	for i := range s.Users {
		u := &s.Users[i]
		keep := u.Nodes[:0]
		for _, n := range u.Nodes {
			drop := false
			for _, id := range ids {
				if n == id {
					drop = true
				}
			}
			if !drop {
				keep = append(keep, n)
			}
		}
		u.Nodes = keep
		if len(u.Nodes) == 0 {
			u.Nodes = nil
		}
	}
}

// addTraffic 把读到的账号流量加到对应用户上（账号名：管理员为节点 id，其他用户为 用户名@节点id）
func addTraffic(s *State, t map[string]Traffic) {
	for name, v := range t {
		user := adminName
		if i := strings.Index(name, "@"); i > 0 {
			user = name[:i]
		}
		if u := s.User(user); u != nil {
			u.Up += v.Up
			u.Down += v.Down
		}
	}
}

// settleLocked 读走 sing-box 的流量计数（读完即清零）并记到用户上；必须在清单锁内调用。
// 同时写回磁盘，即使调用方后续出错，读走的流量也不会丢。
func settleLocked(s *State) {
	if s.Server.APIPort == 0 || !svcActive(svcSB) {
		return
	}
	t, err := queryTraffic(s.Server.APIPort)
	if err != nil || len(t) == 0 {
		return
	}
	addTraffic(s, t)
	if disk, err := loadState(); err == nil {
		addTraffic(disk, t)
		saveState(disk)
	}
}

// settleTraffic 单独结算一次流量（重启 / 停止 sing-box 前调用，避免计数随进程清零）
func settleTraffic() {
	withLock(func() error {
		if s, err := loadState(); err == nil {
			settleLocked(s)
		}
		return nil
	})
}

// commitState 菜单和后台改清单的统一入口：锁内读清单 → 结算流量 → 修改 → 执行自动规则 → 应用配置 → 保存
func commitState(fn func(s *State) error) (*State, error) {
	var res *State
	err := withLock(func() error {
		s, err := loadState()
		if err != nil {
			return err
		}
		settleLocked(s) // 先结算，规则按最新流量判断
		if fn != nil {
			if err := fn(s); err != nil {
				return err
			}
		}
		cleanupRoutes(s)
		applyRules(s, today())
		if err := applyConfig(s); err != nil {
			return err
		}
		res = s
		return saveState(s)
	})
	return res, err
}
