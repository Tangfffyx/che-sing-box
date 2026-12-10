package main

// 用户密码推导：每个用户只存一个总密钥，某个节点要用的密码按
// "总密钥 + 节点 id + 节点暗码" 现场算出（HMAC-SHA256），再转成协议要求的格式。
// 公式一旦发布就永久不改（一改所有人的密码都会变），由 secret_test.go 锁住结果。

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

const deriveVersion = "che-v1"

const alnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

func deriveRaw(userKey, nodeID, salt string) []byte {
	key, err := base64.StdEncoding.DecodeString(userKey)
	if err != nil || len(key) == 0 {
		key = []byte(userKey)
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(deriveVersion + "|" + nodeID + "|" + salt))
	return m.Sum(nil)
}

func bytesToUUID(b []byte) string {
	u := make([]byte, 16)
	copy(u, b[:16])
	u[6] = (u[6] & 0x0f) | 0x40 // 版本 4
	u[8] = (u[8] & 0x3f) | 0x80 // RFC 4122 变体
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

func bytesToAlnum(b []byte) string {
	s := make([]byte, len(b))
	for i, c := range b {
		s[i] = alnum[int(c)%len(alnum)]
	}
	return string(s)
}

// Cred 是某个用户在某个节点上的凭据
type Cred struct {
	Name     string // sing-box 里的账号名：管理员就是节点 id，其他用户为 用户名@节点id
	UUID     string // vless-reality、tuic
	Password string // anytls、trojan、hysteria2、tuic、mieru、socks；shadowsocks 为 base64 16 字节
}

func accountName(user, nodeID string) string {
	if user == adminName {
		return nodeID
	}
	return user + "@" + nodeID
}

func credFor(u *User, n *Node) Cred { return credForID(u, n, n.ID) }

// credForID 中转节点和源节点共用节点参数（协议、暗码），但用中转 id 推导，密码自然不同
func credForID(u *User, n *Node, id string) Cred {
	raw := deriveRaw(u.Key, id, n.Salt)
	c := Cred{Name: accountName(u.Name, id)}
	switch n.Proto {
	case "vless-reality":
		c.UUID = bytesToUUID(raw[:16])
	case "tuic":
		c.UUID = bytesToUUID(raw[:16])
		c.Password = bytesToAlnum(raw[16:32])
	case "shadowsocks":
		c.Password = base64.StdEncoding.EncodeToString(raw[:16])
	default:
		c.Password = bytesToAlnum(raw[:16])
	}
	return c
}
