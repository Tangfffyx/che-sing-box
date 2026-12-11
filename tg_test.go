package main

// TG Bot：接入串、提醒、指令校验，以及用假 Telegram 跑通整条链路
// （上报 → 提醒 → 新机器通知 → 绑定 → 远程指令 → 刷新 → 失联与作废）。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestJoinString(t *testing.T) {
	j := joinString("abc123", "1.2.3.4", 25888)
	if j != "che://abc123@1.2.3.4:25888" {
		t.Fatal(j)
	}
	if s, a, err := parseJoinString("  " + j + "/ "); err != nil || s != "abc123" || a != "1.2.3.4:25888" {
		t.Errorf("%q %q %v", s, a, err)
	}
	if _, a, err := parseJoinString(joinString("k", "2001:db8::1", 25888)); err != nil || a != "[2001:db8::1]:25888" {
		t.Errorf("IPv6：%q %v", a, err)
	}
	if _, _, err := parseJoinString("sb-tg://k@1.2.3.4:25888"); err == nil || !strings.Contains(err.Error(), "不是 che 的接入串") {
		t.Errorf("旧版接入串应明确提示：%v", err)
	}
	for _, bad := range []string{"che://@1.2.3.4:25888", "che://k@1.2.3.4", "http://k@1.2.3.4:1", "che://k@1.2.3.4:70000"} {
		if _, _, err := parseJoinString(bad); err == nil {
			t.Errorf("%q 应报错", bad)
		}
	}
}

func TestTGReminders(t *testing.T) {
	day := "2026-12-10"
	d := loadTGDataFrom(t)
	d.Bindings = []TGBinding{{TG: 7, Chat: 7, Machine: "m1", User: "hann", UID: "u1"}}
	r := &TGReport{Machine: "m1", Name: "香港", Users: []TGUser{
		{Name: "hann", UID: "u1", Used: 95 * gib / 10, QuotaGB: 10, ExpireAt: "2026-12-13"}, // 95%，3 天后到期
		{Name: "bob", UID: "u2", Status: int(stExpired), ExpireAt: "2026-12-01"},
		{Name: "amy", UID: "u3", Status: int(stManual), QuotaGB: 1, Used: 2 * gib}, // 手动停用：不提醒
	}}
	got := tgReminders(d, 100, r, day)
	keys := map[string]bool{}
	for _, a := range got {
		keys[a.Key] = true
		if strings.Contains(a.Key, "u3") {
			t.Errorf("手动停用的用户不应提醒：%v", a)
		}
	}
	for _, k := range []string{"a:90:m1:u1:2026-12", "a:e:m1:u1:2026-12-13:3", "a:x:m1:u2:2026-12-01", "u:7:m1:u1:90:2026-12", "u:7:m1:u1:e:2026-12-13:3"} {
		if !keys[k] {
			t.Errorf("缺少提醒 %s，实际：%v", k, keys)
		}
	}
	for k := range keys {
		d.Sent[k] = 1
	}
	if again := tgReminders(d, 100, r, day); len(again) != 0 {
		t.Errorf("同一提醒不应重复发：%v", again)
	}
	// 管理员关闭提醒、用户关闭提醒
	d.Sent = map[string]int64{}
	d.AdminMute, d.UserMute[7] = true, true
	if got := tgReminders(d, 100, r, day); len(got) != 0 {
		t.Errorf("都关闭提醒后不应再发：%v", got)
	}
}

func loadTGDataFrom(t *testing.T) *TGData {
	cheDir = t.TempDir()
	return loadTGData()
}

