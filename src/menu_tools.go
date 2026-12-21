package main

// 系统工具：重启 / 启动 / 停止 sing-box、查看实时运行日志、运行诊断与反馈摘要

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func toolsMenu() {
	for {
		clearScreen()
		s, _ := loadState()
		if s == nil {
			s = newState()
		}
		title("系统工具", 46)
		hr(46)
		singboxStatusLine(s)
		kv("后台服务", svcStatusText(svcChe))
		hr(46)
		printf("\n")
		running := svcActive(svcSB)
		toggle := "启动 sing-box 服务"
		if running {
			toggle = "停止 sing-box 服务"
		}
		menuItem("1", cC, "重启 sing-box 服务")
		menuItem("2", cC, toggle)
		menuItem("3", cC, "查看实时运行日志")
		menuItem("4", cC, "运行诊断与反馈摘要")
		menuItem("5", cC, "下载加速")
		menuBack("返回")
		printf("\n")
		switch prompt("请选择操作（回车返回）: ") {
		case "1":
			serviceAction("重启 sing-box", "正在重启 sing-box 并检查状态...", "sing-box 已重启并运行正常。", restartSingBox)
		case "2":
			if running {
				serviceAction("停止 sing-box", "正在停止 sing-box...", "sing-box 已停止。", func() error {
					settleTraffic()
					return svcDo("stop", svcSB)
				})
			} else {
				serviceAction("启动 sing-box", "正在启动 sing-box...", "sing-box 已启动并运行正常。", restartSingBox)
			}
		case "3":
			viewLog()
		case "4":
			diagnostics()
		case "5":
			mirrorMenu()
		case "", "0", "q", "Q":
			return
		default:
			flashWarn("无效输入")
		}
	}
}

func serviceAction(pageTitle, label, done string, fn func() error) {
	if singboxVersion() == "" {
		flashWarn("尚未安装 sing-box，请先在「安装与卸载」中安装。")
		return
	}
	clearScreen()
	title(pageTitle, 46)
	if err := spin(label, fn); err != nil {
		errf("操作失败，请查看实时运行日志排查原因。")
		techDetail("%v", err)
		printf("\n")
		pause()
		return
	}
	flashOK("%s", done)
}

// viewLog 显示最近 10 行日志并实时跟踪，按 Ctrl+C 返回菜单
func viewLog() {
	clearScreen()
	title("查看实时日志", 48)
	f, err := os.Open(pathSBLog())
	if err != nil {
		warn("当前暂无日志文件：%s", pathSBLog())
		pause()
		return
	}
	defer f.Close()
	printf("  %s正在显示实时日志，按 Ctrl+C 返回菜单%s\n\n", cY, cNC)
	printf("%s", lastLines(f, 10))

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT)
	defer signal.Stop(sig)
	pos, _ := f.Seek(0, io.SeekEnd)
	buf := make([]byte, 64*1024)
	for {
		select {
		case <-sig:
			printf("\n")
			return
		case <-time.After(300 * time.Millisecond):
			st, err := f.Stat()
			if err != nil {
				continue
			}
			if st.Size() < pos { // 日志被裁剪过，从头接着读
				pos = 0
			}
			for st.Size() > pos {
				n, _ := f.ReadAt(buf, pos)
				if n <= 0 {
					break
				}
				out.Write(buf[:n])
				pos += int64(n)
			}
		}
	}
}

func lastLines(f *os.File, n int) string {
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	size := st.Size()
	start := size - 64*1024
	if start < 0 {
		start = 0
	}
	b := make([]byte, size-start)
	f.ReadAt(b, start)
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if len(lines) == 1 && lines[0] == "" {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// diagnostics 只读诊断页：零网络请求，不含链接、密码、IP、密钥
func diagnostics() {
	clearScreen()
	title("运行诊断与反馈摘要", 52)
	s, err := loadState()
	stateText := "正常"
	if err != nil {
		stateText = "读取失败"
		s = newState()
	}
	ver := singboxVersion()
	if ver == "" {
		ver = "未安装"
	}
	cfg := "未找到"
	if fileExists(pathConfig()) {
		if fileExists(pathBin()) {
			if checkConfig(pathBin(), pathConfig()) == nil {
				cfg = "校验通过"
			} else {
				cfg = "校验失败"
			}
		} else {
			cfg = "已生成"
		}
	}
	state := func(name string) string {
		switch svcState(name) {
		case "running":
			return "运行中"
		case "failed":
			return "异常"
		}
		return "已停止"
	}
	hops := 0
	for _, n := range s.Nodes {
		if n.HopStart > 0 {
			hops++
		}
	}
	kv("脚本版本", "v"+Version)
	kv("sing-box", ver)
	kv("系统环境", fmt.Sprintf("%s | %s | init=%s", osName(), archLabel(), initName()))
	kv("服务状态", fmt.Sprintf("sing-box %s | 后台服务 %s | 配置检查: %s", state(svcSB), state(svcChe), cfg))
	kv("清单状态", stateText)
	sync := "暂无"
	if t := s.Server.SyncedAt; t > 0 {
		sync = time.Unix(t, 0).In(bizTZ).Format("2006-01-02 15:04:05") + " 正常"
		if s.Server.SyncErr != "" {
			sync = time.Unix(t, 0).In(bizTZ).Format("2006-01-02 15:04:05") + " 失败：" + s.Server.SyncErr
		}
	}
	kv("最近同步", sync)
	kv("节点概况", fmt.Sprintf("节点=%d | 端口跳跃=%d | 中转=%d | 用户=%d", len(s.Nodes), hops, len(s.Relays)+relayRuleCount(s), len(s.Users)))
	warp := "未开启"
	switch {
	case s.Warp.Ready() && s.Warp.Global:
		warp = "全部流量"
	case s.Warp.Ready() && len(s.Rules) > relayRuleCount(s):
		warp = fmt.Sprintf("%d 条网站规则", len(s.Rules)-relayRuleCount(s))
	}
	kv("扩展功能", "WARP="+warp+" | Telegram="+tgPlainStatus(s))
	mirror := "直连"
	if s.Server.Mirror != "" {
		mirror = "已设置"
	}
	kv("下载加速", mirror)
	printf("\n")
	pause()
}

// restartSingBox 按清单重新生成配置并完整重启 sing-box（先结算流量）
func restartSingBox() error {
	return withLock(func() error {
		s, err := loadState()
		if err != nil {
			return err
		}
		applyRules(s, today())
		if err := applyConfig(s); err != nil {
			return err
		}
		settleLocked(s)
		if err := saveState(s); err != nil {
			return err
		}
		return reloadSingBox(true)
	})
}
