package main

// 清单：che 只记"你想要什么"，全部放在 /etc/che/state.json。
// 菜单和后台都会改清单，读、改、写都在系统文件锁里完成，写入先写临时文件再改名。

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

const stateVersion = 1

// cheDir 是 che 的全部数据目录；测试时可改成临时目录
var cheDir = "/etc/che"

func pathState() string    { return filepath.Join(cheDir, "state.json") }
func pathLock() string     { return filepath.Join(cheDir, "state.lock") }
func pathBin() string      { return filepath.Join(cheDir, "bin", "sing-box") }
func pathConfig() string   { return filepath.Join(cheDir, "config.json") }
func pathCerts() string    { return filepath.Join(cheDir, "certs") }
func pathLogs() string     { return filepath.Join(cheDir, "logs") }
func pathSBLog() string    { return filepath.Join(cheDir, "logs", "sing-box.log") }
func pathCache() string    { return filepath.Join(cheDir, "cache.db") }
func pathBackup() string   { return filepath.Join(cheDir, "backup") }
func pathDownload() string { return filepath.Join(cheDir, "download") }
func pathRules() string    { return filepath.Join(cheDir, "rules") }

type State struct {
	Version  int         `json:"version"`
	Server   Server      `json:"server"`
	Nodes    []Node      `json:"nodes"`
	Users    []User      `json:"users"`
	Landings []Landing   `json:"landings,omitempty"` // 落地机（只认对接串，落地标识相同即同一台）
	Relays   []Relay     `json:"relays,omitempty"`   // 全部流量中转：某节点 → 某落地机
	Rules    []SplitRule `json:"rules,omitempty"`    // 按网站分流：网站名单 → 落地机或 WARP（同一名单只能有一个去向）
	Warp     Warp        `json:"warp"`
	TG       TGConfig    `json:"tg"`
}

// Landing 落地机（SOCKS5）
type Landing struct {
	Label  string `json:"label"` // 落地标识，支持中文，如 香港
	Server string `json:"server"`
	Port   int    `json:"port"`
	User   string `json:"user,omitempty"`
	Pass   string `json:"pass,omitempty"`
}

// Relay 全部流量中转节点：和源节点共用端口，用户凭"总密钥 + 中转 id"推导出的密码区分
type Relay struct {
	ID      string `json:"id"`      // 源节点 id-to-落地标识，如 hy2-443-to-香港
	Node    string `json:"node"`    // 源节点 id
	Landing string `json:"landing"` // 落地标识
}

// SplitRule 按网站分流；Landing 为空表示走 WARP
type SplitRule struct {
	File    string `json:"file"` // 网站名单名，如 geosite-netflix
	Landing string `json:"landing,omitempty"`
}

// Warp Cloudflare WARP 免费账号与模式
type Warp struct {
	PrivateKey string   `json:"private_key,omitempty"`
	PeerPublic string   `json:"peer_public,omitempty"`
	Address    []string `json:"address,omitempty"`
	Reserved   []int    `json:"reserved,omitempty"`
	Endpoint   string   `json:"endpoint,omitempty"` // 连接地址 host:port，空为默认
	Global     bool     `json:"global,omitempty"`   // 全部出口流量走 WARP
}

type Server struct {
	APIPort       int    `json:"api_port,omitempty"`        // sing-box 流量统计接口端口（仅本机）
	PublicIP      string `json:"public_ip,omitempty"`       // 上次成功获取的公网 IP（取不到时兜底）
	LatestSingBox string `json:"latest_sing_box,omitempty"` // 后台每天查到的 sing-box 最新版本
	LatestChe     string `json:"latest_che,omitempty"`      // 后台每天查到的脚本（che）最新版本
	CheckedAt     int64  `json:"checked_at,omitempty"`      // 上次查新版本的时间
	RulesAt       int64  `json:"rules_at,omitempty"`        // 上次检查网站名单更新的时间
	Mirror        string `json:"mirror,omitempty"`          // 下载加速地址（加在 GitHub 地址前面），空为直连
	NTP           bool   `json:"ntp,omitempty"`             // 本机时间不准：让 sing-box 开启对时
	TimeAt        int64  `json:"time_at,omitempty"`         // 上次检查本机时间的时间
	SyncedAt      int64  `json:"synced_at,omitempty"`       // 后台上次结算流量、执行规则的时间
	SyncErr       string `json:"sync_err,omitempty"`        // 后台上次结算失败的原因
}

// Node 是一个节点。用户密码不存，由用户总密钥 + 节点 id + 节点暗码现场推导。
type Node struct {
	ID             string `json:"id"`               // 协议前缀-端口，如 anytls-443
	Proto          string `json:"proto"`            // 协议名，如 anytls
	Port           int    `json:"port"`             // 监听端口
	Salt           string `json:"salt"`             // 节点暗码：每次安装随机生成，重装即换新
	SNI            string `json:"sni,omitempty"`    // 伪装域名（TLS 类、Reality）；vless-ws 为托管在 Cloudflare 的域名
	Path           string `json:"path,omitempty"`   // vless-ws 的 WebSocket 路径
	CDN            string `json:"cdn,omitempty"`    // vless-ws 的优选地址（IP 或域名），只影响导出；空为直接用域名
	SSKey          string `json:"ss_key,omitempty"` // SS2022 服务器密钥（base64 16 字节）
	RealityPrivate string `json:"reality_private,omitempty"`
	RealityPublic  string `json:"reality_public,omitempty"`
	ShortID        string `json:"short_id,omitempty"`
	ObfsType       string `json:"obfs_type,omitempty"` // hysteria2 混淆：gecko / salamander / 空
	ObfsPass       string `json:"obfs_pass,omitempty"`
	HopStart       int    `json:"hop_start,omitempty"` // hysteria2 端口跳跃范围，0 表示不跳
	HopEnd         int    `json:"hop_end,omitempty"`
	CreatedAt      string `json:"created_at,omitempty"`
}

