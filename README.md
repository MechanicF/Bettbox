# Bettbox Tsubasa

> Bettbox 的个人 fork，在 mihomo 内核里新增 **tsubasa 协议原生出站**（`type: tsubasa`），
> 让 tsubasa 节点像普通节点一样进代理组、吃规则分流与故障转移。
> **仅供个人非商业试用，禁止商用售卖**（tsubasa 部分为 PolyForm Noncommercial 1.0.0，见 [NOTICE.md](NOTICE.md)）。

[English summary](#english-summary)

## 这是什么

[Bettbox](https://github.com/appshubcc/Bettbox) 是基于 [mihomo](https://github.com/MetaCubeX/mihomo) 的跨平台网络工具；
[tsubasa](https://github.com/AFK-in-RL/tsubasa) 是面向劣化链路（高丢包、乱序、尺寸窗口丢弃）的 UDP 隧道协议。
上游 Bettbox/mihomo 不支持 tsubasa，本 fork 把 tsubasa 出站做进内核：

- 节点类型 `type: tsubasa`（兼容 `type: tsubasa-tun`），参数见 [docs/tsubasa.md](docs/tsubasa.md)
- tsubasa 节点可进 select / url-test / fallback 等策略组，参与规则分流与延迟测试
- Android VPN 模式下 socket protect 透传，tsubasa 每条 path 都走 protect，不回环
- 当前内核 tsubasa 版本 **v314.72**，与 310/312/313/314 世代服务端互通

## 功能

- **tsubasa:// 链接直接导入**：粘贴分享链接生成节点，多条可混排，坏行跳过并报原因
- **订阅识别**：纯链接列表、base64、YAML 混链接行都能转换，不整份解析失败；
  proxy-provider 订阅同样识别
- **深链唤起**：浏览器点击 `tsubasa://` 链接可唤起 App 导入（Android / Windows），
  确认框只显示节点名与服务器，不显示完整链接
- Bettbox 原有功能保留：规则/全局/直连模式、策略组、延迟测试、日志、TUN 等

## 下载

Android arm64（包名 `com.nep.bettbox.tsubasa`，与官方版可共存，可覆盖升级本 fork 旧版）：

**[Releases](https://github.com/MechanicF/Bettbox/releases)** —— 最新版见 Releases（v1.20.7-tsubasa.17 起）

## 一键安装 tsubasa 服务端

节点需要一台自己的 Linux 服务器跑官方 `tsubasa-tun`（amd64/arm64）。
支持 Debian/Ubuntu、RHEL/CentOS/Rocky/Alma、Fedora、Arch、Alpine、openSUSE，
init 自动适配 systemd / OpenRC / sysvinit，防火墙自动放行 ufw / firewalld / iptables / nftables。
一行命令装好，自动生成随机密码、建服务，最后输出 `tsubasa://` 链接，粘回 App 导入即可。
无参数运行进交互（回车用默认）；带参数运行则按参数执行：

```bash
curl -fsSL https://raw.githubusercontent.com/MechanicF/Bettbox/nep/tsubasa-outbound/scripts/install-tsubasa.sh | sudo bash
```

| 参数 | 说明 |
|---|---|
| `--port 15300` / `--listen-port` | 起始监听端口，占用 PORT..PORT+3 四个 UDP 端口（默认 15300） |
| `--public-port 25300` | NAT 对外端口，生成的链接写对外端口 |
| `--paths 4` | 多路径数（默认 4）；`--single-port` 只用一个端口 |
| `--name 节点名` | 链接里的节点名 |
| `--host 域名或IP` | 对外地址，NAT/域名场景必填 |
| `--password 自定义密码` | 不传则随机生成 |
| `--upgrade` / `--uninstall` / `--force` | 升级保留密码配置 / 卸载 / 重新生成密码（旧链接失效） |
| `--interactive` / `--yes` | 强制交互 / 跳过交互 |

NAT 环境（云厂商 NAT 机、家宽端口转发）示例：本机监听 15300-15303，
在 NAT 面板/路由器把对外 UDP 25300-25303 转发到本机 15300-15303，然后：

```bash
curl -fsSL https://raw.githubusercontent.com/MechanicF/Bettbox/nep/tsubasa-outbound/scripts/install-tsubasa.sh | sudo bash -s -- --host 对外域名或公网IP --listen-port 15300 --public-port 25300 --name 我的节点
```

转发端口数不够时加 `--paths 1` 或 `--single-port` 只用一个端口（多路径收益打折）。
脚本会检测公网/内网 IP 不一致并提示 NAT；云厂商安全组同样记得放行对应 UDP 端口段。
- 重复运行幂等，不覆盖已有密码；密码只在本机生成并打印，不回传任何地方，无遥测
- 二进制只从官方 [AFK-in-RL/tsubasa](https://github.com/AFK-in-RL/tsubasa) Release 下载并验 SHA256SUMS
- 装了 qrencode 会顺带打印终端二维码

## tsubasa 节点用法

链接导入最省事；手动写 YAML 也可以：

```yaml
proxies:
  - name: "🇭🇰 香港-Tsubasa"
    type: tsubasa
    server: example.com
    port: 15300
    password: "你的密码"
    udp: true
    transport: udp        # 目前仅支持 udp
    obfs: tls
    fec: true
    harq: true
    streams: true
    paths: 4
```

完整字段与注意事项（`obfs-prefix` 不要写 `tls`、`look-name` 避开 google/youtube/facebook 等）
见 [docs/tsubasa.md](docs/tsubasa.md)。

## 构建

- Flutter 界面 + Go 内核（`core/`，含 mihomo 与 tsubasa 出站），Go 需 1.27.5+
- Android：先编内核 `.so` 再 `flutter build apk`，具体脚本见仓库 `scripts/` 与各平台目录
- 本 fork 的发布包为自签名，仅供个人试用

## 许可证与致谢

本项目是 fork，不是原创项目，感谢上游：

- [Bettbox](https://github.com/appshubcc/Bettbox)（appshubcc）—— 界面与应用框架，GPL-3.0
- [mihomo](https://github.com/MetaCubeX/mihomo)（MetaCubeX）—— 代理内核，GPL-3.0
- [tsubasa](https://github.com/AFK-in-RL/tsubasa)（AFK-in-RL）—— 隧道协议与服务端，
  PolyForm Noncommercial 1.0.0（非商业使用，商用需作者授权）

许可证全文见 [LICENSES/](LICENSES/) 与 [NOTICE.md](NOTICE.md)。GPL-3.0 与 PolyForm Noncommercial
组合的兼容性说明也在 NOTICE 里如实写明：本 fork 仅供个人非商业试用，禁止商用售卖。

## English summary

Bettbox Tsubasa is a personal fork of [Bettbox](https://github.com/appshubcc/Bettbox) that adds a native
**tsubasa outbound** (`type: tsubasa`) to the mihomo core, so tsubasa nodes work in proxy groups,
rules, failover and latency tests. It supports importing `tsubasa://` share links (paste, subscription
lists/base64/mixed YAML, and deep links). Android arm64 builds are on the
[Releases](https://github.com/MechanicF/Bettbox/releases) page. To self-host a server, run the one-line
installer in `scripts/install-tsubasa.sh` on your own Linux box; it prints a `tsubasa://` link to import.
Noncommercial use only: tsubasa is PolyForm Noncommercial 1.0.0; Bettbox/mihomo are GPL-3.0.
See [NOTICE.md](NOTICE.md).
