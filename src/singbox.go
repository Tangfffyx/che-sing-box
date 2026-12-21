package main

// sing-box 的下载、校验、替换、回滚。程序来自旧仓库 Tangfffyx/sing-box 的发布页
// （每天自动编译，带 mieru 和流量统计）。

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const singboxRepo = "Tangfffyx/sing-box"

// oldScriptDir 旧版 sb.sh 的数据文件夹（只用来检测，不读也不改）
const oldScriptDir = "/etc/sing-box-manager"

// ---------- 版本 ----------

var sbVerCache struct {
	mtime time.Time
	ver   string
}

// singboxVersion 返回已安装的 sing-box 版本号（不带 v），没装返回空
func singboxVersion() string {
	st, err := os.Stat(pathBin())
	if err != nil {
		return ""
	}
	if st.ModTime().Equal(sbVerCache.mtime) && sbVerCache.ver != "" {
		return sbVerCache.ver
	}
	ver := binVersion(pathBin())
	sbVerCache.mtime, sbVerCache.ver = st.ModTime(), ver
	return ver
}

func binVersion(bin string) string {
	out, err := exec.Command(bin, "version").Output()
	if err != nil {
		return ""
	}
	fs := strings.Fields(strings.SplitN(string(out), "\n", 2)[0])
	if len(fs) >= 3 {
		return strings.TrimPrefix(fs[2], "v")
	}
	return ""
}

// versionNewer：a 是否比 b 新
func versionNewer(a, b string) bool {
	pa, pb := strings.Split(strings.SplitN(a, "-", 2)[0], "."), strings.Split(strings.SplitN(b, "-", 2)[0], ".")
	for i := 0; i < 4; i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// latestTag 查询旧仓库最新发布的版本标签，如 v1.14.8。
// 优先读发布页跳转地址（不受 GitHub 接口限流），失败再查接口。
func latestTag() (string, error) { return latestTagOf(singboxRepo) }

// latestTagOf 查某个仓库的最新发布版本号
func latestTagOf(repo string) (string, error) {
	c := httpClient("tcp", 15*time.Second)
	if resp, err := c.Get("https://github.com/" + repo + "/releases/latest"); err == nil {
		resp.Body.Close()
		loc := resp.Header.Get("Location")
		if i := strings.LastIndex(loc, "/tag/"); i >= 0 {
			if tag := loc[i+5:]; tag != "" {
				return tag, nil
			}
		}
	}
	resp, err := c.Get("https://api.github.com/repos/" + repo + "/releases/latest")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var r struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil || r.Tag == "" {
		return "", errors.New("未能读取最新版本号")
	}
	return r.Tag, nil
}

func archName() (string, error) {
	switch runtime.GOARCH {
	case "amd64", "arm64":
		return runtime.GOARCH, nil
	}
	return "", fmt.Errorf("不支持的 CPU 架构：%s（仅支持 amd64 / arm64）", runtime.GOARCH)
}

// ---------- 下载 ----------

// downloadFile 下载文件并实时显示进度、速度和剩余时间；20 秒没有新数据就判定失败
func downloadFile(url, dst, label string) error {
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		lastErr = downloadOnce(url, dst, label)
		if lastErr == nil {
			return nil
		}
		if attempt < 3 {
			time.Sleep(2 * time.Second)
		}
	}
	errf("%s 失败（网络中断、超时或传输过慢，请稍后重试）", label)
	techDetail("%v", lastErr)
	return lastErr
}

type progressWriter struct{ n int64 }

func (p *progressWriter) Write(b []byte) (int, error) { p.n += int64(len(b)); return len(b), nil }

func downloadOnce(url, dst, label string) error { return downloadOnceLimit(url, dst, label, 0) }

// errTooSlow 超过限定时间还没下完
var errTooSlow = errors.New("下载太慢")

