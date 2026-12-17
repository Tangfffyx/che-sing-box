package main

// 界面基础：颜色、顶栏、横线、键值行、提示图标、输入、确认、转圈等待、二维码。
// 风格照搬旧脚本：3 行深海靛蓝居中顶栏、2 格缩进、冷灰细横线、• ✓ ! ✗ 小图标。

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/term"
)

const (
	cB   = "\033[1;38;5;111m"        // 柔和蓝紫（分组标题）
	cG   = "\033[1;38;5;78m"         // 翠绿（运行中 / 已安装）
	cR   = "\033[1;38;5;203m"        // 珊瑚红（危险操作 / 已停止）
	cY   = "\033[1;38;5;214m"        // 琥珀黄（提醒 / 更新）
	cC   = "\033[1;38;5;81m"         // 冰青（编号 / 端口）
	cW   = "\033[1;97m"              // 纯白粗体
	cD   = "\033[38;5;244m"          // 冷灰（辅助文字）
	cTxt = "\033[38;5;252m"          // 正文
	cBar = "\033[48;5;24m\033[1;97m" // 顶栏
	cNC  = "\033[0m"
)

var (
	stdin               = bufio.NewReader(os.Stdin)
	out       io.Writer = os.Stdout
	flashMsg  string
	ansiRegex = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
)

func isTTY() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

func printf(format string, a ...any) { fmt.Fprintf(out, format, a...) }

func say(format string, a ...any)  { printf("  %s•%s %s\n", cC, cNC, fmt.Sprintf(format, a...)) }
func okf(format string, a ...any)  { printf("  %s✓%s %s\n", cG, cNC, fmt.Sprintf(format, a...)) }
func warn(format string, a ...any) { printf("  %s!%s %s\n", cY, cNC, fmt.Sprintf(format, a...)) }
func errf(format string, a ...any) { printf("  %s✗%s %s\n", cR, cNC, fmt.Sprintf(format, a...)) }

// 报错下方的灰色技术信息，供用户截图反馈
func techDetail(format string, a ...any) {
	printf("    %s技术详情：%s%s\n", cD, fmt.Sprintf(format, a...), cNC)
}

func flashOK(format string, a ...any)   { flashMsg = cG + "✓" + cNC + " " + fmt.Sprintf(format, a...) }
func flashWarn(format string, a ...any) { flashMsg = cY + "!" + cNC + " " + fmt.Sprintf(format, a...) }

func clearScreen() {
	if isTTY() {
		printf("\033[H\033[2J")
	}
}

// displayWidth 返回去掉颜色码后的真实显示宽度（中文占 2 格，● ✓ 等符号占 1 格）
func displayWidth(s string) int {
	return runewidth.StringWidth(ansiRegex.ReplaceAllString(s, ""))
}

