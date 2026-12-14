package main

// Hysteria2 端口跳跃：sing-box 只监听一个 UDP 端口，跳跃靠防火墙把一段 UDP 端口重定向过去。
// che 自己写规则，不安装也不调用 iptables / nft 命令。规则全部放在 che 专用的独立表里
// （ip che 和 ip6 che），不碰系统和其他软件的规则；卸载时整表删除，系统防火墙复原。

import (
	"fmt"
	"math/rand/v2"

	"github.com/google/nftables"
	"github.com/google/nftables/binaryutil"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
)

const nftTable = "che"

const (
	hopMin = 20000 // 随机跳跃范围的起点下限
	hopMax = 60000 // 随机跳跃范围的终点上限
	hopLen = 3000  // 随机跳跃范围的长度
)

var nftFamilies = []nftables.TableFamily{nftables.TableFamilyIPv4, nftables.TableFamilyIPv6}

// hopSync 按清单重建全部跳跃规则：先删 che 表，再按需重建（幂等，可反复执行）
func hopSync(s *State) error {
	var hops []*Node
	for i := range s.Nodes {
		n := &s.Nodes[i]
		if n.Proto == "hysteria2" && n.HopStart > 0 {
			hops = append(hops, n)
		}
	}
	c, err := nftables.New()
	if err != nil {
		return err
	}
	deleteCheTables(c)
	if err := c.Flush(); err != nil {
		return err
	}
	if len(hops) == 0 {
		return nil
	}
	var errs []error
	for _, fam := range nftFamilies {
		t := c.AddTable(&nftables.Table{Family: fam, Name: nftTable})
		ch := c.AddChain(&nftables.Chain{
			Name:     "prerouting",
			Table:    t,
			Type:     nftables.ChainTypeNAT,
			Hooknum:  nftables.ChainHookPrerouting,
			Priority: nftables.ChainPriorityNATDest,
		})
		for _, n := range hops {
			c.AddRule(&nftables.Rule{Table: t, Chain: ch, Exprs: hopRuleExprs(n.HopStart, n.HopEnd, n.Port)})
		}
		if err := c.Flush(); err != nil {
			errs = append(errs, fmt.Errorf("family %d: %w", fam, err))
		}
	}
	// IPv4 写成功就算可用（部分容器没有 IPv6 NAT）
	if len(errs) == len(nftFamilies) {
		return fmt.Errorf("%v；%v", errs[0], errs[1])
	}
	return nil
}

func deleteCheTables(c *nftables.Conn) {
	for _, fam := range nftFamilies {
		tables, err := c.ListTablesOfFamily(fam)
		if err != nil {
			continue
		}
		for _, t := range tables {
			if t.Name == nftTable {
				c.DelTable(t)
			}
		}
	}
}

// hopRemoveAll 删除 che 写的全部防火墙规则（卸载时调用）
func hopRemoveAll() error {
	c, err := nftables.New()
	if err != nil {
		return err
	}
	deleteCheTables(c)
	return c.Flush()
}

// hopRuleExprs：udp dport start-end redirect to :port
func hopRuleExprs(start, end, port int) []expr.Any {
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.IPPROTO_UDP}},
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 2, Len: 2},
		&expr.Range{Op: expr.CmpOpEq, Register: 1,
			FromData: binaryutil.BigEndian.PutUint16(uint16(start)),
			ToData:   binaryutil.BigEndian.PutUint16(uint16(end))},
		&expr.Immediate{Register: 1, Data: binaryutil.BigEndian.PutUint16(uint16(port))},
		&expr.Redir{RegisterProtoMin: 1},
	}
}

// hopRangeValid：起始 ≥1024、结束 ≤65535、结束大于起始，且不能包含监听端口
func hopRangeValid(start, end, listen int) bool {
	return start >= 1024 && end <= 65535 && end > start && (listen < start || listen > end)
}

// hopRangeUsed：范围是否和其他 Hysteria2 节点的跳跃范围重叠
func hopRangeUsed(s *State, start, end int, excludeID string) bool {
	for _, n := range s.Nodes {
		if n.Proto != "hysteria2" || n.HopStart == 0 || n.ID == excludeID {
			continue
		}
		if start <= n.HopEnd && end >= n.HopStart {
			return true
		}
	}
	return false
}

// randomHopRange 随机挑一段不冲突的跳跃范围
func randomHopRange(s *State, listen int, excludeID string, used [][2]int) (int, int, bool) {
	for i := 0; i < 50; i++ {
		start := hopMin + rand.IntN(hopMax-hopLen-hopMin)
		end := start + hopLen
		if !hopRangeValid(start, end, listen) || hopRangeUsed(s, start, end, excludeID) {
			continue
		}
		clash := false
		for _, r := range used {
			if start <= r[1] && end >= r[0] {
				clash = true
			}
		}
		if !clash {
			return start, end, true
		}
	}
	return 0, 0, false
}
