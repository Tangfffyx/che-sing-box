package main

// 主控机：接收各机上报、Telegram 机器人（长轮询，1～2 秒响应）、提醒、远程指令派发。
// 数据另存 /etc/che/tg.json（只有后台服务读写）。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var tgAPIBase = "https://api.telegram.org"

// TGBinding 拼车用户的 TG 账号绑定到某台机器上的某个用户
type TGBinding struct {
	TG      int64  `json:"tg"`
	Chat    int64  `json:"chat"`
	Machine string `json:"machine"`
	User    string `json:"user"`
	UID     string `json:"uid"`
}

type TGBindToken struct {
	Machine string `json:"machine"`
	User    string `json:"user"`
	UID     string `json:"uid"`
	Expires int64  `json:"expires"`
}

// TGData 主控机数据
type TGData struct {
	Reports     map[string]*TGReport   `json:"reports"`
	Bindings    []TGBinding            `json:"bindings,omitempty"`
	Tokens      map[string]TGBindToken `json:"tokens,omitempty"`
	Tasks       []*TGTask              `json:"tasks,omitempty"`
	Sent        map[string]int64       `json:"sent,omitempty"`         // 已发过的提醒，避免重复
	AdminMute   bool                   `json:"admin_mute,omitempty"`   // 管理员关闭了提醒
	UserMute    map[int64]bool         `json:"user_mute,omitempty"`    // 拼车用户关闭了提醒
	OfflineMute map[string]bool        `json:"offline_mute,omitempty"` // 关闭了某台机器的失联提醒
	Offline     map[string]bool        `json:"offline,omitempty"`      // 已提醒过失联的机器
	Offset      int64                  `json:"offset,omitempty"`       // Telegram 消息读到哪了
}

type tgInput struct {
	Op, Machine, UID string
	Msg              int64
	Expires          int64
}

type tgAlert struct {
	Chat int64
	Text string
	Key  string
}

type tgCenter struct {
	mu         sync.Mutex
	cfg        TGConfig
	d          *TGData
	wake       map[string]chan struct{}
	want       map[string]bool // 等着马上上报的机器
	busy       map[int64]bool  // 正在刷新的聊天（重复点不重复发起）
	inputs     map[int64]*tgInput
	confirms   map[string]*TGTask
	client     *http.Client
	longClient *http.Client
	ln         net.Listener
	stop       chan struct{}
}

func loadTGData() *TGData {
	d := &TGData{}
	if b, err := os.ReadFile(pathTG()); err == nil {
		json.Unmarshal(b, d)
	}
	if d.Reports == nil {
		d.Reports = map[string]*TGReport{}
	}
	if d.Tokens == nil {
		d.Tokens = map[string]TGBindToken{}
	}
	if d.Sent == nil {
		d.Sent = map[string]int64{}
	}
	if d.UserMute == nil {
		d.UserMute = map[int64]bool{}
	}
	if d.OfflineMute == nil {
		d.OfflineMute = map[string]bool{}
	}
	if d.Offline == nil {
		d.Offline = map[string]bool{}
	}
	return d
}

func newTGCenter(cfg TGConfig) *tgCenter {
	return &tgCenter{
		cfg: cfg, d: loadTGData(),
		wake: map[string]chan struct{}{}, want: map[string]bool{}, busy: map[int64]bool{},
		inputs: map[int64]*tgInput{}, confirms: map[string]*TGTask{},
		client:     &http.Client{Timeout: 20 * time.Second},
		longClient: &http.Client{Timeout: 40 * time.Second},
		stop:       make(chan struct{}),
	}
}

// saveLocked 调用方持锁
func (c *tgCenter) saveLocked() {
	b, _ := json.MarshalIndent(c.d, "", "  ")
	if err := writeFileAtomic(pathTG(), b, 0o600); err != nil {
		log.Printf("保存 TG 数据失败：%v", err)
	}
}

// start 开始监听并启动机器人；监听失败返回错误
func (c *tgCenter) start() error {
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(c.cfg.Port))
	if err != nil {
		return err
	}
	c.ln = ln
	go http.Serve(ln, c.handler())
	go c.botLoop()
	go c.monitorLoop()
	return nil
}

// close 停止主控机（测试用）
func (c *tgCenter) close() {
	close(c.stop)
	c.ln.Close()
}

func (c *tgCenter) stopped() bool {
	select {
	case <-c.stop:
		return true
	default:
		return false
	}
}

// ---------- Telegram 接口 ----------

type tgBtn struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

func btn(text, data string) tgBtn { return tgBtn{text, data} }