type User struct {
	Name      string   `json:"name"`
	UID       string   `json:"uid"`                         // 固定随机 uid，防止删了再建同名用户时 TG 绑定串到新人
	Key       string   `json:"key"`                         // 总密钥（base64 32 字节），重置密钥即换新
	Manual    bool     `json:"manual_disabled,omitempty"`   // 手动停用
	QuotaGB   int64    `json:"quota_gb,omitempty"`          // 流量上限（GB），0 不限
	ResetDay  int      `json:"reset_day,omitempty"`         // 重置日：0 不重置、1～29、32 月底
	LastReset string   `json:"last_reset_period,omitempty"` // 上次重置的账期（YYYY-MM）
	ExpireAt  string   `json:"expire_at,omitempty"`         // 到期日（YYYY-MM-DD），空为永久
	Up        int64    `json:"used_up,omitempty"`           // 已用上行（字节）
	Down      int64    `json:"used_down,omitempty"`         // 已用下行（字节）
	Adjust    int64    `json:"adjust,omitempty"`            // 修正流量（字节，可为负）
	AllNodes  bool     `json:"all_nodes,omitempty"`         // 分配全部节点（含以后新装的）
	Nodes     []string `json:"nodes,omitempty"`             // 指定节点 id
	CreatedAt string   `json:"created_at,omitempty"`
}

const adminName = "admin"

func (s *State) Admin() *User {
	for i := range s.Users {
		if s.Users[i].Name == adminName {
			return &s.Users[i]
		}
	}
	return nil
}

func (s *State) User(name string) *User {
	for i := range s.Users {
		if s.Users[i].Name == name {
			return &s.Users[i]
		}
	}
	return nil
}

func (s *State) Landing(label string) *Landing {
	for i := range s.Landings {
		if s.Landings[i].Label == label {
			return &s.Landings[i]
		}
	}
	return nil
}

func (s *State) Relay(id string) *Relay {
	for i := range s.Relays {
		if s.Relays[i].ID == id {
			return &s.Relays[i]
		}
	}
	return nil
}

func (s *State) Rule(file string) *SplitRule {
	for i := range s.Rules {
		if s.Rules[i].File == file {
			return &s.Rules[i]
		}
	}
	return nil
}

func (s *State) Node(id string) *Node {
	for i := range s.Nodes {
		if s.Nodes[i].ID == id {
			return &s.Nodes[i]
		}
	}
	return nil
}

// SortNodes 按协议顺序、再按端口排序
func (s *State) SortNodes() {
	sort.SliceStable(s.Nodes, func(i, j int) bool {
		a, b := protoIndex(s.Nodes[i].Proto), protoIndex(s.Nodes[j].Proto)
		if a != b {
			return a < b
		}
		return s.Nodes[i].Port < s.Nodes[j].Port
	})
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func randHex(n int) string { return hex.EncodeToString(randBytes(n)) }

func newKey() string { return base64.StdEncoding.EncodeToString(randBytes(32)) }

func newUser(name string) User {
	return User{Name: name, UID: randHex(8), Key: newKey(), CreatedAt: nowText()}
}

func newState() *State {
	s := &State{Version: stateVersion, Users: []User{newUser(adminName)}}
	s.Server.APIPort = pickAPIPort()
	s.Server.Mirror = envMirror // 一键安装时填的加速地址
	return s
}

// pickAPIPort 流量统计接口端口：从 18086 起找一个本机没人用的
func pickAPIPort() int {
	for p := 18086; p < 18186; p++ {
		if portOwner(p, "tcp") == "" {
			return p
		}
	}
	return 18086
}

func stateExists() bool {
	_, err := os.Stat(pathState())
	return err == nil
}

// loadState 读清单；文件不存在时返回一份新的（含管理员）
func loadState() (*State, error) {
	b, err := os.ReadFile(pathState())
	if errors.Is(err, os.ErrNotExist) {
		return newState(), nil
	}
	if err != nil {
		return nil, err
	}
	s := &State{}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, errors.New("清单文件已损坏：" + pathState())
	}
	if s.Admin() == nil {
		s.Users = append([]User{newUser(adminName)}, s.Users...)
	}
	if s.Server.APIPort == 0 {
		s.Server.APIPort = pickAPIPort()
	}
	return s, nil
}

func saveState(s *State) error {
	s.Version = stateVersion
	s.SortNodes()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(pathState(), append(b, '\n'), 0o600)
}

// writeFileAtomic 先写临时文件再改名，断电也不会写坏
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, perm); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// withLock 在系统文件锁内执行 fn（菜单和后台互斥）
func withLock(fn func() error) error {
	if err := os.MkdirAll(cheDir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(pathLock(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

// updateState 锁内读清单 → 修改 → 保存
func updateState(fn func(s *State) error) error {
	return withLock(func() error {
		s, err := loadState()
		if err != nil {
			return err
		}
		if err := fn(s); err != nil {
			return err
		}
		return saveState(s)
	})
}

func nowText() string { return time.Now().In(bizTZ).Format("2006-01-02 15:04:05") }

// 业务时间一律按东八区
var bizTZ = time.FixedZone("CST", 8*3600)
