# che

sing-box 多用户拼车管理脚本。

```sh
wget -qO- https://github.com/Tangfffyx/che-sing-box/releases/latest/download/che.sh | sh
```

装好后输入 `che` 打开菜单。国内机器访问 GitHub 慢时，安装过程中会提示填写 GitHub 加速地址，也可以之后在「系统工具 → 下载加速」里设置。

## 多用户拼车

一台机器分给多人使用，每人一套独立账号，流量分开统计。

- **独立账号**：每个用户各自的密码，一人泄露只需「重置密钥」，不影响其他人
- **流量上限**：用完自动停用，清零或续期后自动恢复
- **重置日**：每月指定日期自动清零流量
- **到期日**：到期自动停用，「一键续期」按月、季度或自定义月数顺延
- **分配节点**：可用全部节点，或只开放指定节点
- **修正流量**：手动增减已用流量

## 一键安装 9 种常用协议

| 协议 | 特点 |
|---|---|
| AnyTLS | 轻量，抗特征识别 |
| Hysteria2 | UDP 加速，抗丢包，支持端口跳跃 |
| VLESS Reality | 免域名，免证书 |
| mieru | 免证书，抗主动探测 |
| Shadowsocks 2022 | 简单高速 |
| TUIC | QUIC 低延迟 |
| Trojan | 经典 TLS，兼容性好 |
| VLESS WS | 经 Cloudflare 连接，可填优选 IP，需要域名 |
| SOCKS5 | 供中转对接，推荐在落地机安装 |

极速配置回车即装，端口、域名自动选好；导出通用链接、Clash、Quantumult X 三种格式和二维码。

### VLESS WS + 优选 IP

1. 准备一个托管在 Cloudflare 的域名，安装 VLESS WS 节点时填入，如 `ws.example.com`。优选地址可填 IP 或域名，也可以留空，之后在「节点管理 → 修改优选地址」里改。
2. 在 Cloudflare 后台添加 DNS 记录，把这个域名指向本机 IP，并点亮小云朵。
3. SSL/TLS 加密模式设为「完全」。该设置对整个域名生效，建议用闲置域名。

想以后换优选 IP 时不用重新导入节点，可以另加一条灰色云朵的记录（如 `cf.example.com`）指向优选 IP，再把它填成优选地址。

## 其他功能

- **中转**：本机作为中转机，全部或按网站把流量转发至落地机
- **WARP 分流**：指定网站或全部出口流量改走 Cloudflare
- **Telegram Bot**：多台机器集中查流量、远程管理用户、到期和流量提醒

## 文件位置

| 文件 | 说明 |
|---|---|
| `/etc/che/config.json` | sing-box 配置，由 che 自动生成，手动修改会被覆盖 |
| `/etc/che/state.json` | 节点、用户、流量等全部数据，含所有人的密钥，请勿外传 |
| `/etc/che/logs/sing-box.log` | sing-box 运行日志 |

所有数据都在 `/etc/che`，「仅卸载程序」会保留它。服务名：`che-sing-box`（节点）、`che`（后台管理）。