func (c *tgCenter) api(cl *http.Client, method string, payload, out any) error {
	body, _ := json.Marshal(payload)
	resp, err := cl.Post(tgAPIBase+"/bot"+c.cfg.Token+"/"+method, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return err
	}
	if !r.OK {
		return errors.New(r.Description)
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

func kbMarkup(kb [][]tgBtn) any {
	if kb == nil {
		kb = [][]tgBtn{}
	}
	return map[string]any{"inline_keyboard": kb}
}

func (c *tgCenter) send(chat int64, text string, kb [][]tgBtn) (int64, error) {
	var m struct {
		ID int64 `json:"message_id"`
	}
	err := c.api(c.client, "sendMessage", map[string]any{
		"chat_id": chat, "text": text, "parse_mode": "HTML", "reply_markup": kbMarkup(kb),
		"link_preview_options": map[string]bool{"is_disabled": true},
	}, &m)
	return m.ID, err
}

// show 有原消息就原地更新，没有就发新消息
func (c *tgCenter) show(chat, msg int64, text string, kb [][]tgBtn) {
	if msg != 0 {
		err := c.api(c.client, "editMessageText", map[string]any{
			"chat_id": chat, "message_id": msg, "text": text, "parse_mode": "HTML", "reply_markup": kbMarkup(kb),
			"link_preview_options": map[string]bool{"is_disabled": true},
		}, nil)
		if err == nil || strings.Contains(err.Error(), "not modified") {
			return
		}
	}
	if _, err := c.send(chat, text, kb); err != nil {
		log.Printf("TG 发送消息失败：%v", err)
	}
}

func (c *tgCenter) answer(id, text string) {
	c.api(c.client, "answerCallbackQuery", map[string]any{"callback_query_id": id, "text": text}, nil)
}

func (c *tgCenter) notifyAdmin(text string) error {
	_, err := c.send(c.cfg.AdminID, text, nil)
	return err
}

// ---------- 机器人消息循环 ----------

type tgChat struct {
	ID int64 `json:"id"`
}

type tgMessage struct {
	MessageID int64  `json:"message_id"`
	From      tgChat `json:"from"`
	Chat      tgChat `json:"chat"`
	Text      string `json:"text"`
}

type tgUpdate struct {
	UpdateID int64      `json:"update_id"`
	Message  *tgMessage `json:"message"`
	Callback *struct {
		ID      string     `json:"id"`
		From    tgChat     `json:"from"`
		Data    string     `json:"data"`
		Message *tgMessage `json:"message"`
	} `json:"callback_query"`
}

func (c *tgCenter) botLoop() {
	for !c.stopped() {
		c.mu.Lock()
		offset := c.d.Offset
		c.mu.Unlock()
		var ups []tgUpdate
		err := c.api(c.longClient, "getUpdates", map[string]any{
			"offset": offset, "timeout": 25, "allowed_updates": []string{"message", "callback_query"},
		}, &ups)
		if err != nil {
			time.Sleep(5 * time.Second)
			continue
		}
		for _, u := range ups {
			c.mu.Lock()
			c.d.Offset = u.UpdateID + 1
			c.saveLocked()
			c.mu.Unlock()
			c.safeHandle(u)
		}
	}
}

func (c *tgCenter) safeHandle(u tgUpdate) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("TG 处理消息出错：%v", r)
		}
	}()
	switch {
	case u.Callback != nil && u.Callback.Message != nil:
		cb := u.Callback
		c.onCallback(cb.ID, cb.From.ID, cb.Message.Chat.ID, cb.Message.MessageID, cb.Data)
	case u.Message != nil:
		c.onMessage(u.Message.From.ID, u.Message.Chat.ID, strings.TrimSpace(u.Message.Text))
	}
}

var bindTokenRe = regexp.MustCompile(`(?:start=|/start\s+)([A-Za-z0-9_-]{8,64})`)

func (c *tgCenter) onMessage(from, chat int64, text string) {
	if m := bindTokenRe.FindStringSubmatch(text); m != nil {
		c.bind(from, chat, m[1])
		return
	}
	if from == c.cfg.AdminID {
		c.mu.Lock()
		in := c.inputs[from]
		if in != nil && in.Expires < time.Now().Unix() {
			delete(c.inputs, from)
			in = nil
		}
		c.mu.Unlock()
		if in != nil && !strings.HasPrefix(text, "/") {
			c.onInput(chat, in, text)
			return
		}
		c.mu.Lock()
		delete(c.inputs, from)
		c.mu.Unlock()
		text, kb := c.adminHome("")
		c.show(chat, 0, text, kb)
		return
	}
	text, kb := c.userHome(from, "")
	c.show(chat, 0, text, kb)
}

func (c *tgCenter) bind(from, chat int64, token string) {
	c.mu.Lock()
	t, ok := c.d.Tokens[token]
	delete(c.d.Tokens, token)
	note := ""
	switch {
	case !ok || t.Expires < time.Now().Unix():
		note = "✗ 链接无效或已过期，请向车主重新索要。"
	default:
		dup := false
		for _, b := range c.d.Bindings {
			if b.TG == from && b.Machine == t.Machine && b.UID == t.UID {
				dup = true
			}
		}
		if !dup {
			c.d.Bindings = append(c.d.Bindings, TGBinding{TG: from, Chat: chat, Machine: t.Machine, User: t.User, UID: t.UID})
		}
		name := t.Machine
		if r := c.d.Reports[t.Machine]; r != nil {
			name = r.Name
		}
		note = "✅ 绑定成功：" + esc(name+" / "+t.User)
	}
	c.saveLocked()
	c.mu.Unlock()
	text, kb := c.userHome(from, note)
	c.show(chat, 0, text, kb)
}

// ---------- 显示 ----------

func esc(s string) string { return html.EscapeString(s) }

func nowHM() string { return time.Now().In(bizTZ).Format("01-02 15:04") }

func daysUntil(date, day string) int {
	a, e1 := time.Parse("2006-01-02", date)
	b, e2 := time.Parse("2006-01-02", day)
	if e1 != nil || e2 != nil {
		return 0
	}
	return int(a.Sub(b).Hours() / 24)
}

func usedPct(u *TGUser) int64 {
	if u.QuotaGB <= 0 {
		return 0
	}
	return u.Used * 100 / (u.QuotaGB * gib)
}

// tgUserState 圆点和状态文字：🔴 停用，🟡 快用完 / 快到期，🟢 正常
func tgUserState(u *TGUser, day string) (string, string) {
	if UserStatus(u.Status) != stNormal {
		return "🔴", UserStatus(u.Status).Text()
	}
	if u.QuotaGB > 0 && usedPct(u) >= 90 {
		return "🟡", "快用完"
	}
	if d := daysUntil(u.ExpireAt, day); u.ExpireAt != "" && d >= 1 && d <= 3 {
		return "🟡", "快到期"
	}
	return "🟢", "正常"
}

func quotaText(q int64) string {
	if q <= 0 {
		return "不限"
	}
	return strconv.FormatInt(q, 10) + " GB"
}

func tgResetText(d int) string {
	switch d {
	case 0:
		return "不重置"
	case 32:
		return "每月月底"
	}
	return fmt.Sprintf("每月 %d 号", d)
}

func tgExpireText(date, day string) string {
	if date == "" {
		return "永久"
	}
	switch d := daysUntil(date, day); {
	case d > 0:
		return fmt.Sprintf("%s（还剩 %d 天）", date, d)
	default:
		return date + "（已到期）"
	}
}

