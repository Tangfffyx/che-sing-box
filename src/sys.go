package main

// 系统差异：systemd / OpenRC 服务、BBR、公网 IP、系统时间、端口占用、磁盘空间。

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	cheBinPath  = "/usr/local/bin/che"
	svcSB       = "che-sing-box"
	svcChe      = "che"
	netTuneConf = "/etc/sysctl.d/99-che-bbr.conf" // 网络优化（BBR、TFO、缓冲区），沿用原文件名
)

// ---------- 服务管理 ----------

type initKind int

const (
	initUnknown initKind = iota
	initSystemd
	initOpenRC
)

func detectInit() initKind {
	if st, err := os.Stat("/run/systemd/system"); err == nil && st.IsDir() {
		return initSystemd
	}
	if _, err := exec.LookPath("rc-service"); err == nil {
		return initOpenRC
	}
	if _, err := os.Stat("/sbin/openrc-run"); err == nil {
		return initOpenRC
	}
	return initUnknown
}

var initSys = detectInit()

func initName() string {
	switch initSys {
	case initSystemd:
		return "systemd"
	case initOpenRC:
		return "openrc"
	}
	return "unknown"
}

func run(name string, args ...string) error {
	return exec.Command(name, args...).Run()
}

func runOut(name string, args ...string) (string, error) {
	b, err := exec.Command(name, args...).CombinedOutput()
	return strings.TrimSpace(string(b)), err
}

func systemdUnit(desc, execStart, extra string) string {
	return fmt.Sprintf(`[Unit]
Description=%s
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%s
%sLimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
`, desc, execStart, extra)
}

func openrcScript(desc, command, args, name, extra string) string {
	return fmt.Sprintf(`#!/sbin/openrc-run
description="%s"
command="%s"
command_args="%s"
command_background=true
pidfile="/run/%s.pid"
%s
depend() {
  need net
  after firewall
}
`, desc, command, args, name, extra)
}