func TestBuildTask(t *testing.T) {
	day := "2026-12-10"
	r := &TGReport{Machine: "m1", Name: "香港"}
	u := &TGUser{Name: "hann", UID: "u1", QuotaGB: 10, ResetDay: 1, ExpireAt: "2026-12-31", Used: gib}
	cases := []struct{ op, in, label string }{
		{"quota", "20", "流量上限 10 GB → 20 GB"},
		{"quota", "0", "流量上限 10 GB → 不限"},
		{"adjust", "-100MB", "修正流量 -100.0 MB"},
		{"expire", "2027/1/5", "到期日 2026-12-31 → 2027-01-05"},
		{"expire", "0", "到期日 2026-12-31 → 永久"},
		{"reset", "32", "重置日 每月 1 号 → 每月月底"},
		{"renew", "3", "续期 3 个月（到期日 2026-12-31 → 2027-03-31）"},
		{"clear", "", "清零流量（当前已用 1.0 GB）"},
	}
	for _, c := range cases {
		task, err := buildTask(c.op, r, u, c.in, day)
		if err != nil || task.Label != c.label {
			t.Errorf("%s %q → %v %v", c.op, c.in, task, err)
		}
	}
	for _, c := range [][2]string{{"quota", "-1"}, {"adjust", "5"}, {"adjust", "0GB"}, {"expire", "2026-13-01"}, {"reset", "30"}, {"renew", "0"}} {
		if _, err := buildTask(c[0], r, u, c[1], day); err == nil {
			t.Errorf("%v 应报错", c)
		}
	}
	// 已过期续期：从今天起算并清零
	u.Status, u.ExpireAt = int(stExpired), "2026-12-01"
	if task, _ := buildTask("renew", r, u, "1", day); !strings.Contains(task.Label, "→ 2027-01-10") || !strings.Contains(task.Label, "清零") {
		t.Errorf("已过期续期：%s", task.Label)
	}
}

// ---------- 假 Telegram ----------

type fakeMsg struct {
	Method string
	Chat   int64
	Msg    int64
	Text   string
	Data   []string // 按钮
}

type fakeTG struct {
	mu      sync.Mutex
	msgs    []fakeMsg
	updates chan tgUpdate
	nextID  int64
}

func newFakeTG(t *testing.T) *fakeTG {
	f := &fakeTG{updates: make(chan tgUpdate, 16), nextID: 1000}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		var p map[string]any
		json.NewDecoder(r.Body).Decode(&p)
		var result any = true
		switch method {
		case "getMe":
			result = map[string]any{"username": "che_test_bot"}
		case "getUpdates":
			var ups []tgUpdate
			select {
			case u := <-f.updates:
				ups = append(ups, u)
			case <-time.After(500 * time.Millisecond):
			}
			if ups == nil {
				ups = []tgUpdate{}
			}
			result = ups
		case "sendMessage", "editMessageText":
			m := fakeMsg{Method: method, Text: p["text"].(string)}
			m.Chat = int64(p["chat_id"].(float64))
			if id, ok := p["message_id"].(float64); ok {
				m.Msg = int64(id)
			}
			if kb, ok := p["reply_markup"].(map[string]any); ok {
				for _, row := range kb["inline_keyboard"].([]any) {
					for _, b := range row.([]any) {
						m.Data = append(m.Data, b.(map[string]any)["callback_data"].(string))
					}
				}
			}
			f.mu.Lock()
			if method == "sendMessage" {
				f.nextID++
				m.Msg = f.nextID
			}
			f.msgs = append(f.msgs, m)
			f.mu.Unlock()
			result = map[string]any{"message_id": m.Msg}
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	}))
	t.Cleanup(srv.Close)
	tgAPIBase = srv.URL
	return f
}

// wait 等到出现满足条件的消息（最多 8 秒），返回它
func (f *fakeTG) wait(t *testing.T, what string, ok func(m fakeMsg) bool) fakeMsg {
	t.Helper()
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		f.mu.Lock()
		for i := len(f.msgs) - 1; i >= 0; i-- {
			if ok(f.msgs[i]) {
				m := f.msgs[i]
				f.msgs = append(f.msgs[:i], f.msgs[i+1:]...)
				f.mu.Unlock()
				return m
			}
		}
		f.mu.Unlock()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t.Fatalf("没等到消息：%s；已有：%+v", what, f.msgs)
	return fakeMsg{}
}