// tgCard 用户卡片：标签对齐，流量带进度条
func tgCard(machine string, u *TGUser, day string) string {
	dot, st := tgUserState(u, day)
	row := func(k, v string) string { return pad(k, 8) + v + "\n" }
	var b strings.Builder
	b.WriteString("<b>" + esc(u.Name) + "</b> · " + esc(machine) + "\n<pre>")
	b.WriteString(row("状态", dot+" "+st))
	b.WriteString(row("已用", formatTraffic(u.Used)+" / "+quotaText(u.QuotaGB)))
	if u.QuotaGB > 0 {
		p := usedPct(u)
		n := int(min(p, 100) / 10)
		b.WriteString(row("", strings.Repeat("▓", n)+strings.Repeat("░", 10-n)+fmt.Sprintf(" %d%%", p)))
	}
	b.WriteString(row("重置日", tgResetText(u.ResetDay)))
	b.WriteString(strings.TrimSuffix(row("到期日", tgExpireText(u.ExpireAt, day)), "\n"))
	b.WriteString("</pre>")
	return b.String()
}

func offlineText(secs int64) string {
	switch {
	case secs < 3600:
		return fmt.Sprintf("离线 %d 分钟", secs/60)
	case secs < 86400:
		return fmt.Sprintf("离线 %d 小时", secs/3600)
	}
	return fmt.Sprintf("离线 %d 天", secs/86400)
}

func (c *tgCenter) sortedReports() []*TGReport {
	var rs []*TGReport
	for _, r := range c.d.Reports {
		rs = append(rs, r)
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].Name < rs[j].Name })
	return rs
}

func (r *TGReport) user(uid string) *TGUser {
	for i := range r.Users {
		if r.Users[i].UID == uid {
			return &r.Users[i]
		}
	}
	return nil
}

func online(r *TGReport, now int64) bool { return now-r.At <= tgOnlineSecs }

func withNote(text, note string) string {
	if note == "" {
		return text
	}
	return note + "\n\n" + text
}

// adminHome 机器列表
func (c *tgCenter) adminHome(note string) (string, [][]tgBtn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now, day := time.Now().Unix(), today()
	bottom := []tgBtn{btn("🔄 刷新", "r"), btn("🔔 提醒设置", "an")}
	rs := c.sortedReports()
	if len(rs) == 0 {
		return withNote("还没有机器上报数据，稍后点「刷新」查看。", note), [][]tgBtn{bottom}
	}
	w := 0
	for _, r := range rs {
		w = max(w, displayWidth(r.Name))
	}
	var b strings.Builder
	b.WriteString("<b>机器列表</b>\n<pre>")
	var kb [][]tgBtn
	var row []tgBtn
	for i, r := range rs {
		yellow, stopped := 0, 0
		for j := range r.Users {
			switch dot, _ := tgUserState(&r.Users[j], day); {
			case UserStatus(r.Users[j].Status) == stQuota || UserStatus(r.Users[j].Status) == stExpired:
				stopped++
			case dot == "🟡":
				yellow++
			}
		}
		dot, extra := "🟢", ""
		if yellow+stopped > 0 {
			dot = "🟡"
		}
		if yellow > 0 {
			extra += fmt.Sprintf(" · %d 人快用完或快到期", yellow)
		}
		if stopped > 0 {
			extra += fmt.Sprintf(" · %d 人已停用", stopped)
		}
		if !online(r, now) {
			dot, extra = "🔴", " · "+offlineText(now-r.At)
		}
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(dot + " " + esc(pad(r.Name, w+2)) + fmt.Sprintf("%d 人", len(r.Users)) + extra)
		row = append(row, btn(r.Name, "m:"+r.Machine))
		if len(row) == 2 {
			kb, row = append(kb, row), nil
		}
	}
	if row != nil {
		kb = append(kb, row)
	}
	b.WriteString("</pre>\n更新于 " + nowHM())
	return withNote(b.String(), note), append(kb, bottom)
}

// machinePage 某台机器的用户列表
func (c *tgCenter) machinePage(mid, note string) (string, [][]tgBtn) {
	c.mu.Lock()
	r := c.d.Reports[mid]
	if r == nil {
		c.mu.Unlock()
		return c.adminHome("该机器已不存在。")
	}
	defer c.mu.Unlock()
	now, day := time.Now().Unix(), today()
	state := "🟢 在线"
	if !online(r, now) {
		state = "🔴 " + offlineText(now-r.At)
	}
	mute := c.d.OfflineMute[mid]
	var b strings.Builder
	b.WriteString("<b>" + esc(r.Name) + "</b>  " + state + "\n失联提醒：")
	if mute {
		b.WriteString("已关闭\n")
	} else {
		b.WriteString("已开启\n")
	}
	var kb [][]tgBtn
	if len(r.Users) == 0 {
		b.WriteString("\n暂无用户")
	} else {
		w := 0
		for _, u := range r.Users {
			w = max(w, displayWidth(u.Name))
		}
		b.WriteString("<pre>")
		var row []tgBtn
		for i := range r.Users {
			u := &r.Users[i]
			dot, st := tgUserState(u, day)
			info := formatTraffic(u.Used) + " / " + quotaText(u.QuotaGB)
			if dot == "🔴" {
				info = st
			}
			if i > 0 {
				b.WriteString("\n")
			}
			b.WriteString(dot + " " + esc(pad(u.Name, w+2)) + info)
			row = append(row, btn(u.Name, "u:"+mid+":"+u.UID))
			if len(row) == 2 {
				kb, row = append(kb, row), nil
			}
		}
		if row != nil {
			kb = append(kb, row)
		}
		b.WriteString("</pre>")
	}
	if mute {
		kb = append(kb, []tgBtn{btn("🔔 开启失联提醒", "om:"+mid)})
	} else {
		kb = append(kb, []tgBtn{btn("🔕 关闭失联提醒", "om:"+mid)})
	}
	if !online(r, now) {
		kb = append(kb, []tgBtn{btn("🗑 移除本机", "rv:"+mid)})
	}
	kb = append(kb, []tgBtn{btn("« 返回", "h")})
	return withNote(b.String(), note), kb
}