func pad(s string, width int) string {
	w := displayWidth(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// title 打印 3 行厚实居中色块顶栏
func title(t string, width int) {
	tw := displayWidth(t)
	if tw+8 > width {
		width = tw + 8
	}
	left := (width - tw) / 2
	right := width - tw - left
	blank := strings.Repeat(" ", width)
	printf("\n  %s%s%s\n", cBar, blank, cNC)
	printf("  %s%s%s%s%s\n", cBar, strings.Repeat(" ", left), t, strings.Repeat(" ", right), cNC)
	printf("  %s%s%s\n\n", cBar, blank, cNC)
	if flashMsg != "" {
		printf("  %s\n\n", flashMsg)
		flashMsg = ""
	}
}

func hr(width int) { printf("  %s%s%s\n", cD, strings.Repeat("─", width), cNC) }

func kv(label, value string) { kvw(label, value, 10) }

func kvw(label, value string, width int) {
	printf("  %s%s\n", pad(cD+label+cNC, width), value)
}

func param(label, value string) {
	printf("  %s%s%s%s\n", pad(cD+label+cNC, 12), cC, value, cNC)
}

func menuItem(num, color, text string) {
	printf("  %s%s.%s %s%s%s\n", color, num, cNC, cTxt, text, cNC)
}

func menuBack(text string) { printf("  %s0. %s%s\n", cD, text, cNC) }

// prompt 打印提示并读取一行（去掉首尾空白）。输入流结束时直接退出，避免菜单死循环。
// 在终端里由 che 自己处理输入：删除键按「字」删、按显示宽度擦除，删到开头就停住，不会擦掉提示语。
func prompt(msg string) string {
	printf("  %s", msg)
	if isTTY() {
		fd := int(os.Stdin.Fd())
		if st, err := term.MakeRaw(fd); err == nil {
			line, ok := editLine(stdin, out)
			term.Restore(fd, st)
			if !ok {
				os.Exit(130) // Ctrl+C / Ctrl+D：和原来一样直接退出
			}
			return strings.TrimSpace(line)
		}
	}
	line, err := stdin.ReadString('\n')
	if err != nil && line == "" {
		printf("\n")
		os.Exit(0)
	}
	return strings.TrimSpace(line)
}

// editLine 在原始模式下读一行：回车结束；删除键删一个完整的字；Ctrl+U 清空；方向键等忽略。
// Ctrl+C、Ctrl+D 或输入结束时返回 ok=false。
func editLine(r *bufio.Reader, w io.Writer) (string, bool) {
	var buf []rune
	erase := func(n int) {
		if n > 0 {
			fmt.Fprint(w, strings.Repeat("\b", n)+strings.Repeat(" ", n)+strings.Repeat("\b", n))
		}
	}
	for {
		c, size, err := r.ReadRune()
		if err != nil {
			fmt.Fprint(w, "\r\n")
			return string(buf), false
		}
		switch {
		case c == '\r' || c == '\n':
			fmt.Fprint(w, "\r\n")
			return string(buf), true
		case c == 3 || (c == 4 && len(buf) == 0):
			fmt.Fprint(w, "\r\n")
			return "", false
		case c == 127 || c == 8:
			if len(buf) > 0 {
				erase(runewidth.RuneWidth(buf[len(buf)-1]))
				buf = buf[:len(buf)-1]
			}
		case c == 21:
			for len(buf) > 0 {
				erase(runewidth.RuneWidth(buf[len(buf)-1]))
				buf = buf[:len(buf)-1]
			}
		case c == 27: // 方向键等控制序列：整段吃掉
			if n, err := r.ReadByte(); err == nil && (n == '[' || n == 'O') {
				for {
					b, err := r.ReadByte()
					if err != nil || (b >= 0x40 && b <= 0x7e) {
						break
					}
				}
			}
		case c < 32 || c == utf8.RuneError && size == 1:
			// 其他控制字符、无效字节：忽略
		default:
			buf = append(buf, c)
			fmt.Fprint(w, string(c))
		}
	}
}

// pause 按任意键继续
func pause() {
	printf("  按任意键继续...")
	if isTTY() {
		fd := int(os.Stdin.Fd())
		if st, err := term.MakeRaw(fd); err == nil {
			b := make([]byte, 8)
			os.Stdin.Read(b)
			term.Restore(fd, st)
			printf("\n")
			return
		}
	}
	stdin.ReadString('\n')
	printf("\n")
}

func confirmYN(msg string) bool {
	a := strings.ToLower(prompt(msg))
	return a == "y" || a == "yes"
}

func confirmDefaultYes(msg string) bool {
	a := strings.ToLower(prompt(msg))
	return a == "" || a == "y" || a == "yes"
}

func confirmYes(msg string) bool { return strings.ToLower(prompt(msg)) == "yes" }

// parseSelections 解析 1+3、1,3、1 3 这类多选，去重保序
func parseSelections(s string) []string {
	s = strings.NewReplacer(",", "+", "，", "+", " ", "+").Replace(s)
	seen := map[string]bool{}
	var res []string
	for _, p := range strings.Split(s, "+") {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		res = append(res, p)
	}
	return res
}

// parseIndexes 把多选解析成 1..max 的序号；有无效项时返回该项
func parseIndexes(s string, max int) ([]int, string) {
	var res []int
	for _, p := range parseSelections(s) {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > max {
			return nil, p
		}
		res = append(res, n)
	}
	return res, ""
}

// askPort 读取端口：回车用默认值，输入 0 或 q 返回（ok=false）
func askPort(msg string, def int) (int, bool) {
	for {
		v := prompt(msg)
		if v == "0" || strings.EqualFold(v, "q") {
			return 0, false
		}
		if v == "" {
			return def, true
		}
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 65535 {
			return n, true
		}
		warn("端口无效（请输入 1-65535，回车默认 %d，输入 0 返回）", def)
	}
}

// spin 执行耗时操作，期间显示转圈和已等待秒数，结束给出 ✓ / ✗。
// 非交互终端直接执行，不输出控制字符。
func spin(label string, fn func() error) error {
	if !isTTY() {
		err := fn()
		if err != nil {
			errf("%s", label)
		}
		return err
	}
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- fn() }()
	tick := 0
	var mu sync.Mutex
	for {
		select {
		case err := <-done:
			mu.Lock()
			el := int(time.Since(start).Seconds())
			printf("\r\033[K")
			if err == nil {
				if el >= 1 {
					printf("  %s✓%s %s %s(%ds)%s\n", cG, cNC, label, cD, el, cNC)
				} else {
					printf("  %s✓%s %s\n", cG, cNC, label)
				}
			} else {
				printf("  %s✗%s %s\n", cR, cNC, label)
			}
			mu.Unlock()
			return err
		case <-time.After(120 * time.Millisecond):
			el := int(time.Since(start).Seconds())
			if el > 0 {
				printf("\r  %s%s%s %s %s(%ds)%s\033[K", cC, frames[tick%10], cNC, label, cD, el, cNC)
			} else {
				printf("\r  %s%s%s %s\033[K", cC, frames[tick%10], cNC, label)
			}
			tick++
		}
	}
}

func step(cur, total int, msg string) { printf("  %s[%d/%d]%s %s\n", cC, cur, total, cNC, msg) }

func formatBytes(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(b)/(1<<10))
	}
	return fmt.Sprintf("%d B", b)
}

