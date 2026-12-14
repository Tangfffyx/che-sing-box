package main

// 防火墙规则：需要在独立网络空间里以管理员身份运行（unshare -rn），设置 CHE_TEST_NFT=1 才运行。

import (
	"os"
	"testing"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
)

func cheRules(t *testing.T) map[nftables.TableFamily]int {
	c, err := nftables.New()
	if err != nil {
		t.Fatal(err)
	}
	res := map[nftables.TableFamily]int{}
	for _, fam := range nftFamilies {
		tables, _ := c.ListTablesOfFamily(fam)
		for _, tb := range tables {
			if tb.Name != nftTable {
				continue
			}
			chains, _ := c.ListChainsOfTableFamily(fam)
			for _, ch := range chains {
				if ch.Table.Name != nftTable {
					continue
				}
				rules, err := c.GetRules(tb, ch)
				if err != nil {
					t.Fatal(err)
				}
				for _, r := range rules {
					var hasRedir bool
					for _, e := range r.Exprs {
						if _, ok := e.(*expr.Redir); ok {
							hasRedir = true
						}
					}
					if hasRedir {
						res[fam]++
					}
				}
			}
		}
	}
	return res
}

func TestFirewallHop(t *testing.T) {
	if os.Getenv("CHE_TEST_NFT") == "" {
		t.Skip("设置 CHE_TEST_NFT=1 并在 unshare -rn 里运行")
	}
	s := testState(t)
	s.Nodes = append(s.Nodes, Node{ID: "hy2-2096", Proto: "hysteria2", Port: 2096, HopStart: 40000, HopEnd: 41000})
	if err := hopSync(s); err != nil {
		t.Fatal(err)
	}
	if got := cheRules(t); got[nftables.TableFamilyIPv4] != 2 || got[nftables.TableFamilyIPv6] != 2 {
		t.Fatalf("规则数不对：%v", got)
	}
	// 幂等：再同步一次不会重复
	if err := hopSync(s); err != nil {
		t.Fatal(err)
	}
	if got := cheRules(t); got[nftables.TableFamilyIPv4] != 2 {
		t.Fatalf("重复同步后规则数不对：%v", got)
	}
	// 卸载一个跳跃节点
	s.Nodes = s.Nodes[:len(s.Nodes)-1]
	hopSync(s)
	if got := cheRules(t); got[nftables.TableFamilyIPv4] != 1 {
		t.Fatalf("删一个后规则数不对：%v", got)
	}
	if err := hopRemoveAll(); err != nil {
		t.Fatal(err)
	}
	if got := cheRules(t); len(got) != 0 {
		t.Fatalf("卸载后仍有规则：%v", got)
	}
}

func nftablesV4() nftables.TableFamily { return nftables.TableFamilyIPv4 }