// userPage 管理员看某个用户
func (c *tgCenter) userPage(mid, uid, note string) (string, [][]tgBtn) {
	c.mu.Lock()
	r := c.d.Reports[mid]
	var u *TGUser
	if r != nil {
		u = r.user(uid)
	}
	if u == nil {
		c.mu.Unlock()
		return c.machinePage(mid, "该用户已不存在。")
	}
	text := tgCard(r.Name, u, today())
	ref := mid + ":" + uid
	toggle := btn("⏸ 停用", "cf:disable:"+ref)
	if UserStatus(u.Status) == stManual {
		toggle = btn("▶️ 启用", "cf:enable:"+ref)
	}
	c.mu.Unlock()
	kb := [][]tgBtn{
		{btn("一键续期", "rn:"+ref), btn("改流量上限", "in:quota:"+ref)},
		{btn("修正流量", "in:adjust:"+ref), btn("改到期日", "in:expire:"+ref)},
		{btn("改重置日", "in:reset:"+ref), btn("清零流量", "cf:clear:"+ref)},
		{toggle},
		{btn("« 返回", "m:"+mid)},
	}
	return withNote(text, note), kb
}

// lookup 取机器名和用户（调用方持锁）
func (c *tgCenter) lookup(mid, uid string) (*TGReport, *TGUser) {
	r := c.d.Reports[mid]
	if r == nil {
		return nil, nil
	}
	return r, r.user(uid)
}

func (c *tgCenter) renewPage(mid, uid string) (string, [][]tgBtn) {
	c.mu.Lock()
	r, u := c.lookup(mid, uid)
	if u == nil {
		c.mu.Unlock()
		return c.machinePage(mid, "该用户已不存在。")
	}
	if u.ExpireAt == "" {
		c.mu.Unlock()
		return c.userPage(mid, uid, "永久用户无需续期。")
	}
	text := "<b>一键续期</b> · " + esc(u.Name) + " · " + esc(r.Name) + "\n当前到期日：" + u.ExpireAt
	if UserStatus(u.Status) == stExpired {
		text += "\n已到期：从今天起算，并清零流量。"
	}
	c.mu.Unlock()
	ref := mid + ":" + uid
	return text, [][]tgBtn{
		{btn("一个月", "rm:1:"+ref), btn("一季度", "rm:3:"+ref)},
		{btn("自定义月数", "in:renew:"+ref)},
		{btn("« 返回", "u:"+ref)},
	}
}

var inputPrompts = map[string]string{
	"quota":  "请发送新的流量上限（GB，0 表示不限）\n折算成单向流量填入：双向 800G 填 400，单向 500G 填 500",
	"adjust": "请发送修正流量（带单位 MB/GB/TB）\n在已用流量上增加或减少：5GB 表示增加 5GB，-100MB 表示减少 100MB",
	"expire": "请发送新的到期日（YYYY-MM-DD，0 表示永久）",
	"reset":  "请发送新的重置日（0 不重置 · 1-29 指定日期 · 32 月底）",
	"renew":  "请发送续期月数",
}

