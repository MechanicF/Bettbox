tsubasa 内核升至 314.72：会话速度记忆改进（网络对单连接压速时尽量保住已探明的速度）、TCP 头伪装可经短包路径、修复分段到达的 TLS 伪装握手重组。与 310/312/313/314 世代服务端互通。

- 本版仅升内核依赖，协议与功能与 .16 一致；versionCode 2027010101，安卓与 .16 同签名可覆盖安装。
- 服务端建议同步升至 314.72 以吃满新改进（旧服务端仍可互通）。

## 下载

- 安卓：Bettbox-1.20.7-tsubasa.17-android-arm64-v8a.apk（同签名覆盖升级）
- Windows 安装包：Bettbox-1.20.7-tsubasa.17-windows-amd64-setup.exe（未签名，SmartScreen 选「仍要运行」）
- Windows 便携版：Bettbox-1.20.7-tsubasa.17-windows-amd64-portable.zip
- 校验：sha256sums.txt

许可证：Bettbox/mihomo GPL-3.0，tsubasa PolyForm Noncommercial 1.0.0，仅非商业使用，详见仓库 LICENSES/ 与 NOTICE.md，许可证文件随包分发。