func has(s string) func(m fakeMsg) bool {
	return func(m fakeMsg) bool { return strings.Contains(m.Text, s) }
}

func (f *fakeTG) say(from int64, text string) {
	f.updates <- tgUpdate{UpdateID: time.Now().UnixNano(), Message: &tgMessage{From: tgChat{from}, Chat: tgChat{from}, Text: text}}
}

func (f *fakeTG) click(from, msg int64, data string) {
	u := tgUpdate{UpdateID: time.Now().UnixNano()}
	u.Callback = &struct {
		ID      string     `json:"id"`
		From    tgChat     `json:"from"`
		Data    string     `json:"data"`
		Message *tgMessage `json:"message"`
	}{ID: "cb", From: tgChat{from}, Data: data, Message: &tgMessage{MessageID: msg, Chat: tgChat{from}}}
	f.updates <- u
}

func button(t *testing.T, m fakeMsg, prefix string) string {
	t.Helper()
	for _, d := range m.Data {
		if strings.HasPrefix(d, prefix) {
			return d
		}
	}
	t.Fatalf("没有 %s 按钮：%v", prefix, m.Data)
	return ""
}

func TestTGFlow(t *testing.T) {
	cheDir = t.TempDir()
	today = func() string { return "2026-12-10" }
	f := newFakeTG(t)
	const admin, friend = int64(100), int64(200)

	s := newState()
	hann := newUser("hann")
	hann.QuotaGB, hann.Up, hann.ExpireAt = 10, 95*gib/10, "2027-06-30"
	s.Users = append(s.Users, hann)
	s.TG = TGConfig{Role: "center", Enabled: true, Token: "T", BotName: "che_test_bot", AdminID: admin,
		Port: freePort(t), Secret: randHex(16), MachineID: "m0", MachineName: "香港CN2"}
	if err := saveState(s); err != nil {
		t.Fatal(err)
	}
	cfg := s.TG
	c := newTGCenter(cfg)
	if err := c.start(); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	go runTGAgent(cfg, stop)
	t.Cleanup(func() { close(stop); c.close() })

	// 主控机自己上报：不发"新机器"，但流量 95% 要提醒管理员
	f.wait(t, "流量快用完提醒", func(m fakeMsg) bool { return m.Chat == admin && strings.Contains(m.Text, "流量快用完") })
	// 另一台机器第一次上报：通知管理员
	other := cfg
	other.MachineID, other.MachineName = "m1", "日本东京"
	if err := tgCall(&other, "/api/report", TGReport{Machine: "m1", Name: "日本东京", Users: []TGUser{}}, nil, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	f.wait(t, "新机器通知", has("新机器已接入：日本东京"))
	// 接入密钥不对：拒绝
	bad := cfg
	bad.Secret = "wrong"
	if err := tgCall(&bad, "/api/report", TGReport{Machine: "m9"}, nil, 5*time.Second); err == nil || !strings.Contains(err.Error(), "接入密钥不对") {
		t.Errorf("错误密钥应被拒绝：%v", err)
	}

	// 管理员首页
	f.say(admin, "/start")
	home := f.wait(t, "管理员首页", has("机器列表"))
	if !strings.Contains(home.Text, "香港CN2") || !strings.Contains(home.Text, "日本东京") || !strings.Contains(home.Text, "🟡") {
		t.Errorf("首页内容：%s", home.Text)
	}

	// 拼车用户绑定
	var link struct {
		Link string `json:"link"`
	}
	if err := tgCall(&cfg, "/api/bindlink", TGBindToken{Machine: "m0", User: "hann", UID: hann.UID}, &link, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(link.Link, "https://t.me/che_test_bot?start=") {
		t.Fatal(link.Link)
	}
	f.say(friend, "帮我看看 "+link.Link)
	card := f.wait(t, "绑定成功", func(m fakeMsg) bool { return m.Chat == friend && strings.Contains(m.Text, "绑定成功") })
	if !strings.Contains(card.Text, "▓") || !strings.Contains(card.Text, "95%") {
		t.Errorf("用户卡片：%s", card.Text)
	}
	// 用户点刷新：绑定的机器马上上报后更新原页面
	f.click(friend, card.Msg, "uh")
	f.wait(t, "用户刷新", func(m fakeMsg) bool {
		return m.Chat == friend && m.Method == "editMessageText" && strings.Contains(m.Text, "hann")
	})
	f.say(friend, link.Link) // 一次性链接：再用无效
	f.wait(t, "链接只能用一次", func(m fakeMsg) bool { return m.Chat == friend && strings.Contains(m.Text, "无效或已过期") })

	// 远程停用：确认 → 被控机执行 → 原页面更新为结果
	f.click(admin, home.Msg, "u:m0:"+hann.UID)
	page := f.wait(t, "用户页", func(m fakeMsg) bool { return m.Chat == admin && strings.Contains(m.Text, "重置日") })
	if button(t, page, "rn:") == "" {
		t.Error("应有一键续期按钮")
	}
	// 机器页：admin 排第一
	f.click(admin, home.Msg, "m:m0")
	mp := f.wait(t, "机器页", has("失联提醒"))
	if !strings.HasPrefix(mp.Data[0], "u:m0:") || !strings.Contains(mp.Text, "🟢 admin") {
		t.Errorf("admin 应排在第一个：%s %v", mp.Text, mp.Data)
	}
	f.click(admin, page.Msg, button(t, page, "cf:disable:"))
	confirm := f.wait(t, "确认页", has("操作：停用"))
	f.click(admin, confirm.Msg, button(t, confirm, "ok:"))
	f.wait(t, "执行结果", has("已完成：停用"))
	if st, _ := loadState(); !st.User("hann").Manual {
		t.Error("远程停用没有生效")
	}

	// 输入数值：改流量上限
	f.click(admin, page.Msg, "in:quota:m0:"+hann.UID)
	f.wait(t, "输入提示", has("请发送新的流量上限"))
	f.say(admin, "abc")
	f.wait(t, "输入错误提示", has("请输入整数"))
	f.say(admin, "20")
	confirm = f.wait(t, "确认页", has("流量上限 10 GB → 20 GB"))
	f.click(admin, confirm.Msg, button(t, confirm, "ok:"))
	f.wait(t, "执行结果", has("已完成：流量上限"))
	if st, _ := loadState(); st.User("hann").QuotaGB != 20 {
		t.Error("改流量上限没有生效")
	}

	// 刷新：马上拿到最新数据
	f.click(admin, home.Msg, "r")
	f.wait(t, "刷新后的首页", func(m fakeMsg) bool { return m.Method == "editMessageText" && strings.Contains(m.Text, "机器列表") })

	// 机器上删掉用户：绑定自动解除
	commitState(func(s *State) error { s.Users = s.Users[:1]; return nil })
	agentReport(&cfg)
	c.mu.Lock()
	n := len(c.d.Bindings)
	c.mu.Unlock()
	if n != 0 {
		t.Errorf("用户删除后绑定应自动解除，还剩 %d", n)
	}

	// 失联提醒、指令超时作废
	c.mu.Lock()
	c.d.Tasks = append(c.d.Tasks, &TGTask{ID: "x", Machine: "m1", User: "bob", Label: "停用", Created: time.Now().Unix(), Chat: admin})
	c.mu.Unlock()
	c.monitorOnce(time.Now().Unix() + tgOnlineSecs + 60)
	f.wait(t, "失联提醒", has("机器失联：日本东京"))
	f.wait(t, "指令作废", has("指令已作废"))
}