// buildTask 根据操作和输入生成待确认的指令；输入不合法返回错误提示
func buildTask(op string, r *TGReport, u *TGUser, input string, day string) (*TGTask, error) {
	t := &TGTask{Machine: r.Machine, User: u.Name, UID: u.UID, Op: op}
	input = strings.TrimSpace(input)
	switch op {
	case "quota":
		n, err := strconv.ParseInt(input, 10, 64)
		if err != nil || n < 0 {
			return nil, errors.New("请输入整数，0 表示不限。")
		}
		t.Num, t.Label = n, "流量上限 "+quotaText(u.QuotaGB)+" → "+quotaText(n)
	case "adjust":
		b, ok := parseTraffic(input)
		if !ok || b == 0 {
			return nil, errors.New("输入无效（示例：5GB、-100MB）。")
		}
		sign := "+"
		if b < 0 {
			sign = "-"
		}
		t.Num, t.Label = b, "修正流量 "+sign+formatTraffic(abs64(b))
	case "expire":
		d := ""
		if input != "0" {
			var ok bool
			if d, ok = normalizeDate(input); !ok {
				return nil, errors.New("日期不合法（示例：2026-12-05，0 表示永久）。")
			}
		}
		t.Text, t.Label = d, "到期日 "+expireText(u.ExpireAt)+" → "+expireText(d)
	case "reset":
		n, err := strconv.Atoi(input)
		if err != nil || !(n == 0 || n == 32 || (n >= 1 && n <= 29)) {
			return nil, errors.New("请输入 0、1-29 或 32。")
		}
		t.Num, t.Label = int64(n), "重置日 "+tgResetText(u.ResetDay)+" → "+tgResetText(n)
	case "renew":
		n, err := strconv.Atoi(input)
		if err != nil || n < 1 || n > 1200 {
			return nil, errors.New("请输入正整数。")
		}
		if u.ExpireAt == "" {
			return nil, errors.New("永久用户无需续期。")
		}
		base := u.ExpireAt
		if UserStatus(u.Status) == stExpired {
			base = day
		}
		to, _ := addMonths(base, n)
		t.Num, t.Label = int64(n), fmt.Sprintf("续期 %d 个月（到期日 %s → %s）", n, u.ExpireAt, to)
		if UserStatus(u.Status) == stExpired {
			t.Label += "，并清零流量"
		}
	case "clear":
		t.Label = "清零流量（当前已用 " + formatTraffic(u.Used) + "）"
	case "disable":
		t.Label = "停用"
	case "enable":
		t.Label = "启用"
	default:
		return nil, errors.New("未知操作")
	}
	return t, nil
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// confirmPage 展示待确认的指令
func (c *tgCenter) confirmPage(t *TGTask) (string, [][]tgBtn) {
	c.mu.Lock()
	id := randHex(4)
	t.Created = time.Now().Unix()
	c.confirms[id] = t
	name := t.Machine
	if r := c.d.Reports[t.Machine]; r != nil {
		name = r.Name
	}
	c.mu.Unlock()
	text := "<b>请确认</b>\n机器：" + esc(name) + "\n用户：" + esc(t.User) + "\n操作：" + esc(t.Label)
	return text, [][]tgBtn{{btn("✅ 确认", "ok:"+id), btn("✖ 取消", "u:"+t.Machine+":"+t.UID)}}
}

func (c *tgCenter) onInput(chat int64, in *tgInput, text string) {
	c.mu.Lock()
	r, u := c.lookup(in.Machine, in.UID)
	c.mu.Unlock()
	if u == nil {
		c.mu.Lock()
		delete(c.inputs, c.cfg.AdminID)
		c.mu.Unlock()
		t, kb := c.machinePage(in.Machine, "该用户已不存在。")
		c.show(chat, in.Msg, t, kb)
		return
	}
	t, err := buildTask(in.Op, r, u, text, today())
	if err != nil {
		c.show(chat, in.Msg, "✗ "+esc(err.Error())+"\n\n"+esc(inputPrompts[in.Op]),
			[][]tgBtn{{btn("✖ 取消", "u:"+in.Machine+":"+in.UID)}})
		return
	}
	c.mu.Lock()
	delete(c.inputs, c.cfg.AdminID)
	c.mu.Unlock()
	page, kb := c.confirmPage(t)
	c.show(chat, in.Msg, page, kb)
}

// ---------- 按钮 ----------

func (c *tgCenter) onCallback(id string, from, chat, msg int64, data string) {
	if from != c.cfg.AdminID {
		c.answer(id, "")
		c.onUserCallback(from, chat, msg, data)
		return
	}
	c.mu.Lock()
	delete(c.inputs, from)
	c.mu.Unlock()
	parts := strings.Split(data, ":")
	arg := func(i int) string {
		if i < len(parts) {
			return parts[i]
		}
		return ""
	}
	var text string
	var kb [][]tgBtn
	switch parts[0] {
	case "h":
		text, kb = c.adminHome("")
	case "r":
		c.answer(id, "正在刷新…")
		c.mu.Lock()
		var ids []string
		for mid := range c.d.Reports {
			ids = append(ids, mid)
		}
		c.mu.Unlock()
		go c.refresh(chat, ids, func() {
			text, kb := c.adminHome("")
			c.show(chat, msg, text, kb)
		})
		return
	case "an", "ant":
		c.mu.Lock()
		if parts[0] == "ant" {
			c.d.AdminMute = !c.d.AdminMute
			c.saveLocked()
		}
		mute := c.d.AdminMute
		c.mu.Unlock()
		text = "<b>提醒设置</b>\n开启后，用户流量用到 90%、3 天内到期、超流量或到期停用、机器失联时提醒你。\n\n当前："
		toggle := btn("🔕 关闭提醒", "ant")
		if mute {
			text += "已关闭"
			toggle = btn("🔔 开启提醒", "ant")
		} else {
			text += "已开启"
		}
		kb = [][]tgBtn{{toggle}, {btn("« 返回", "h")}}
	case "m":
		text, kb = c.machinePage(arg(1), "")
	case "om":
		c.mu.Lock()
		c.d.OfflineMute[arg(1)] = !c.d.OfflineMute[arg(1)]
		if !c.d.OfflineMute[arg(1)] {
			delete(c.d.OfflineMute, arg(1))
		}
		c.saveLocked()
		c.mu.Unlock()
		text, kb = c.machinePage(arg(1), "")
	case "rv":
		c.mu.Lock()
		name := arg(1)
		if r := c.d.Reports[arg(1)]; r != nil {
			name = r.Name
		}
		c.mu.Unlock()
		text = "确定移除 <b>" + esc(name) + "</b>？\n该机器上的用户绑定会一并解除；机器重新上线后会再次出现。"
		kb = [][]tgBtn{{btn("🗑 确认移除", "rvok:"+arg(1)), btn("✖ 取消", "m:"+arg(1))}}
	case "rvok":
		c.removeMachine(arg(1))
		text, kb = c.adminHome("✅ 已移除。")
	case "u":
		text, kb = c.userPage(arg(1), arg(2), "")
	case "rn":
		text, kb = c.renewPage(arg(1), arg(2))
	case "rm", "in", "cf":
		op, mid, uid := arg(1), arg(2), arg(3)
		if parts[0] == "rm" {
			op = "renew"
		}
		c.mu.Lock()
		r, u := c.lookup(mid, uid)
		c.mu.Unlock()
		if u == nil {
			text, kb = c.machinePage(mid, "该用户已不存在。")
			break
		}
		if parts[0] == "in" {
			c.mu.Lock()
			c.inputs[from] = &tgInput{Op: op, Machine: mid, UID: uid, Msg: msg, Expires: time.Now().Unix() + tgTaskSecs}
			c.mu.Unlock()
			text = "<b>" + esc(u.Name) + "</b> · " + esc(r.Name) + "\n\n" + esc(inputPrompts[op])
			kb = [][]tgBtn{{btn("✖ 取消", "u:"+mid+":"+uid)}}
			break
		}
		input := ""
		if parts[0] == "rm" {
			input = arg(1)
		}
		t, err := buildTask(op, r, u, input, today())
		if err != nil {
			text, kb = c.userPage(mid, uid, "✗ "+esc(err.Error()))
			break
		}
		text, kb = c.confirmPage(t)
	case "ok":
		text, kb = c.dispatch(arg(1), chat, msg)
	default:
		text, kb = c.adminHome("")
	}
	c.answer(id, "")
	c.show(chat, msg, text, kb)
}

// dispatch 确认后把指令交给机器
func (c *tgCenter) dispatch(cid string, chat, msg int64) (string, [][]tgBtn) {
	c.mu.Lock()
	t := c.confirms[cid]
	delete(c.confirms, cid)
	if t == nil || time.Now().Unix()-t.Created > tgTaskSecs {
		c.mu.Unlock()
		return c.adminHome("该确认已失效，请重新操作。")
	}
	t.ID, t.Created, t.Chat, t.Msg = randHex(6), time.Now().Unix(), chat, msg
	c.d.Tasks = append(c.d.Tasks, t)
	c.saveLocked()
	c.signalLocked(t.Machine)
	name := t.Machine
	if r := c.d.Reports[t.Machine]; r != nil {
		name = r.Name
	}
	c.mu.Unlock()
	return "⏳ 已发给 " + esc(name) + "，等待执行…\n" + esc(t.User) + "：" + esc(t.Label),
		[][]tgBtn{{btn("« 返回", "u:"+t.Machine+":"+t.UID)}}
}

func (c *tgCenter) removeMachine(mid string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.d.Reports, mid)
	delete(c.d.Offline, mid)
	delete(c.d.OfflineMute, mid)
	keep := c.d.Bindings[:0]
	for _, b := range c.d.Bindings {
		if b.Machine != mid {
			keep = append(keep, b)
		}
	}
	c.d.Bindings = keep
	tasks := c.d.Tasks[:0]
	for _, t := range c.d.Tasks {
		if t.Machine != mid {
			tasks = append(tasks, t)
		}
	}
	c.d.Tasks = tasks
	c.saveLocked()
}

