# NOTICE — Bettbox Tsubasa fork

本仓库是 [appshubcc/Bettbox](https://github.com/appshubcc/Bettbox) 的个人 fork，
在 mihomo 内核中新增了 tsubasa 协议原生出站（`type: tsubasa`，兼容别名 `tsubasa-tun`），
供个人非商业试用。**禁止商用、禁止售卖。**

## 上游与许可证

- **Bettbox**（appshubcc/Bettbox）与 **mihomo / Clash.Meta**（MetaCubeX/mihomo）：
  GNU General Public License v3.0，见仓库根目录 `LICENSE`。本 fork 的对应源码即本仓库
  `nep/tsubasa-outbound` 分支全部内容，满足 GPL-3.0 对应源码要求。
- **tsubasa**（AFK-in-RL/tsubasa，v314.72 / Go module v1.314.72）：
  PolyForm Noncommercial License 1.0.0，全文见 `LICENSES/PolyForm-Noncommercial-1.0.0.txt`，
  原文链接 https://polyformproject.org/licenses/noncommercial/1.0.0 。
  Required Notice: Copyright 2026 AFK-in-RL (https://github.com/AFK-in-RL)
  tsubasa 部分**仅允许非商业目的**使用、复制与分发。

## 组合分发立场（如实说明）

GPL-3.0 与 PolyForm Noncommercial 在严格意义上并不兼容：GPL 要求组合作品整体
以 GPL 分发且不附加额外限制，而 PolyForm 对 tsubasa 部分附加了非商业限制。
本 fork 不声称解决了这一兼容问题；发布者以**非商业个人试用**为限分发，
使用者下载、安装、分发本软件即视为知悉：tsubasa 部分受 PolyForm Noncommercial
约束，不得用于任何商业目的；其余部分受 GPL-3.0 约束。若你需要商业使用，
请勿使用本 fork，应分别取得各上游的授权。

## 修改说明

相对上游 Bettbox fcc1df4 的修改：新增 tsubasa 出站（core/Clash.Meta/adapter/outbound/tsubasa.go）、
dialer SocketControl 组合（Android VpnService.protect 透传）、Go 工具链升 1.27.5、
Android 包名改 com.nep.bettbox.tsubasa、更新检查指向本 fork；
v1.20.7-tsubasa.2 增加 tsubasa:// 分享链接导入（粘贴/订阅/深链，转换逻辑在
core/Clash.Meta/common/convert/tsubasa.go 与 core/profile/subscription_links.go）；
v1.20.7-tsubasa.3 将 tsubasa 依赖升至 v313.05；.9 升 v313.43、.10 升 v313.70、.11 升 v313.71、.12 升 v313.90、.14 升 v313.91、.15 升 v314.03、.16 升 v314.67、.17 升 v314.72（与 310/312/313 世代服务端互通）。
许可证文件随包分发：仓库根 LICENSE（GPL-3.0）、LICENSES/PolyForm-Noncommercial-1.0.0.txt、
本 NOTICE.md，并打包进 App assets/licenses/ 与 Windows 便携包根目录、Release 附件。