// downloadOnceLimit 下载一次；limit 大于 0 时，超过这个时间还没下完就停止并返回 errTooSlow
func downloadOnceLimit(url, dst, label string, limit time.Duration) error {
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 20 * time.Second}}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	total := resp.ContentLength
	pw := &progressWriter{}
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.MultiWriter(f, pw), resp.Body)
		done <- err
	}()
	start := time.Now()
	prev, lastMove := int64(0), time.Now()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	i := 0
	for {
		select {
		case err := <-done:
			printf("\r\033[K")
			if err != nil {
				return err
			}
			if total > 0 && pw.n != total {
				return fmt.Errorf("下载不完整：%d / %d", pw.n, total)
			}
			printf("  %s✓%s %s 完成 %s(%s，%ds)%s\n", cG, cNC, label, cD, formatBytes(pw.n), int(time.Since(start).Seconds()), cNC)
			return nil
		case <-tick.C:
			if limit > 0 && time.Since(start) > limit {
				resp.Body.Close()
				<-done
				printf("\r\033[K")
				return errTooSlow
			}
			cur := pw.n
			speed := cur - prev
			if speed > 0 {
				lastMove = time.Now()
			} else if time.Since(lastMove) > 20*time.Second {
				resp.Body.Close()
				<-done
				printf("\r\033[K")
				return errors.New("超过 20 秒没有收到数据")
			}
			prev = cur
			i++
			if !isTTY() {
				continue
			}
			sp := ""
			if speed > 0 {
				sp = "  " + formatBytes(speed) + "/s"
			}
			if total > 0 {
				pct := int(cur * 100 / total)
				filled := pct * 22 / 100
				bar := strings.Repeat("█", filled) + strings.Repeat("░", 22-filled)
				eta := ""
				if speed > 0 && cur < total {
					eta = fmt.Sprintf("  剩余 %ds", (total-cur)/speed)
				}
				printf("\r  %s%s%s [%s%s%s] %3d%%  %s / %s%s%s\033[K", cC, label, cNC, cG, bar, cNC, pct, formatBytes(cur), formatBytes(total), sp, eta)
			} else {
				printf("\r  %s%s%s %s  %s%s  已用 %ds\033[K", cC, frames[i%10], cNC, label, formatBytes(cur), sp, int(time.Since(start).Seconds()))
			}
		}
	}
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// expectedSHA256 从 sha256sum.txt 里找出某文件的校验值（兼容带目录的写法）
func expectedSHA256(sumFile, name string) string {
	f, err := os.Open(sumFile)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) >= 2 && filepath.Base(strings.TrimPrefix(fs[1], "*")) == name {
			return strings.ToLower(fs[0])
		}
	}
	return ""
}

// extractSingBox 从压缩包里取出 sing-box 主程序
func extractSingBox(tgz, dst string) error {
	f, err := os.Open(tgz)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return errors.New("安装包中未找到 sing-box 主程序")
		}
		if err != nil {
			return err
		}
		if filepath.Base(h.Name) != "sing-box" || h.Typeflag != tar.TypeReg {
			continue
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	}
}

// ---------- 安装 / 更新 ----------

// installSingBox 安装或更新 sing-box，返回是否装好
func installSingBox() bool {
	clearScreen()
	cur := singboxVersion()
	if cur != "" {
		title("更新 sing-box", 46)
	} else {
		title("安装 sing-box", 46)
		// 旧版 sb.sh 还在：提醒后由用户决定（数据不迁移，允许新旧并行过渡）
		if fileExists(oldScriptDir) {
			warn("检测到旧版 sb.sh 仍在机器上，建议先在旧脚本里彻底卸载。")
			warn("继续安装的话两者会同时运行，端口可能冲突。")
			if !confirmYN("是否继续安装？[y/N]: ") {
				return false
			}
			printf("\n")
		}
	}
	step(1, 4, "准备环境与检查版本")
	arch, err := archName()
	if err != nil {
		errf("%v", err)
		pause()
		return false
	}
	if initSys == initUnknown {
		errf("无法识别系统的服务管理方式（仅支持 systemd 和 OpenRC）。")
		pause()
		return false
	}
	var tag string
	if spin("正在查询最新可用版本...", func() error { tag, err = latestTag(); return err }) != nil {
		errf("获取最新版本失败，请检查服务器网络后再试。")
		techDetail("%v", err)
		pause()
		return false
	}
	latest := strings.TrimPrefix(tag, "v")
	updateState(func(s *State) error {
		s.Server.LatestSingBox, s.Server.CheckedAt = latest, time.Now().Unix()
		return nil
	})
	printf("\n")
	if cur != "" {
		param("当前版本", cur)
		param("最新版本", latest)
		printf("\n")
		if !versionNewer(latest, cur) {
			if svcActive(svcSB) && svcActive(svcChe) {
				printf("  %s\n", ensureNetTune())
				okf("当前已是最新版本，无需更新。")
				pause()
				return true
			}
			warn("版本已是最新，但检测到部分服务没有运行。")
			if !confirmDefaultYes("是否立即修复？[Y/n]: ") {
				return true
			}
			if err := spin("正在修复并启动服务...", deployServices); err != nil {
				errf("修复失败：%v", err)
				pause()
				return false
			}
			printf("  %s\n", ensureNetTune())
			okf("服务已恢复运行。")
			pause()
			return true
		}
		if !confirmDefaultYes(fmt.Sprintf("发现新版本 %s，是否现在升级？[Y/n]: ", latest)) {
			return false
		}
	} else {
		param("准备安装", "sing-box "+latest)
		printf("\n")
	}

	dl := pathDownload()
	os.RemoveAll(dl)
	os.Remove(pathBin() + ".new")
	if free := diskFreeMB(cheDir); free >= 0 && free < 200 {
		errf("磁盘剩余空间不足（当前仅剩 %d MB，安装/更新 sing-box 至少需要约 200 MB）。", free)
		warn("建议：清理系统日志或无用文件（如 journalctl --vacuum-size=50M）后再试。")
		pause()
		return false
	}
	if err := os.MkdirAll(dl, 0o755); err != nil {
		errf("创建临时目录失败：%v", err)
		pause()
		return false
	}
	defer os.RemoveAll(dl)
	file := "sing-box-linux-" + arch + ".tar.gz"
	base := "https://github.com/" + singboxRepo + "/releases/download/" + tag + "/"

	step(2, 4, "下载 sing-box")
	if downloadGitHub(base+file, filepath.Join(dl, file), "下载 sing-box") != nil {
		errf("sing-box 下载失败，请检查网络连接后重试。")
		pause()
		return false
	}

	step(3, 4, "校验与解压")
	sumFile := filepath.Join(dl, "sha256sum.txt")
	if err := downloadOnce(base+"sha256sum.txt", sumFile, "下载校验文件"); err != nil {
		errf(checksumFailMsg)
		techDetail("%v", err)
		pause()
		return false
	}
	want := expectedSHA256(sumFile, file)
	got, _ := fileSHA256(filepath.Join(dl, file))
	if want == "" || want != got {
		errf("安装包校验不通过，文件可能损坏，已取消安装。")
		pause()
		return false
	}
	okf("安装包校验通过")
	newBin := pathBin() + ".new"
	os.MkdirAll(filepath.Dir(pathBin()), 0o755)
	if err := extractSingBox(filepath.Join(dl, file), newBin); err != nil {
		os.Remove(newBin)
		errf("安装包解压失败（可能是磁盘剩余空间不足）。")
		techDetail("%v", err)
		pause()
		return false
	}
	os.RemoveAll(dl) // 解压完立刻删安装包，省出空间
	out, _ := exec.Command(newBin, "version").Output()
	if !strings.Contains(string(out), "with_v2ray_api") {
		os.Remove(newBin)
		errf("下载的 sing-box 无法运行或不支持流量统计，已取消替换。")
		pause()
		return false
	}

	step(4, 4, "写入并启动")
	if err := spin("正在部署 sing-box 并验证服务运行...", func() error { return replaceSingBox(newBin) }); err != nil {
		errf("%v", err)
		pause()
		return false
	}
	printf("  %s\n", ensureNetTune())
	printf("\n")
	okf("sing-box %s 安装完成，输入 che 可随时打开面板。", latest)
	s, _ := loadState()
	if s != nil && len(s.Nodes) == 0 && isTTY() {
		printf("\n")
		if confirmDefaultYes("当前还没有任何节点，是否现在添加第一个节点？[Y/n]: ") {
			installNodesMenu()
			return true
		}
		return true
	}
	pause()
	return true
}