// renderQR 把内容画成终端二维码：两行像素合成一行字符，强制黑白配色，深浅色终端都能扫
func renderQR(content string) (string, error) {
	q, err := qrcode.New(content, qrcode.Low)
	if err != nil {
		return "", err
	}
	q.DisableBorder = true
	bm := q.Bitmap()
	const margin = 2
	n := len(bm) + margin*2
	at := func(y, x int) bool {
		y, x = y-margin, x-margin
		if y < 0 || x < 0 || y >= len(bm) || x >= len(bm) {
			return false
		}
		return bm[y][x]
	}
	color := func(dark bool, bg bool) string {
		c := "231"
		if dark {
			c = "16"
		}
		if bg {
			return "48;5;" + c
		}
		return "38;5;" + c
	}
	var sb strings.Builder
	for y := 0; y < n; y += 2 {
		sb.WriteString("  ")
		for x := 0; x < n; x++ {
			top := at(y, x)
			bottom := y+1 < n && at(y+1, x)
			sb.WriteString("\033[" + color(top, false) + ";" + color(bottom, true) + "m▀")
		}
		sb.WriteString(cNC + "\n")
	}
	return sb.String(), nil
}

// table 按真实显示宽度对齐打印表格（表头暗色、上下两条细横线），返回横线宽度
func table(headers []string, rows [][]string, minW int) int {
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = displayWidth(h)
	}
	for _, r := range rows {
		for i, c := range r {
			if w := displayWidth(c); w > widths[i] {
				widths[i] = w
			}
		}
	}
	line := func(cells []string, dim bool) string {
		var sb strings.Builder
		for i, c := range cells {
			if dim {
				c = cD + c + cNC
			}
			if i < len(cells)-1 {
				c = pad(c, widths[i]+2)
			}
			sb.WriteString(c)
		}
		return sb.String()
	}
	total := 0
	for i, w := range widths {
		total += w
		if i < len(widths)-1 {
			total += 2
		}
	}
	if total < minW {
		total = minW
	}
	printf("  %s\n", line(headers, true))
	hr(total)
	for _, r := range rows {
		printf("  %s\n", line(r, false))
	}
	hr(total)
	return total
}