// refresh 让指定机器马上上报，最多等 3 秒再显示。
// 同一个聊天正在刷新时重复点不重复发起；10 秒内刚报过的机器不再叫它上报。
func (c *tgCenter) refresh(chat int64, ids []string, render func()) {
	c.mu.Lock()
	if c.busy[chat] {
		c.mu.Unlock()
		return
	}
	c.busy[chat] = true
	start := time.Now().Unix()
	var wait []string
	for _, id := range ids {
		if r := c.d.Reports[id]; r != nil && online(r, start) && start-r.At >= 10 {
			wait = append(wait, id)
			c.want[id] = true
			c.signalLocked(id)
		}
	}
	c.mu.Unlock()
	for deadline := time.Now().Add(3 * time.Second); len(wait) > 0 && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		c.mu.Lock()
		done := true
		for _, id := range wait {
			if r := c.d.Reports[id]; r != nil && r.At < start {
				done = false
			}
		}
		c.mu.Unlock()
		if done {
			break
		}
	}
	c.mu.Lock()
	delete(c.busy, chat)
	c.mu.Unlock()
	render()
}

// ---------- 拼车用户 ----------

func (c *tgCenter) myBindings(tg int64) []TGBinding {
	var res []TGBinding
	for _, b := range c.d.Bindings {
		if b.TG == tg {
			res = append(res, b)
		}
	}
	return res
}

func (c *tgCenter) userHome(tg int64, note string) (string, [][]tgBtn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	bs := c.myBindings(tg)
	if len(bs) == 0 {
		return withNote("你还没有绑定。\n请向车主索要查流量链接，点开或把整条链接发到这里即可绑定。", note), nil
	}
	day := today()
	var parts []string
	for _, b := range bs {
		r := c.d.Reports[b.Machine]
		var u *TGUser
		if r != nil {
			u = r.user(b.UID)
		}
		if u == nil {
			parts = append(parts, "<b>"+esc(b.User)+"</b>\n暂无数据")
			continue
		}
		parts = append(parts, tgCard(r.Name, u, day))
	}
	text := strings.Join(parts, "\n\n") + "\n更新于 " + nowHM()
	return withNote(text, note), [][]tgBtn{
		{btn("🔄 刷新", "uh"), btn("🔔 提醒设置", "us")},
		{btn("解除绑定", "ub")},
	}
}

func (c *tgCenter) onUserCallback(from, chat, msg int64, data string) {
	var text string
	var kb [][]tgBtn
	parts := strings.Split(data, ":")
	switch parts[0] {
	case "uh":
		c.mu.Lock()
		var ids []string
		for _, b := range c.myBindings(from) {
			ids = append(ids, b.Machine)
		}
		c.mu.Unlock()
		go c.refresh(chat, ids, func() {
			text, kb := c.userHome(from, "")
			c.show(chat, msg, text, kb)
		})
		return
	case "us", "ust":
		c.mu.Lock()
		if parts[0] == "ust" {
			c.d.UserMute[from] = !c.d.UserMute[from]
			if !c.d.UserMute[from] {
				delete(c.d.UserMute, from)
			}
			c.saveLocked()
		}
		mute := c.d.UserMute[from]
		c.mu.Unlock()
		text = "<b>提醒设置</b>\n开启后，流量用到 90%、3 天内到期、超流量或到期停用时提醒你。\n\n当前："
		toggle := btn("🔕 关闭提醒", "ust")
		if mute {
			text += "已关闭"
			toggle = btn("🔔 开启提醒", "ust")
		} else {
			text += "已开启"
		}
		kb = [][]tgBtn{{toggle}, {btn("« 返回", "uh")}}
	case "ub":
		c.mu.Lock()
		bs := c.myBindings(from)
		for i, b := range bs {
			name := b.Machine
			if r := c.d.Reports[b.Machine]; r != nil {
				name = r.Name
			}
			kb = append(kb, []tgBtn{btn(name+" / "+b.User, "ubx:"+strconv.Itoa(i))})
		}
		c.mu.Unlock()
		text = "选择要解除绑定的机器："
		kb = append(kb, []tgBtn{btn("« 返回", "uh")})
	case "ubx", "ubok":
		i, _ := strconv.Atoi(parts[len(parts)-1])
		c.mu.Lock()
		bs := c.myBindings(from)
		if i < 0 || i >= len(bs) {
			c.mu.Unlock()
			text, kb = c.userHome(from, "")
			break
		}
		b := bs[i]
		name := b.Machine
		if r := c.d.Reports[b.Machine]; r != nil {
			name = r.Name
		}
		if parts[0] == "ubx" {
			c.mu.Unlock()
			text = "确定从 <b>" + esc(name) + "</b> 解除绑定？"
			kb = [][]tgBtn{{btn("确认解除", "ubok:"+parts[1]), btn("✖ 取消", "ub")}}
			break
		}
		keep := c.d.Bindings[:0]
		for _, x := range c.d.Bindings {
			if x != b {
				keep = append(keep, x)
			}
		}
		c.d.Bindings = keep
		c.saveLocked()
		c.mu.Unlock()
		text, kb = c.userHome(from, "✅ 已从 "+esc(name)+" 解除绑定。")
	default:
		text, kb = c.userHome(from, "")
	}
	c.show(chat, msg, text, kb)
}

// ---------- 提醒 ----------

