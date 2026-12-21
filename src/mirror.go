package main

// 下载加速：国内机器访问 GitHub 慢时，大文件（che、sing-box、网站名单）走用户填的加速地址，
// 用法是把加速地址加在原 GitHub 地址前面。校验值始终直连 GitHub，加速服务没法掉包；版本检查也直连。

import (
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// envMirror 一键安装脚本（che.sh）里填的加速地址，第一次建清单时记下
var envMirror = normalizeMirror(os.Getenv("CHE_MIRROR"))

const checksumFailMsg = "连不上 GitHub，无法核对下载的文件是否完整、可信，为安全起见已取消。"

// normalizeMirror 去掉空白、补上结尾的 /；不是 http(s) 地址返回空
func normalizeMirror(m string) string {
	m = strings.TrimSpace(m)
	if !strings.HasPrefix(m, "https://") && !strings.HasPrefix(m, "http://") {
		return ""
	}
	if !strings.HasSuffix(m, "/") {
		m += "/"
	}
	return m
}

func currentMirror() string {
	if s, err := loadState(); err == nil && s.Server.Mirror != "" {
		return s.Server.Mirror
	}
	return envMirror
}

func viaMirror(mirror, url string) string { return mirror + url }

func saveMirror(m string) error {
	envMirror = m
	return updateState(func(s *State) error { s.Server.Mirror = m; return nil })
}

// downloadGitHub 下载 GitHub 上的大文件：设了加速地址就走加速；
// 没设时直连，30 秒没下完（或连不上）就问要不要填加速地址，填了记住并改走加速。
func downloadGitHub(url, dst, label string) error {
	if m := currentMirror(); m != "" {
		if err := downloadFile(viaMirror(m, url), dst, label); err != nil {
			warn("通过加速地址下载失败，可到「系统工具 → 下载加速」更换或清除加速地址。")
			return err
		}
		return nil
	}
	if !isTTY() {
		return downloadFile(url, dst, label)
	}
	if downloadOnceLimit(url, dst, label, 30*time.Second) == nil {
		return nil
	}
	warn("从 GitHub 下载太慢或连不上。")
	for {
		v := prompt("请输入 GitHub 加速地址（回车继续直连）: ")
		if v == "" {
			return downloadFile(url, dst, label)
		}
		if m := normalizeMirror(v); m != "" {
			if err := saveMirror(m); err != nil {
				warn("加速地址保存失败，本次仍会使用。")
				techDetail("%v", err)
			}
			okf("已记住加速地址，之后的下载都会使用它，可在「系统工具 → 下载加速」修改。")
			return downloadGitHub(url, dst, label)
		}
		warn("加速地址应以 http:// 或 https:// 开头。")
	}
}

// testMirror 通过加速地址取一次 che 的校验文件，确认能连上 GitHub
func testMirror(m string) error {
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Get(viaMirror(m, "https://github.com/"+cheRepo+"/releases/latest/download/sha256sum.txt"))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), "che-linux-") {
		return errors.New("返回的内容不对，可能不是 GitHub 加速地址")
	}
	return nil
}

// mirrorMenu 系统工具 → 下载加速
func mirrorMenu() {
	for {
		clearScreen()
		title("下载加速", 46)
		m := currentMirror()
		if m == "" {
			kv("当前地址", cD+"未设置（直连 GitHub）"+cNC)
		} else {
			kv("当前地址", cC+m+cNC)
		}
		printf("\n")
		menuItem("1", cC, "修改加速地址")
		if m != "" {
			menuItem("2", cR, "清除（改回直连）")
		}
		menuBack("返回")
		printf("\n")
		switch v := prompt("请选择操作（回车返回）: "); {
		case v == "1":
			var nm string
			for {
				in := prompt("请输入加速地址（如 https://example.com/，回车返回）: ")
				if in == "" {
					break
				}
				if nm = normalizeMirror(in); nm != "" {
					break
				}
				warn("加速地址应以 http:// 或 https:// 开头。")
			}
			if nm == "" {
				continue
			}
			if err := spin("正在测试能否通过它连上 GitHub...", func() error { return testMirror(nm) }); err != nil {
				errf("通过这个地址连不上 GitHub，未保存，请检查后重试。")
				techDetail("%v", err)
				pause()
				continue
			}
			if err := saveMirror(nm); err != nil {
				commitFailed(err)
				continue
			}
			flashOK("加速地址已保存。")
		case v == "2" && m != "":
			if err := saveMirror(""); err != nil {
				commitFailed(err)
				continue
			}
			flashOK("已清除，改回直连 GitHub。")
		case v == "" || v == "0" || v == "q" || v == "Q":
			return
		default:
			flashWarn("无效输入")
		}
	}
}
