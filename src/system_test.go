package main

// 真机测试：在有 systemd 的 Linux 上以 root 运行，真的安装 sing-box、装节点、检查端口、彻底卸载。
// 只在 GitHub Actions 里跑（设置 CHE_TEST_SYSTEM=1），会改动系统，不要在自己电脑上运行。

import (
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSystemInstall(t *testing.T) {
	if os.Getenv("CHE_TEST_SYSTEM") == "" {
		t.Skip("仅在 CI 真机测试里运行")
	}
	cheDir = "/etc/che"
	defer func() { out = os.Stdout }()
	t.Cleanup(func() {
		if t.Failed() {
			b, _ := os.ReadFile(pathSBLog())
			if len(b) > 6000 {
				b = b[len(b)-6000:]
			}
			t.Logf("sing-box 日志末尾：\n%s", ansiRegex.ReplaceAllString(string(b), ""))
		}
	})

	// 安装 sing-box，再用极速配置装 9 个协议
	buf := feed("\n")
	if !installSingBox() {
		t.Fatalf("安装失败：\n%s", buf.String())
	}
	t.Log(ansiRegex.ReplaceAllString(buf.String(), ""))
	buf = feed("1+2+3+4+5+6+7+8+9\n\nws.example.com\n\n")
	installNodesMenu()
	t.Log(ansiRegex.ReplaceAllString(buf.String(), ""))
	if !svcActive(svcSB) || !svcActive(svcChe) {
		t.Fatal("服务没有运行")
	}
	// 网络优化：BBR、TCP Fast Open、TCP 缓冲区上限 32 MB，并写进系统配置
	sysVal := func(k string) string {
		b, _ := os.ReadFile("/proc/sys/" + strings.ReplaceAll(k, ".", "/"))
		return strings.Join(strings.Fields(string(b)), " ")
	}
	if sysVal("net.ipv4.tcp_congestion_control") != "bbr" || sysVal("net.ipv4.tcp_fastopen") != "3" ||
		!strings.HasSuffix(sysVal("net.ipv4.tcp_wmem"), " 33554432") || !strings.HasSuffix(sysVal("net.ipv4.tcp_rmem"), " 33554432") {
		t.Errorf("网络优化没有生效：cc=%s tfo=%s wmem=%s rmem=%s", sysVal("net.ipv4.tcp_congestion_control"),
			sysVal("net.ipv4.tcp_fastopen"), sysVal("net.ipv4.tcp_wmem"), sysVal("net.ipv4.tcp_rmem"))
	}
	if b, _ := os.ReadFile(netTuneConf); !strings.Contains(string(b), "net.ipv4.tcp_fastopen=3") {
		t.Errorf("网络优化没有写进系统配置：%s", b)
	}
	s, _ := loadState()
	if len(s.Nodes) != 9 {
		t.Fatalf("应有 9 个节点，实际 %d", len(s.Nodes))
	}
	time.Sleep(time.Second)
	for _, n := range s.Nodes {
		if protoByName(n.Proto).Layers[0] != "tcp" {
			continue
		}
		c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(n.Port)), 2*time.Second)
		if err != nil {
			t.Errorf("%s 端口没有在监听：%v", n.ID, err)
			continue
		}
		c.Close()
	}
	var hy2 *Node
	for i := range s.Nodes {
		if s.Nodes[i].Proto == "hysteria2" {
			hy2 = &s.Nodes[i]
		}
	}
	if hy2 == nil || hy2.HopStart == 0 {
		t.Error("极速配置的 Hysteria2 应开启端口跳跃")
	}
	if got := cheRules(t); got[nftablesV4()] != 1 {
		t.Errorf("端口跳跃规则数不对：%v", got)
	}

	// 已是最新版：再次进入安装不重装
	feed("\n")
	if !installSingBox() {
		t.Fatal("重复安装应直接提示已是最新")
	}

	// 多用户：新增用户 → 经 SOCKS 节点下载 → 流量记到该用户；停用（热重载）前先结算，流量不丢；停用后连不上
	web := serveWeb(t)
	if _, err := commitState(func(s *State) error {
		u := newUser("hann")
		u.AllNodes = true
		s.Users = append(s.Users, u)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s, _ = loadState()
	c := credFor(s.User("hann"), s.Node("socks-1080"))
	// 热重载后 sing-box 需要片刻重新监听端口，最多等 3 秒
	var err error
	for i := 0; i < 15; i++ {
		if err = socksGet(c.Name, c.Password, 1080, web); err == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("新用户连不上：%v", err)
	}
	time.Sleep(300 * time.Millisecond)
	settleTraffic()
	s, _ = loadState()
	if d := s.User("hann").Down; d < 1<<20 {
		t.Errorf("流量没有记到用户上：%d", d)
	}
	if err := socksGet(c.Name, c.Password, 1080, web); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	pid0 := sbPID()
	if _, err := commitState(func(s *State) error { s.User("hann").Manual = true; return nil }); err != nil {
		t.Fatal(err)
	}
	s, _ = loadState()
	if d := s.User("hann").Down; d < 2<<20 {
		t.Errorf("热重载前应先结算流量：%d", d)
	}
	if sbPID() != pid0 {
		t.Error("停用用户应走热重载")
	}
	if err := socksGet(c.Name, c.Password, 1080, web); err == nil {
		t.Error("停用后不应还能连接")
	}
	if err := socksGet(s.Node("socks-1080").ID, credFor(s.Admin(), s.Node("socks-1080")).Password, 1080, web); err != nil {
		t.Errorf("管理员应不受影响：%v", err)
	}

	// 热重载：卸载一个节点，sing-box 进程不变
	pid := sbPID()
	feed("8\n\n")
	removeNodesMenu()
	if sbPID() != pid || !svcActive(svcSB) {
		t.Error("卸载节点应走热重载，进程不应重启")
	}

	// 彻底卸载
	uninstallAll(false)
	if fileExists("/etc/che") || svcInstalled(svcSB) || svcInstalled(svcChe) {
		t.Fatal("彻底卸载后仍有残留")
	}
	if got := cheRules(t); len(got) != 0 {
		t.Fatalf("彻底卸载后仍有防火墙规则：%v", got)
	}
	if strings.Contains(buf.String(), "panic") {
		t.Fatal("出现 panic")
	}
}