// tgReminders 根据一台机器的上报算出要发的提醒（已发过的跳过）
func tgReminders(d *TGData, adminID int64, r *TGReport, day string) []tgAlert {
	var out []tgAlert
	add := func(chat int64, key, text string) {
		if _, sent := d.Sent[key]; !sent {
			out = append(out, tgAlert{chat, text, key})
		}
	}
	for i := range r.Users {
		u := &r.Users[i]
		st := UserStatus(u.Status)
		if st == stManual {
			continue
		}
		period := u.LastReset
		if period == "" {
			period = day[:7]
		}
		pct := usedPct(u)
		days := daysUntil(u.ExpireAt, day)
		soon := u.ExpireAt != "" && days >= 1 && days <= 3
		title := esc(r.Name + " / " + u.Name)
		base := r.Machine + ":" + u.UID
		if !d.AdminMute {
			switch {
			case st == stQuota:
				add(adminID, "a:q:"+base+":"+period, "⚠️ 超流量停用："+title+"\n已用流量达到流量上限，已自动停用。")
			case st == stExpired:
				add(adminID, "a:x:"+base+":"+u.ExpireAt, "🔴 已到期停用："+title+"\n到期日 "+u.ExpireAt+"，已自动停用。")
			default:
				if u.QuotaGB > 0 && pct >= 90 {
					add(adminID, "a:90:"+base+":"+period, fmt.Sprintf("📊 流量快用完：%s\n已用 %d%%（%s / %s）。", title, pct, formatTraffic(u.Used), quotaText(u.QuotaGB)))
				}
				if soon && (days == 3 || days == 1) {
					add(adminID, fmt.Sprintf("a:e:%s:%s:%d", base, u.ExpireAt, days), fmt.Sprintf("⏰ 即将到期：%s\n还剩 %d 天（到期日 %s）。", title, days, u.ExpireAt))
				}
			}
		}
		for _, b := range d.Bindings {
			if b.Machine != r.Machine || b.UID != u.UID || d.UserMute[b.TG] {
				continue
			}
			ub := fmt.Sprintf("u:%d:%s", b.TG, base)
			switch {
			case st == stQuota:
				add(b.Chat, ub+":q:"+period, "🔴 "+title+"\n流量已用完，已暂停使用。")
			case st == stExpired:
				add(b.Chat, ub+":x:"+u.ExpireAt, "🔴 "+title+"\n已到期，已暂停使用。")
			default:
				if u.QuotaGB > 0 && pct >= 90 {
					add(b.Chat, ub+":90:"+period, fmt.Sprintf("📊 %s\n流量已用 %d%%，请留意。", title, pct))
				}
				if soon {
					add(b.Chat, fmt.Sprintf("%s:e:%s:%d", ub, u.ExpireAt, days), fmt.Sprintf("⏰ %s\n还剩 %d 天到期（到期日 %s）。", title, days, u.ExpireAt))
				}
			}
		}
	}
	return out
}

// deliver 发提醒，发成功的才记下（下次不再发）
func (c *tgCenter) deliver(alerts []tgAlert) {
	if len(alerts) == 0 {
		return
	}
	var ok []string
	for _, a := range alerts {
		if _, err := c.send(a.Chat, a.Text, nil); err == nil {
			ok = append(ok, a.Key)
		}
	}
	c.mu.Lock()
	now := time.Now().Unix()
	for _, k := range ok {
		c.d.Sent[k] = now
	}
	c.saveLocked()
	c.mu.Unlock()
}

// monitorLoop 每 30 秒：检查机器失联、作废超时的指令、清理过期数据
func (c *tgCenter) monitorLoop() {
	for !c.stopped() {
		time.Sleep(30 * time.Second)
		c.monitorOnce(time.Now().Unix())
	}
}

func (c *tgCenter) monitorOnce(now int64) {
	var msgs []string
	type expired struct {
		chat, msg int64
		text      string
	}
	var gone []expired
	c.mu.Lock()
	for id, r := range c.d.Reports {
		if !online(r, now) && !c.d.Offline[id] {
			c.d.Offline[id] = true
			if !c.d.AdminMute && !c.d.OfflineMute[id] {
				msgs = append(msgs, "🔴 机器失联："+esc(r.Name)+"\n已超过 15 分钟没有上报。")
			}
		}
	}
	tasks := c.d.Tasks[:0]
	for _, t := range c.d.Tasks {
		if now-t.Created <= tgTaskSecs {
			tasks = append(tasks, t)
			continue
		}
		name := t.Machine
		if r := c.d.Reports[t.Machine]; r != nil {
			name = r.Name
		}
		gone = append(gone, expired{t.Chat, t.Msg, "⌛ 指令已作废：" + esc(name+" / "+t.User+" "+t.Label) + "\n10 分钟内没有收到执行结果（机器可能已离线）。"})
	}
	c.d.Tasks = tasks
	for k, t := range c.d.Tokens {
		if t.Expires < now {
			delete(c.d.Tokens, k)
		}
	}
	for k, at := range c.d.Sent {
		if now-at > 90*86400 {
			delete(c.d.Sent, k)
		}
	}
	for id, cf := range c.confirms {
		if now-cf.Created > tgTaskSecs {
			delete(c.confirms, id)
		}
	}
	c.saveLocked()
	c.mu.Unlock()
	for _, m := range msgs {
		c.notifyAdmin(m)
	}
	for _, g := range gone {
		c.send(g.chat, g.text, nil)
	}
}

// ---------- 和被控机通信 ----------

func (c *tgCenter) signalLocked(mid string) {
	ch := c.wake[mid]
	if ch == nil {
		ch = make(chan struct{}, 1)
		c.wake[mid] = ch
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func writeOK(w http.ResponseWriter, v map[string]any) {
	if v == nil {
		v = map[string]any{}
	}
	v["ok"] = true
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
}

func (c *tgCenter) handler() http.Handler {
	mux := http.NewServeMux()
	route := func(path string, fn func(w http.ResponseWriter, r *http.Request, body []byte)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				writeErr(w, http.StatusMethodNotAllowed, "method")
				return
			}
			if !secretOK(r.Header.Get(tgSecretHdr), c.cfg.Secret) {
				writeErr(w, http.StatusForbidden, "接入密钥不对")
				return
			}
			var buf bytes.Buffer
			if _, err := buf.ReadFrom(http.MaxBytesReader(w, r.Body, 4<<20)); err != nil {
				writeErr(w, http.StatusBadRequest, "数据太大")
				return
			}
			fn(w, r, buf.Bytes())
		})
	}
	route("/api/report", c.apiReport)
	route("/api/poll", c.apiPoll)
	route("/api/result", c.apiResult)
	route("/api/bindlink", c.apiBindLink)
	route("/api/test", c.apiTest)
	return mux
}

