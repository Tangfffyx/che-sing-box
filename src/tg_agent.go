package main

// 被控机（主控机也兼任）：每 3 分钟上报一次；一直和主控机保持一条等待连接，
// 收到远程指令就执行，收到刷新请求就马上上报。

import (
	"log"
	"time"
)

// runTGAgent 一直运行；stop 关闭时退出（后台服务传 nil，永不退出）
func runTGAgent(cfg TGConfig, stop <-chan struct{}) {
	trigger := make(chan struct{}, 1)
	go func() {
		t := time.NewTicker(3 * time.Minute)
		defer t.Stop()
		for {
			if err := agentReport(&cfg); err != nil {
				log.Printf("TG 上报失败：%v", err)
			}
			select {
			case <-t.C:
			case <-trigger:
			case <-stop:
				return
			}
		}
	}()
	for {
		select {
		case <-stop:
			return
		default:
		}
		var r struct {
			Tasks   []TGTask `json:"tasks"`
			Refresh bool     `json:"refresh"`
		}
		if err := tgCall(&cfg, "/api/poll", map[string]string{"machine": cfg.MachineID}, &r, 40*time.Second); err != nil {
			time.Sleep(10 * time.Second)
			continue
		}
		if r.Refresh && len(r.Tasks) == 0 {
			select {
			case trigger <- struct{}{}:
			default:
			}
		}
		for _, t := range r.Tasks {
			msg := ""
			if err := applyTask(t); err != nil {
				msg = err.Error()
			}
			// 先上报最新数据，管理员看到的执行结果页就是新的
			agentReport(&cfg)
			if err := tgCall(&cfg, "/api/result", map[string]string{"machine": cfg.MachineID, "id": t.ID, "error": msg}, nil, 15*time.Second); err != nil {
				log.Printf("TG 回报指令结果失败：%v", err)
			}
		}
	}
}

// agentReport 结算一次流量后上报本机用户数据
func agentReport(cfg *TGConfig) error {
	settleTraffic()
	s, err := loadState()
	if err != nil {
		return err
	}
	r := buildReport(s)
	r.Machine, r.Name = cfg.MachineID, cfg.MachineName
	return tgCall(cfg, "/api/report", r, nil, 15*time.Second)
}
