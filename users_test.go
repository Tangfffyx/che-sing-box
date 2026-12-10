package main

// 用户规则：用例改写自旧脚本 tests/reliability.sh，确保到期、重置日、超流量、续期和旧脚本一致。

import (
	"strings"
	"testing"
)

func TestResetDayRules(t *testing.T) {
	s := &State{Users: []User{{Name: "alice", QuotaGB: 10, Up: 100, ResetDay: 15, LastReset: "2026-08"}}}
	u := &s.Users[0]
	u.Up = 11 * gib // 超流量
	if u.Status("2026-09-16") != stQuota {
		t.Fatal("应为超流量停用")
	}
	applyRules(s, "2026-09-16")
	if u.Used() != 0 || u.LastReset != "2026-09" || u.Status("2026-09-16") != stNormal {
		t.Fatalf("到了重置日应清零并恢复：%+v", u)
	}
	u.Up = 50
	applyRules(s, "2026-09-16")
	if u.Up != 50 {
		t.Fatal("同一账期不应重复清零")
	}
	applyRules(s, "2027-01-02")
	if u.LastReset != "2026-12" || u.Up != 0 {
		t.Fatalf("跨多个月后应补做重置：%+v", u)
	}
	// 新用户 / 刚改重置日：只建账，不追溯清零
	u.LastReset, u.Up = "", 75
	applyRules(s, "2027-01-02")
	if u.Up != 75 || u.LastReset != "2026-12" {
		t.Fatalf("刚设置重置日不应清零：%+v", u)
	}
	// 月底重置：2028 年 2 月有 29 天；手动停用的用户照常重置，但保持停用
	u.ResetDay, u.LastReset, u.Manual = 32, "2028-01", true
	applyRules(s, "2028-03-01")
	if u.LastReset != "2028-02" || u.Up != 0 || u.Status("2028-03-01") != stManual {
		t.Fatalf("月底重置不对：%+v", u)
	}
	// 已过期的用户不做重置
	u.Manual, u.ExpireAt, u.Up, u.LastReset = false, "2028-03-10", 99, "2028-02"
	applyRules(s, "2028-03-31")
	if u.Up != 99 || u.LastReset != "2028-02" {
		t.Fatalf("已过期不应重置：%+v", u)
	}
	// 重置日 29 遇到 2 月（28 天）落在月底
	if duePeriod(29, "2027-02-28") != "2027-02" || duePeriod(29, "2027-02-27") != "2027-01" || duePeriod(1, "2027-01-01") != "2027-01" {
		t.Fatal("账期计算不对")
	}
}

func TestStatusPriority(t *testing.T) {
	day := "2026-12-10"
	u := User{QuotaGB: 1, Up: gib, ExpireAt: "2026-12-10", Manual: true}
	if u.Status(day) != stManual {
		t.Error("手动停用优先")
	}
	u.Manual = false
	if u.Status(day) != stExpired {
		t.Error("到期日当天就停用")
	}
	u.ExpireAt = "2026-12-11"
	if u.Status(day) != stQuota {
		t.Error("用满流量上限应停用")
	}
	u.QuotaGB = 2
	if u.Status(day) != stNormal {
		t.Error("调大流量上限后应恢复")
	}
	u.QuotaGB = 0
	u.Up = 100 * gib
	if u.Status(day) != stNormal {
		t.Error("0 表示不限")
	}
}

func TestAdjustAndClear(t *testing.T) {
	u := User{Up: 3 << 20, Down: 2 << 20}
	u.AddAdjust(-10 << 20)
	if u.Used() != 0 || u.Adjust != -5<<20 {
		t.Fatalf("总量最低扣到 0：%+v", u)
	}
	u.AddAdjust(1 << 30)
	if u.Used() != 1<<30 {
		t.Fatal(u.Used())
	}
	for in, want := range map[string]int64{"5GB": 5 << 30, "-100MB": -100 << 20, "1.5 tb": 3 << 39, "+2gb": 2 << 30} {
		if got, ok := parseTraffic(in); !ok || got != want {
			t.Errorf("%s → %d", in, got)
		}
	}
	for _, bad := range []string{"5", "GB", "5PB", "--1GB"} {
		if _, ok := parseTraffic(bad); ok {
			t.Errorf("%s 应无效", bad)
		}
	}
}

