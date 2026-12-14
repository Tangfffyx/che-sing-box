package main

// 更新脚本：下载新版 che、校验、替换，重启后台服务后重新打开菜单。
// 节点由另一个服务运行，更新脚本不会让节点断线。

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const cheRepo = "Tangfffyx/che-sing-box"

func updateScript() {
	clearScreen()
	title("更新脚本", 46)
	step(1, 3, "检查版本")
	arch, err := archName()
	if err != nil {
		errf("%v", err)
		pause()
		return
	}
	var tag string
	if spin("正在查询最新版本...", func() error { tag, err = latestTagOf(cheRepo); return err }) != nil {
		errf("获取最新版本失败，请检查服务器网络后再试。")
		techDetail("%v", err)
		pause()
		return
	}
	latest := strings.TrimPrefix(tag, "v")
	updateState(func(s *State) error { s.Server.LatestChe = latest; return nil })
	printf("\n")
	param("当前版本", Version)
	param("最新版本", latest)
	printf("\n")
	if Version != "dev" && !versionNewer(latest, Version) {
		okf("当前已是最新版本，无需更新。")
		pause()
		return
	}
	if !confirmDefaultYes(fmt.Sprintf("发现新版本 v%s，是否现在更新？[Y/n]: ", latest)) {
		return
	}

	step(2, 3, "下载与校验")
	dl := pathDownload()
	os.RemoveAll(dl)
	if err := os.MkdirAll(dl, 0o755); err != nil {
		errf("创建临时目录失败：%v", err)
		pause()
		return
	}
	defer os.RemoveAll(dl)
	file := "che-linux-" + arch
	base := "https://github.com/" + cheRepo + "/releases/download/" + tag + "/"
	if downloadFile(base+file, filepath.Join(dl, file), "下载脚本") != nil {
		pause()
		return
	}
	sumFile := filepath.Join(dl, "sha256sum.txt")
	if err := downloadOnce(base+"sha256sum.txt", sumFile, "下载校验文件"); err != nil {
		errf("校验文件下载失败，已取消更新，请稍后重试。")
		techDetail("%v", err)
		pause()
		return
	}
	want := expectedSHA256(sumFile, file)
	got, _ := fileSHA256(filepath.Join(dl, file))
	if want == "" || want != got {
		errf("文件校验不通过，可能已损坏，已取消更新。")
		pause()
		return
	}
	okf("文件校验通过")

	step(3, 3, "替换并重启后台服务")
	// 先放到同一目录再改名，保证替换是一步完成的
	tmp := cheBinPath + ".new"
	if err := copyFile(filepath.Join(dl, file), tmp, 0o755); err != nil {
		os.Remove(tmp)
		errf("写入新版本失败（可能是磁盘剩余空间不足）。")
		techDetail("%v", err)
		pause()
		return
	}
	if out, _ := exec.Command(tmp, "version").Output(); strings.TrimSpace(string(out)) != "che "+latest {
		os.Remove(tmp)
		errf("下载的新版本无法运行，已取消更新。")
		pause()
		return
	}
	if err := os.Rename(tmp, cheBinPath); err != nil {
		os.Remove(tmp)
		errf("替换失败：%v", err)
		pause()
		return
	}
	if svcInstalled(svcChe) {
		if err := spin("正在重启后台服务...", func() error { return svcDo("restart", svcChe) }); err != nil {
			warn("后台服务重启失败，重启机器后会使用新版本。")
			techDetail("%v", err)
		}
	}
	printf("\n")
	okf("脚本已更新到 v%s，正在重新打开菜单...", latest)
	time.Sleep(time.Second)
	if err := syscall.Exec(cheBinPath, []string{"che"}, os.Environ()); err != nil {
		say("请重新输入 che 打开菜单。")
		os.Exit(0)
	}
}

func copyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
