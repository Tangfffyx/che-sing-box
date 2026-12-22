package main

// 密码推导公式一旦发布就永久不改：这里锁死结果，任何改动都会让测试失败。

import (
	"encoding/base64"
	"regexp"
	"strconv"
	"testing"
)

var fixedUser = User{Name: "admin", Key: base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))}

func TestDeriveLocked(t *testing.T) {
	cases := []struct{ proto, id, salt string }{
		{"anytls", "anytls-443", "s1"},
		{"vless-reality", "reality-443", "s1"},
		{"tuic", "tuic-443", "s1"},
		{"shadowsocks", "ss-80", "s1"},
	}
	got := map[string]Cred{}
	for _, c := range cases {
		n := Node{ID: c.id, Proto: c.proto, Salt: c.salt}
		cr := credFor(&fixedUser, &n)
		if cr.Display != cr.Name {
			t.Errorf("%s 不含中文时显示名应和账号名一致：%#v", c.id, cr)
		}
		cr.Display = "" // 固定结果只锁账号名和密码
		got[c.id] = cr
	}
	if len(lockedVectors) != len(cases) {
		t.Fatal("固定结果条数不对")
	}
	for id, w := range lockedVectors {
		if got[id] != w {
			t.Errorf("%s 推导结果变了：\n 应为 %#v\n 实际 %#v", id, w, got[id])
		}
	}
}

func TestDeriveFormats(t *testing.T) {
	uuidRe := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	alnumRe := regexp.MustCompile(`^[A-Za-z0-9]{16}$`)
	u := newUser("hann")
	for _, p := range protos {
		n := Node{ID: p.Prefix + "-443", Proto: p.Name, Salt: randHex(16)}
		c := credFor(&u, &n)
		if c.Name != "hann@"+n.ID {
			t.Errorf("账号名 %s", c.Name)
		}
		switch p.Name {
		case "vless-reality", "vless-ws":
			if !uuidRe.MatchString(c.UUID) {
				t.Errorf("%s UUID 格式 %s", p.Name, c.UUID)
			}
		case "tuic":
			if !uuidRe.MatchString(c.UUID) || !alnumRe.MatchString(c.Password) {
				t.Errorf("tuic %#v", c)
			}
		case "shadowsocks":
			b, err := base64.StdEncoding.DecodeString(c.Password)
			if err != nil || len(b) != 16 {
				t.Errorf("ss 密码 %s", c.Password)
			}
		default:
			if !alnumRe.MatchString(c.Password) {
				t.Errorf("%s 密码 %s", p.Name, c.Password)
			}
		}
		// 同一用户同一节点每次一致
		if credFor(&u, &n) != c {
			t.Errorf("%s 两次推导不一致", p.Name)
		}
		// 重装（暗码换新）后密码必须改变
		n2 := n
		n2.Salt = randHex(16)
		if c2 := credFor(&u, &n2); c2.Password == c.Password && c2.UUID == c.UUID {
			t.Errorf("%s 重装后密码没有换新", p.Name)
		}
		// 不同节点密码不同
		n3 := n
		n3.ID = p.Prefix + "-8443"
		if c3 := credFor(&u, &n3); c3.Password == c.Password && c3.UUID == c.UUID {
			t.Errorf("%s 不同节点密码相同", p.Name)
		}
	}
	admin := newUser("admin")
	n := Node{ID: "anytls-443", Proto: "anytls", Salt: "x"}
	if credFor(&admin, &n).Name != "anytls-443" {
		t.Error("管理员账号名应为节点 id")
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