// writeServices 写入 che-sing-box 和 che 两个服务
func writeServices() error {
	sbArgs := fmt.Sprintf("-D %s -c %s run", cheDir, pathConfig())
	switch initSys {
	case initSystemd:
		sb := systemdUnit("che sing-box", pathBin()+" "+sbArgs, "ExecReload=/bin/kill -HUP $MAINPID\nRestart=on-failure\nRestartSec=3\n")
		ch := systemdUnit("che daemon", cheBinPath+" daemon", "Restart=always\nRestartSec=5\n")
		if err := os.WriteFile("/etc/systemd/system/"+svcSB+".service", []byte(sb), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile("/etc/systemd/system/"+svcChe+".service", []byte(ch), 0o644); err != nil {
			return err
		}
		return run("systemctl", "daemon-reload")
	case initOpenRC:
		reload := "extra_started_commands=\"reload\"\nreload() {\n  ebegin \"Reloading ${RC_SVCNAME}\"\n  kill -HUP $(cat \"$pidfile\")\n  eend $?\n}"
		sb := openrcScript("che sing-box", pathBin(), sbArgs, svcSB, reload)
		ch := openrcScript("che daemon", cheBinPath, "daemon", svcChe, "")
		if err := os.WriteFile("/etc/init.d/"+svcSB, []byte(sb), 0o755); err != nil {
			return err
		}
		return os.WriteFile("/etc/init.d/"+svcChe, []byte(ch), 0o755)
	}
	return errors.New("无法识别系统的服务管理方式（需要 systemd 或 OpenRC）")
}

func svcInstalled(name string) bool {
	switch initSys {
	case initSystemd:
		_, err := os.Stat("/etc/systemd/system/" + name + ".service")
		return err == nil
	case initOpenRC:
		_, err := os.Stat("/etc/init.d/" + name)
		return err == nil
	}
	return false
}

// svcState 返回 running / failed / stopped
func svcState(name string) string {
	if !svcInstalled(name) {
		return "stopped"
	}
	switch initSys {
	case initSystemd:
		s, _ := runOut("systemctl", "is-active", name)
		switch s {
		case "active", "reloading":
			return "running"
		case "failed":
			return "failed"
		case "activating":
			return "running"
		}
		return "stopped"
	case initOpenRC:
		s, _ := runOut("rc-service", name, "status")
		switch {
		case strings.Contains(s, "crashed"):
			return "failed"
		case strings.Contains(s, "started"):
			return "running"
		}
		return "stopped"
	}
	return "stopped"
}

func svcActive(name string) bool { return svcState(name) == "running" }

func svcStatusText(name string) string {
	switch svcState(name) {
	case "running":
		return cG + "● 运行中" + cNC
	case "failed":
		return cY + "● 异常" + cNC
	}
	return cR + "○ 已停止" + cNC
}

func svcDo(action, name string) error {
	switch initSys {
	case initSystemd:
		return run("systemctl", action, name)
	case initOpenRC:
		switch action {
		case "enable":
			return run("rc-update", "add", name, "default")
		case "disable":
			return run("rc-update", "del", name, "default")
		case "restart":
			// OpenRC 已停止的服务 restart 也会启动
			return run("rc-service", name, "restart")
		}
		return run("rc-service", name, action)
	}
	return errors.New("无法识别系统的服务管理方式")
}

func svcRemove(name string) {
	svcDo("stop", name)
	svcDo("disable", name)
	switch initSys {
	case initSystemd:
		os.Remove("/etc/systemd/system/" + name + ".service")
		run("systemctl", "daemon-reload")
		run("systemctl", "reset-failed", name)
	case initOpenRC:
		os.Remove("/etc/init.d/" + name)
	}
}

// sbPID 返回 sing-box 进程号，没有返回 0
func sbPID() int {
	var s string
	switch initSys {
	case initSystemd:
		s, _ = runOut("systemctl", "show", "-p", "MainPID", "--value", svcSB)
	case initOpenRC:
		b, _ := os.ReadFile("/run/" + svcSB + ".pid")
		s = strings.TrimSpace(string(b))
	}
	pid, _ := strconv.Atoi(s)
	if pid > 0 && syscall.Kill(pid, 0) == nil {
		return pid
	}
	return 0
}

// waitRunning 等服务真正跑稳：先等启动，再观察一小会儿确认没有立刻退出
func waitRunning(name string) bool {
	for i := 0; i < 25; i++ {
		if svcActive(name) && (name != svcSB || sbPID() > 0) {
			time.Sleep(800 * time.Millisecond)
			return svcActive(name)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

// reloadSingBox 优先热重载（约 0.3～0.5 秒生效），失败或未运行时完整重启
func reloadSingBox(forceRestart bool) error {
	if !forceRestart {
		if pid := sbPID(); pid > 0 && svcActive(svcSB) {
			if syscall.Kill(pid, syscall.SIGHUP) == nil {
				time.Sleep(400 * time.Millisecond)
				if sbPID() == pid && svcActive(svcSB) {
					return nil
				}
			}
		}
	}
	if err := svcDo("restart", svcSB); err != nil && initSys == initUnknown {
		return err
	}
	if !waitRunning(svcSB) {
		return errors.New("sing-box 启动后未能保持运行，请查看实时运行日志")
	}
	return nil
}

// ---------- BBR ----------

// ensureNetTune 网络优化：BBR + fq、TCP Fast Open、TCP 缓冲区上限 32 MB（只升不降）。
// 安装 / 更新 sing-box 时和后台服务启动时调用；已达标就什么都不改。返回给用户看的一行状态。
func ensureNetTune() string {
	const bufMax = 32 << 20
	read := func(k string) string {
		b, _ := os.ReadFile("/proc/sys/" + strings.ReplaceAll(k, ".", "/"))
		return strings.Join(strings.Fields(string(b)), " ")
	}
	set := func(k, v string) bool {
		if read(k) == v {
			return true
		}
		return os.WriteFile("/proc/sys/"+strings.ReplaceAll(k, ".", "/"), []byte(v), 0o644) == nil
	}
	var done []string
	var lines []string
	keep := func(name string, kv ...string) {
		for i := 0; i < len(kv); i += 2 {
			if !set(kv[i], kv[i+1]) {
				return
			}
		}
		done = append(done, name)
		for i := 0; i < len(kv); i += 2 {
			lines = append(lines, kv[i]+"="+kv[i+1])
		}
	}
	keep("BBR", "net.core.default_qdisc", "fq", "net.ipv4.tcp_congestion_control", "bbr")
	if n, err := strconv.Atoi(read("net.ipv4.tcp_fastopen")); err == nil {
		keep("TCP Fast Open", "net.ipv4.tcp_fastopen", strconv.Itoa(n|3)) // 3 = 本机连出和别人连进来都允许
	}
	// 缓冲区：只把上限调到 32 MB，厂商已经调得更大的不动；最小值、默认值保持原样
	bufOK := true
	var bufKV []string
	for _, k := range []string{"net.ipv4.tcp_wmem", "net.ipv4.tcp_rmem"} {
		f := strings.Fields(read(k))
		if len(f) != 3 {
			bufOK = false
			break
		}
		if m, err := strconv.Atoi(f[2]); err == nil && m < bufMax {
			f[2] = strconv.Itoa(bufMax)
		}
		bufKV = append(bufKV, k, strings.Join(f, " "))
	}
	if bufOK {
		keep("TCP 缓冲区 32 MB", bufKV...)
	}
	if len(done) == 0 {
		return cD + "• 网络优化：本机不允许修改系统内核参数（常见于容器机），已跳过" + cNC
	}
	// 写进系统配置，重启机器也不丢（内容没变就不重写）
	conf := "# 由 che 写入，卸载 che 时删除\n" + strings.Join(lines, "\n") + "\n"
	if old, _ := os.ReadFile(netTuneConf); string(old) != conf {
		os.MkdirAll(filepath.Dir(netTuneConf), 0o755)
		os.WriteFile(netTuneConf, []byte(conf), 0o644)
	}
	return cG + "✓" + cNC + " 网络优化：" + strings.Join(done, "、") + " 已开启"
}

// ---------- 网络 ----------

// hasIPv4Route 判断本机能否走 IPv4 出网（只查路由，不发包）
var hasIPv4Route = func() bool {
	c, err := net.Dial("udp4", "1.1.1.1:53")
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func httpClient(network string, timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: timeout}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return d.DialContext(ctx, network, addr)
			},
			Proxy: nil,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func fetchIP(c *http.Client, url string) string {
	resp, err := c.Get(url)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 100))
	s := strings.TrimSpace(string(b))
	if ip := net.ParseIP(s); ip != nil {
		return ip.String()
	}
	return ""
}

// getPublicIP 多源并行竞速取公网 IPv4，全失败再试 IPv6，最后回退上次成功的结果
func getPublicIP(cached string) string {
	c4 := httpClient("tcp4", 3*time.Second)
	ch := make(chan string, 3)
	for _, u := range []string{"https://api.ipify.org", "https://ifconfig.me/ip", "https://icanhazip.com"} {
		go func(u string) { ch <- fetchIP(c4, u) }(u)
	}
	for i := 0; i < 3; i++ {
		if ip := <-ch; ip != "" && strings.Contains(ip, ".") {
			return ip
		}
	}
	if ip := fetchIP(httpClient("tcp6", 3*time.Second), "https://api64.ipify.org"); ip != "" {
		return ip
	}
	return cached
}

var (
	ipOnce   sync.Once
	ipCached string
)

// publicIP 带转圈取公网 IP，一次运行只取一次，成功后记入清单
func publicIP() string {
	ipOnce.Do(func() {
		s, _ := loadState()
		cached := ""
		if s != nil {
			cached = s.Server.PublicIP
		}
		spin("正在获取服务器公网 IP...", func() error {
			ipCached = getPublicIP(cached)
			return nil
		})
		if ipCached != "" && ipCached != cached && stateExists() {
			updateState(func(s *State) error { s.Server.PublicIP = ipCached; return nil })
		}
	})
	return ipCached
}

// ---------- 系统时间 ----------

// netTime 从网站响应头取标准时间（精确到秒）；取不到返回 false
func netTime() (time.Time, bool) {
	c := httpClient("tcp", 3*time.Second)
	for _, u := range []string{"http://www.cloudflare.com", "http://www.google.com"} {
		resp, err := c.Head(u)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if t, err := http.ParseTime(resp.Header.Get("Date")); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func clockDrift(t time.Time) time.Duration {
	d := time.Since(t)
	if d < 0 {
		d = -d
	}
	return d
}

// checkTime 对时间敏感的协议（SS2022、mieru）安装前检查系统时间，偏差 ≥ 15 秒自动校准；
// 改不了系统时间（容器机）时开启 sing-box 对时
func checkTime(protoName string) {
	var nt time.Time
	var ok bool
	spin("正在校对系统时间...", func() error { nt, ok = netTime(); return nil })
	if !ok {
		warn("无法获取网络时间，已跳过校对，%s 对时间敏感，请确保系统时间准确。", protoName)
		return
	}
	sec := int(clockDrift(nt).Seconds())
	if sec < 15 {
		return
	}
	say("检测到系统时间偏差 %d 秒，正在为 %s 自动校准...", sec, protoName)
	tv := syscall.NsecToTimeval(nt.UnixNano())
	if err := syscall.Settimeofday(&tv); err != nil {
		updateState(func(s *State) error { s.Server.NTP = true; return nil })
		warn("当前环境无权修改系统时间（偏差 %d 秒）。", sec)
		if protoName == "mieru" {
			warn("若为 LXC/OpenVZ 容器请在宿主机校准时间，否则 %s 可能无法连接。", protoName)
		} else {
			say("已开启 sing-box 对时，%s 可正常使用。", protoName)
		}
		return
	}
	okf("系统时间已校准为标准时间（%s）。", nt.In(bizTZ).Format("2006-01-02 15:04:05"))
}

// ---------- 端口占用 ----------

// portOwner 查某端口是否被本机其他进程占用，返回进程名（没被占用返回空）
func portOwner(port int, layer string) string {
	hexPort := fmt.Sprintf(":%04X", port)
	inodes := map[string]bool{}
	for _, f := range []string{"/proc/net/" + layer, "/proc/net/" + layer + "6"} {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		sc.Scan()
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) < 10 || !strings.HasSuffix(fs[1], hexPort) {
				continue
			}
			if layer == "tcp" && fs[3] != "0A" { // 只看监听中的 TCP
				continue
			}
			inodes["socket:["+fs[9]+"]"] = true
		}
		fh.Close()
	}
	if len(inodes) == 0 {
		return ""
	}
	procs, _ := os.ReadDir("/proc")
	for _, p := range procs {
		if _, err := strconv.Atoi(p.Name()); err != nil {
			continue
		}
		fds, _ := os.ReadDir("/proc/" + p.Name() + "/fd")
		for _, fd := range fds {
			link, _ := os.Readlink("/proc/" + p.Name() + "/fd/" + fd.Name())
			if inodes[link] {
				comm, _ := os.ReadFile("/proc/" + p.Name() + "/comm")
				if c := strings.TrimSpace(string(comm)); c != "" {
					return c
				}
				return "其他进程"
			}
		}
	}
	return "其他进程"
}

// ---------- 其他 ----------

func diskFreeMB(path string) int64 {
	var st syscall.Statfs_t
	for p := path; ; p = filepath.Dir(p) {
		if syscall.Statfs(p, &st) == nil {
			return int64(st.Bavail) * int64(st.Bsize) / (1 << 20)
		}
		if p == "/" {
			return -1
		}
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func osName() string {
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return "linux"
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return "linux"
}

func archLabel() string { return runtime.GOARCH }
