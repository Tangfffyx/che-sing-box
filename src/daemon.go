package main

// che 后台服务（che daemon）：
//   - 启动时（含开机）按清单补回 Hysteria2 端口跳跃规则
//   - 每 1 分钟结算流量，执行到期 / 重置日 / 超流量规则（状态有变化才重新生成配置）
//   - 每 1 分钟裁剪超过 10 MB 的日志；缺失的网站名单每 3 分钟补下载一次
//   - 启动时检查网络优化（BBR、TCP Fast Open、TCP 缓冲区）
//   - 启用了 TG Bot 时运行主控机 / 被控机
//   - 每天对一次本机时间：偏差超过 30 秒才让 sing-box 开启对时，恢复准确后关掉
//   - 每天查一次 sing-box 和脚本有没有新版本（首页显示 ↑ 有更新），并检查网站名单有没有更新

import (
	"log"
	"os"
	"strings"
	"time"
)

const (
	logMaxBytes  = 10 << 20
	logKeepBytes = 2 << 20
)

func runDaemon() {
	log.SetFlags(log.LstdFlags)
	if s, err := loadState(); err == nil {
		if err := hopSync(s); err != nil {
			log.Printf("恢复端口跳跃规则失败：%v", err)
		}
	}
	// 网络优化：被系统更新或别的脚本改回去了也能自动补上；已达标就什么都不改
	log.Print(ansiRegex.ReplaceAllString(ensureNetTune(), ""))
	startTG()
	daemonTick(true)
	// 每 1 分钟结算一次：超流量停用最多慢 1 分钟
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for n := 1; ; n++ {
		<-t.C
		daemonTick(n%3 == 0)
	}
}

// daemonTick 后台每轮的工作；fetch 为 true 时顺带补下载缺失的网站名单（连不上 GitHub 时不至于每分钟都去试）
func daemonTick(fetch bool) {
	trimLog(pathSBLog())
	if stateExists() && fileExists(pathBin()) {
		if s, err := loadState(); err == nil && fetch {
			fetchMissingRules(s)
		}
		now := time.Now().Unix()
		if _, err := commitState(func(s *State) error { s.Server.SyncedAt, s.Server.SyncErr = now, ""; return nil }); err != nil {
			log.Printf("流量结算或应用配置失败：%v", err)
			updateState(func(s *State) error { s.Server.SyncedAt, s.Server.SyncErr = now, err.Error(); return nil })
		}
	}
	s, err := loadState()
	if err != nil {
		return
	}
	if len(s.Rules) > 0 && time.Since(time.Unix(s.Server.RulesAt, 0)) >= 24*time.Hour {
		updateRules(s)
		updateState(func(s *State) error { s.Server.RulesAt = time.Now().Unix(); return nil })
	}
	if time.Since(time.Unix(s.Server.TimeAt, 0)) >= 24*time.Hour {
		checkClock(s)
	}
	if time.Since(time.Unix(s.Server.CheckedAt, 0)) >= 24*time.Hour {
		sbTag, err1 := latestTag()
		cheTag, err2 := latestTagOf(cheRepo)
		if err1 == nil || err2 == nil {
			updateState(func(s *State) error {
				if err1 == nil {
					s.Server.LatestSingBox = strings.TrimPrefix(sbTag, "v")
				}
				if err2 == nil {
					s.Server.LatestChe = strings.TrimPrefix(cheTag, "v")
				}
				s.Server.CheckedAt = time.Now().Unix()
				return nil
			})
		}
	}
}

// trimLog 日志超过 10 MB 时只保留最后 2 MB（原地改写，sing-box 追加写入不受影响）
func trimLog(path string) {
	st, err := os.Stat(path)
	if err != nil || st.Size() <= logMaxBytes {
		return
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return
	}
	defer f.Close()
	tail := make([]byte, logKeepBytes)
	n, _ := f.ReadAt(tail, st.Size()-logKeepBytes)
	tail = tail[:n]
	if i := strings.IndexByte(string(tail), '\n'); i >= 0 {
		tail = tail[i+1:]
	}
	if f.Truncate(0) == nil {
		f.WriteAt(tail, 0)
	}
}

// checkClock 本机时间偏差超过 30 秒才开启 sing-box 对时；取不到网络时间时保持原设置
func checkClock(s *State) {
	nt, ok := netTime()
	if !ok {
		return
	}
	need := clockDrift(nt) > 30*time.Second
	if need != s.Server.NTP && fileExists(pathBin()) {
		if _, err := commitState(func(s *State) error { s.Server.NTP = need; return nil }); err != nil {
			log.Printf("切换 sing-box 对时失败：%v", err)
			return
		}
	} else if need != s.Server.NTP {
		updateState(func(s *State) error { s.Server.NTP = need; return nil })
	}
	updateState(func(s *State) error { s.Server.TimeAt = time.Now().Unix(); return nil })
}