func (c *tgCenter) apiReport(w http.ResponseWriter, _ *http.Request, body []byte) {
	var rep TGReport
	if err := json.Unmarshal(body, &rep); err != nil || rep.Machine == "" {
		writeErr(w, http.StatusBadRequest, "上报数据不对")
		return
	}
	now := time.Now().Unix()
	rep.At = now
	if rep.Users == nil {
		rep.Users = []TGUser{}
	}
	c.mu.Lock()
	isNew := c.d.Reports[rep.Machine] == nil && rep.Machine != c.cfg.MachineID
	back := c.d.Offline[rep.Machine] && !c.d.AdminMute && !c.d.OfflineMute[rep.Machine]
	delete(c.d.Offline, rep.Machine)
	delete(c.want, rep.Machine)
	c.d.Reports[rep.Machine] = &rep
	// 机器上删掉的用户：绑定自动解除
	keep := c.d.Bindings[:0]
	for _, b := range c.d.Bindings {
		if b.Machine != rep.Machine || rep.user(b.UID) != nil {
			keep = append(keep, b)
		}
	}
	c.d.Bindings = keep
	alerts := tgReminders(c.d, c.cfg.AdminID, &rep, today())
	c.saveLocked()
	c.mu.Unlock()
	writeOK(w, nil)
	go func() {
		if isNew {
			c.notifyAdmin("🆕 新机器已接入：" + esc(rep.Name))
		}
		if back {
			c.notifyAdmin("🟢 机器恢复在线：" + esc(rep.Name))
		}
		c.deliver(alerts)
	}()
}

func (c *tgCenter) apiPoll(w http.ResponseWriter, r *http.Request, body []byte) {
	var in struct {
		Machine string `json:"machine"`
	}
	json.Unmarshal(body, &in)
	if in.Machine == "" {
		writeErr(w, http.StatusBadRequest, "缺少机器编号")
		return
	}
	take := func() ([]TGTask, bool) {
		var ts []TGTask
		for _, t := range c.d.Tasks {
			if t.Machine == in.Machine && !t.Sent {
				t.Sent = true
				ts = append(ts, *t)
			}
		}
		refresh := c.want[in.Machine]
		delete(c.want, in.Machine)
		if len(ts) > 0 {
			c.saveLocked()
		}
		return ts, refresh
	}
	c.mu.Lock()
	ts, refresh := take()
	if len(ts) == 0 && !refresh {
		ch := c.wake[in.Machine]
		if ch == nil {
			ch = make(chan struct{}, 1)
			c.wake[in.Machine] = ch
		}
		c.mu.Unlock()
		select {
		case <-ch:
		case <-time.After(25 * time.Second):
		case <-r.Context().Done():
			return
		}
		c.mu.Lock()
		ts, refresh = take()
	}
	c.mu.Unlock()
	if ts == nil {
		ts = []TGTask{}
	}
	writeOK(w, map[string]any{"tasks": ts, "refresh": refresh})
}

func (c *tgCenter) apiResult(w http.ResponseWriter, _ *http.Request, body []byte) {
	var in struct {
		Machine string `json:"machine"`
		ID      string `json:"id"`
		Error   string `json:"error"`
	}
	json.Unmarshal(body, &in)
	c.mu.Lock()
	var t *TGTask
	tasks := c.d.Tasks[:0]
	for _, x := range c.d.Tasks {
		if x.ID == in.ID && x.Machine == in.Machine {
			t = x
			continue
		}
		tasks = append(tasks, x)
	}
	c.d.Tasks = tasks
	c.saveLocked()
	c.mu.Unlock()
	writeOK(w, nil)
	if t == nil || t.Chat == 0 {
		return
	}
	note := "✅ 已完成：" + esc(t.Label)
	if in.Error != "" {
		note = "✗ 执行失败：" + esc(in.Error)
	}
	text, kb := c.userPage(t.Machine, t.UID, note)
	go c.show(t.Chat, t.Msg, text, kb)
}

func (c *tgCenter) apiBindLink(w http.ResponseWriter, _ *http.Request, body []byte) {
	var in TGBindToken
	if err := json.Unmarshal(body, &in); err != nil || in.Machine == "" || in.UID == "" {
		writeErr(w, http.StatusBadRequest, "请求不对")
		return
	}
	if c.cfg.BotName == "" {
		writeErr(w, http.StatusInternalServerError, "主控机还没有机器人用户名，请在主控机上重新保存一次设置")
		return
	}
	token := randHex(8)
	in.Expires = time.Now().Unix() + tgTokenSecs
	c.mu.Lock()
	c.d.Tokens[token] = in
	c.saveLocked()
	c.mu.Unlock()
	writeOK(w, map[string]any{"link": "https://t.me/" + c.cfg.BotName + "?start=" + token})
}

func (c *tgCenter) apiTest(w http.ResponseWriter, _ *http.Request, body []byte) {
	var in struct {
		Name string `json:"name"`
	}
	json.Unmarshal(body, &in)
	if err := c.notifyAdmin("✅ 测试消息：来自 " + esc(in.Name) + "，TG Bot 工作正常。"); err != nil {
		writeErr(w, http.StatusBadGateway, "发送失败："+err.Error()+"（请确认已在机器人里点过「开始」）")
		return
	}
	writeOK(w, nil)
}

// tgGetMe 校验 Bot Token，返回机器人用户名
func tgGetMe(token string) (string, error) {
	c := &tgCenter{cfg: TGConfig{Token: token}}
	var me struct {
		Username string `json:"username"`
	}
	if err := c.api(&http.Client{Timeout: 15 * time.Second}, "getMe", map[string]any{}, &me); err != nil {
		return "", err
	}
	if me.Username == "" {
		return "", errors.New("没有取到机器人用户名")
	}
	return me.Username, nil
}

// startTG 后台服务启动时按本机设置运行主控机 / 被控机
func startTG() {
	s, err := loadState()
	if err != nil || !s.TG.Enabled || s.TG.Role == "" {
		return
	}
	cfg := s.TG
	if cfg.Role == "center" {
		if err := newTGCenter(cfg).start(); err != nil {
			log.Printf("TG 主控机启动失败：%v", err)
		}
	}
	go runTGAgent(cfg, nil)
}