// replaceSingBox 用新程序替换旧程序并启动；任何一步失败都恢复旧版本
func replaceSingBox(newBin string) error {
	var s *State
	err := withLock(func() error {
		var err error
		s, err = loadState()
		if err != nil {
			return err
		}
		return saveState(s)
	})
	if err != nil {
		return err
	}
	if err := ensureCerts(s); err != nil {
		return err
	}
	data, err := renderConfig(s)
	if err != nil {
		return err
	}
	os.MkdirAll(pathLogs(), 0o755)
	cand := pathConfig() + ".new"
	if err := os.WriteFile(cand, data, 0o600); err != nil {
		return err
	}
	defer os.Remove(cand)
	if err := checkConfig(newBin, cand); err != nil {
		os.Remove(newBin)
		return errors.New("新版 sing-box 不接受当前配置，已保留原版本：" + err.Error())
	}
	old := pathBin() + ".old"
	hadOld := fileExists(pathBin())
	if hadOld {
		if err := os.Rename(pathBin(), old); err != nil {
			return err
		}
	}
	rollback := func(cause error) error {
		os.Remove(pathBin())
		if hadOld {
			os.Rename(old, pathBin())
			reloadSingBox(true)
		} else {
			svcDo("stop", svcSB)
		}
		return errors.New("新版本未通过运行检查，已恢复原来的 sing-box：" + cause.Error())
	}
	if err := os.Rename(newBin, pathBin()); err != nil {
		return rollback(err)
	}
	if err := os.Rename(cand, pathConfig()); err != nil {
		return rollback(err)
	}
	if err := deployServices(); err != nil {
		return rollback(err)
	}
	os.Remove(old) // 验证成功即释放旧版程序，不在磁盘常驻
	return nil
}

// deployServices 写服务、设开机自启、(重新)启动 sing-box 和后台服务、补端口跳跃规则
func deployServices() error {
	if err := writeServices(); err != nil {
		return err
	}
	svcDo("enable", svcSB)
	svcDo("enable", svcChe)
	settleTraffic() // 重启会把流量计数清零：先读走
	if err := reloadSingBox(true); err != nil {
		return err
	}
	if fileExists(cheBinPath) {
		svcDo("restart", svcChe)
	}
	return nil
}

// ---------- 卸载 ----------

func uninstallAll(keepData bool) {
	svcRemove(svcChe)
	svcRemove(svcSB)
	hopRemoveAll()
	os.Remove(pathBin())
	os.Remove(pathBin() + ".old")
	os.Remove(pathBin() + ".new")
	os.RemoveAll(pathDownload())
	os.Remove(cheBinPath)
	if !keepData {
		os.Remove(netTuneConf)
		os.RemoveAll(cheDir)
	}
}
