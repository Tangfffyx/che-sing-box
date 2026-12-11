package main

// Telegram Bot 共用部分：本机 TG 设置、接入串、上报数据、远程指令的执行。
// 结构：1 台主控机（兼任被控机）+ N 台被控机。被控机每 3 分钟上报一次，
// 并一直和主控机保持一条等待连接，远程指令、刷新请求随到随办。

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	tgDefaultPort = 25888
	tgOnlineSecs  = 15 * 60 // 超过 15 分钟没上报算离线
	tgTaskSecs    = 10 * 60 // 远程指令 10 分钟内没执行自动作废
	tgTokenSecs   = 10 * 60 // 绑定链接 10 分钟有效
	tgSecretHdr   = "X-Che-Secret"
)

// TGConfig 本机 TG 设置
type TGConfig struct {
	Role        string `json:"role,omitempty"` // center 主控机 / agent 被控机
	Enabled     bool   `json:"enabled,omitempty"`
	Token       string `json:"token,omitempty"`    // 主控机：Bot Token
	BotName     string `json:"bot_name,omitempty"` // 主控机：机器人用户名
	AdminID     int64  `json:"admin_id,omitempty"` // 主控机：管理员 TG ID
	Port        int    `json:"port,omitempty"`     // 主控机：监听端口
	Center      string `json:"center,omitempty"`   // 被控机：主控机地址 host:port
	Secret      string `json:"secret,omitempty"`   // 接入密钥
	MachineID   string `json:"machine_id,omitempty"`
	MachineName string `json:"machine_name,omitempty"`
}

func pathTG() string { return filepath.Join(cheDir, "tg.json") }

func (c *TGConfig) RoleText() string {
	if c.Role == "center" {
		return "主控机"
	}
	return "被控机"
}

// centerAddr 本机要连接的主控机地址：主控机连自己
func (c *TGConfig) centerAddr() string {
	if c.Role == "center" {
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(c.Port))
	}
	return c.Center
}

// ---------- 接入串 che://密钥@IP:端口 ----------

func joinString(secret, ip string, port int) string {
	return "che://" + secret + "@" + net.JoinHostPort(ip, strconv.Itoa(port))
}

func parseJoinString(raw string) (secret, addr string, err error) {
	raw = strings.TrimSpace(raw)
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "sb-tg://") || strings.HasPrefix(lower, "sb-tgs://") {
		return "", "", errors.New("这是旧版脚本的接入串，不是 che 的接入串，请到主控机的 che 里复制。")
	}
	if !strings.HasPrefix(lower, "che://") {
		return "", "", errors.New("接入串格式不对，应以 che:// 开头。")
	}
	secret, addr, ok := strings.Cut(raw[len("che://"):], "@")
	addr = strings.TrimSuffix(addr, "/")
	host, port, e := net.SplitHostPort(addr)
	if n, _ := strconv.Atoi(port); !ok || secret == "" || e != nil || host == "" || n < 1 || n > 65535 {
		return "", "", errors.New("接入串格式不对，应以 che:// 开头。")
	}
	return secret, addr, nil
}

// ---------- 上报数据 ----------

// TGUser 上报给主控机的用户数据
type TGUser struct {
	Name      string `json:"name"`
	UID       string `json:"uid"`
	Status    int    `json:"status"`
	Used      int64  `json:"used"`
	QuotaGB   int64  `json:"quota_gb,omitempty"`
	ResetDay  int    `json:"reset_day,omitempty"`
	ExpireAt  string `json:"expire_at,omitempty"`
	LastReset string `json:"last_reset,omitempty"`
}

// TGReport 一台机器的上报
type TGReport struct {
	Machine string   `json:"machine"`
	Name    string   `json:"name"`
	Users   []TGUser `json:"users"`
	At      int64    `json:"at,omitempty"` // 主控机收到的时间
}

func buildReport(s *State) TGReport {
	r := TGReport{Machine: s.TG.MachineID, Name: s.TG.MachineName, Users: []TGUser{}}
	day := today()
	// admin 排第一个，其余按清单顺序
	order := []*User{}
	if a := s.Admin(); a != nil {
		order = append(order, a)
	}
	for i := range s.Users {
		if s.Users[i].Name != adminName {
			order = append(order, &s.Users[i])
		}
	}
	for _, u := range order {
		r.Users = append(r.Users, TGUser{
			Name: u.Name, UID: u.UID, Status: int(u.Status(day)), Used: u.Used(),
			QuotaGB: u.QuotaGB, ResetDay: u.ResetDay, ExpireAt: u.ExpireAt, LastReset: u.LastReset,
		})
	}
	return r
}

// ---------- 远程指令 ----------

// TGTask 管理员在机器人里确认后交给某台机器执行的指令
type TGTask struct {
	ID      string `json:"id"`
	Machine string `json:"machine"`
	User    string `json:"user"`
	UID     string `json:"uid"`
	Op      string `json:"op"` // enable disable renew quota adjust clear expire reset
	Num     int64  `json:"num,omitempty"`
	Text    string `json:"text,omitempty"`
	Label   string `json:"label,omitempty"` // 给管理员看的说明，如 续期 1 个月
	Created int64  `json:"created,omitempty"`
	Sent    bool   `json:"sent,omitempty"` // 已交给机器
	Chat    int64  `json:"chat,omitempty"` // 管理员那一页，执行完更新它
	Msg     int64  `json:"msg,omitempty"`
}

// applyTask 在本机执行远程指令（和菜单里的同名操作用同一套规则）
func applyTask(t TGTask) error {
	_, err := commitState(func(s *State) error {
		u := s.User(t.User)
		if u == nil || u.UID != t.UID {
			return fmt.Errorf("用户 %s 已不存在", t.User)
		}
		switch t.Op {
		case "enable":
			u.Manual = false
		case "disable":
			u.Manual = true
		case "renew":
			if u.ExpireAt == "" {
				return errors.New("永久用户无需续期")
			}
			return renew(u, int(t.Num), today())
		case "quota":
			u.QuotaGB = t.Num
		case "adjust":
			u.AddAdjust(t.Num)
		case "clear":
			u.ClearTraffic()
		case "expire":
			u.ExpireAt = t.Text
		case "reset":
			if u.ResetDay != int(t.Num) {
				u.LastReset = "" // 改了重置日：从当月重新建账，不追溯清零
			}
			u.ResetDay = int(t.Num)
		default:
			return fmt.Errorf("未知指令 %s", t.Op)
		}
		return nil
	})
	return err
}

// ---------- 和主控机通信 ----------

// tgCall 向主控机发请求（带接入密钥）
func tgCall(cfg *TGConfig, path string, in, out any, timeout time.Duration) error {
	body, _ := json.Marshal(in)
	req, err := http.NewRequest("POST", "http://"+cfg.centerAddr()+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tgSecretHdr, cfg.Secret)
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var r struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	json.Unmarshal(data, &r)
	switch {
	case resp.StatusCode == http.StatusForbidden:
		return errors.New("接入密钥不对，请重新复制主控机的接入串")
	case resp.StatusCode != http.StatusOK || !r.OK:
		if r.Error != "" {
			return errors.New(r.Error)
		}
		return fmt.Errorf("主控机返回异常（HTTP %d）", resp.StatusCode)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func secretOK(got, want string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
