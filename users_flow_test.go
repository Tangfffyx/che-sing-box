package main

// 用户管理页面：模拟输入走一遍新增、分配、套餐、修正、续期、停用 / 启用、重置密钥、删除

import (
	"os"
	"strings"
	"testing"
)

func TestUserFlow(t *testing.T) {
	cheDir = t.TempDir()
	defer func() { out = os.Stdout }()
	today = func() string { return "2026-12-10" }
	s := testState(t)
	saveState(s)

	// 新增：用户名先输错再改对；上限 100；重置日 1；到期日先输过去的日期再输对；分配 1+5；不导出
	buf := feed("bad name\nhann\n100\n1\n2026-12-01\n2027-1-5\n1+5\nn\n")
	addUserMenu()
	text := ansiRegex.ReplaceAllString(buf.String(), "")
	for _, want := range []string{"用户名仅允许", "到期日必须晚于今天", "用户 hann 已添加", "是否立即导出用户 hann"} {
		if !strings.Contains(text, want) {
			t.Errorf("缺少：%s\n%s", want, text)
		}
	}
	s, _ = loadState()
	u := s.User("hann")
	if u == nil || u.QuotaGB != 100 || u.ResetDay != 1 || u.ExpireAt != "2027-01-05" || strings.Join(u.Nodes, ",") != "anytls-443,reality-8443" || u.LastReset != "2026-12" {
		t.Fatalf("新增结果不对：%+v", u)
	}
	oldKey := u.Key

	// 管理：修正 +5GB → 套餐改上限 3 → 状态变超流量 → 启用被拦 → 清零后恢复
	buf = feed("5\n+5GB\n3\n3\n\n\n1\n4\nyes\n0\n")
	manageUser("hann")
	text = ansiRegex.ReplaceAllString(buf.String(), "")
	s, _ = loadState()
	u = s.User("hann")
	if !strings.Contains(text, "无法启用：该用户已超流量") || u.Used() != 0 || u.QuotaGB != 3 || u.Status(today()) != stNormal {
		t.Fatalf("修正 / 套餐 / 清零不对：%+v\n%s", u, text)
	}
	t.Log(text)

	// 分配全部节点 → 续期一个季度 → 停用 → 重置密钥（不导出）
	buf = feed("2\na\n6\n2\ny\n1\ny\n8\ny\nn\n0\n")
	manageUser("hann")
	s, _ = loadState()
	u = s.User("hann")
	if !u.AllNodes || u.ExpireAt != "2027-04-05" || !u.Manual || u.Key == oldKey {
		t.Fatalf("分配 / 续期 / 停用 / 重置密钥不对：%+v", u)
	}

	// 卸载节点不影响全部节点用户；删除用户
	feed("1\nyes\n")
	deleteUsersMenu()
	s, _ = loadState()
	if s.User("hann") != nil || len(s.Users) != 1 {
		t.Fatal("删除用户失败")
	}
}