func TestRenew(t *testing.T) {
	cases := [][3]string{
		{"2026-01-31", "1", "2026-02-28"},
		{"2026-01-30", "1", "2026-02-28"},
		{"2026-02-28", "1", "2026-03-31"}, // 月底续到月底
		{"2024-02-29", "12", "2025-02-28"},
		{"2026-11-15", "3", "2027-02-15"},
	}
	for _, c := range cases {
		m := map[string]int{"1": 1, "3": 3, "12": 12}[c[1]]
		if got, _ := addMonths(c[0], m); got != c[2] {
			t.Errorf("%s + %s 月 = %s，应为 %s", c[0], c[1], got, c[2])
		}
	}
	// 没过期：从原到期日顺延，流量不动
	u := User{ExpireAt: "2026-12-20", Up: 5, LastReset: "2026-12"}
	renew(&u, 1, "2026-12-10")
	if u.ExpireAt != "2027-01-20" || u.Up != 5 {
		t.Fatalf("%+v", u)
	}
	// 已过期（到期日当天也算）：从今天起算并清零
	u = User{ExpireAt: "2026-12-10", Up: 5, Adjust: 7, LastReset: "2026-12", Manual: true}
	renew(&u, 3, "2026-12-10")
	if u.ExpireAt != "2027-03-10" || u.Used() != 0 || u.LastReset != "" || !u.Manual {
		t.Fatalf("%+v", u)
	}
}

func TestInputs(t *testing.T) {
	for in, want := range map[string]string{"2026-12-5": "2026-12-05", "2026/6/5": "2026-06-05", " 2027-1-01 ": "2027-01-01"} {
		if got, ok := normalizeDate(in); !ok || got != want {
			t.Errorf("%s → %s", in, got)
		}
	}
	for _, bad := range []string{"2026-02-30", "2026-13-01", "20261205", "abc"} {
		if _, ok := normalizeDate(bad); ok {
			t.Errorf("%s 应无效", bad)
		}
	}
	for _, ok := range []string{"hann", "a.b_c-1", strings.Repeat("x", 32)} {
		if !validUserName(ok) {
			t.Errorf("%s 应有效", ok)
		}
	}
	for _, bad := range []string{"", "a@b", "a b", "张三", "a/b", strings.Repeat("x", 33)} {
		if validUserName(bad) {
			t.Errorf("%s 应无效", bad)
		}
	}
	if formatTraffic(0) != "0.0 MB" || formatTraffic(1536<<20) != "1.5 GB" || formatTraffic(2<<40) != "2.0 TB" {
		t.Error("流量显示不对")
	}
}

func TestTrafficAndAssign(t *testing.T) {
	s := &State{Users: []User{{Name: adminName}, {Name: "hann", Nodes: []string{"anytls-443", "hy2-443"}}, {Name: "bob", AllNodes: true}}}
	addTraffic(s, map[string]Traffic{"anytls-443": {1, 2}, "hann@anytls-443": {10, 20}, "hann@hy2-443": {100, 200}, "ghost@x": {5, 5}})
	if a := s.User(adminName); a.Up != 1 || a.Down != 2 {
		t.Error("管理员流量不对")
	}
	if h := s.User("hann"); h.Up != 110 || h.Down != 220 {
		t.Error("用户流量应按用户汇总")
	}
	removeNodeFromUsers(s, []string{"hy2-443"})
	if h := s.User("hann"); len(h.Nodes) != 1 || h.HasNode("hy2-443") {
		t.Error("卸载节点应从指定节点里移除")
	}
	removeNodeFromUsers(s, []string{"anytls-443"})
	if h := s.User("hann"); h.Nodes != nil {
		t.Error("全部移除后应为空")
	}
	if !s.User("bob").HasNode("anything") || !s.User(adminName).HasNode("x") {
		t.Error("全部节点 / 管理员应拥有全部节点")
	}
}
