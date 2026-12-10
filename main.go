package main

// che（拼车）：sing-box 多用户拼车管理工具。
// 无参数进入菜单；che daemon 为后台服务模式；che version 显示版本。

import (
	"fmt"
	"os"
)

// Version 由发布流程在编译时写入
var Version = "dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "-v", "--version":
			fmt.Println("che " + Version)
			return
		case "daemon":
			runDaemon()
			return
		}
	}
	if os.Geteuid() != 0 {
		errf("请用 root 账号运行 che。")
		os.Exit(1)
	}
	homeMenu()
}
