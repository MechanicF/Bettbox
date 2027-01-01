# Bettbox Tsubasa 使用说明

在 Bettbox（mihomo 客户端）内核中原生支持 tsubasa 协议出站，手机上不用再切单节点应用，
节点可进代理组、吃订阅规则与故障转移。**仅供个人非商业试用，禁止商用售卖**，许可证见 [../NOTICE.md](../NOTICE.md)。

## 前提：自己的 tsubasa 服务端

你需要一台自己部署的 tsubasa 服务端（`tsubasa-tun`，官方仓库 AFK-in-RL/tsubasa），
服务端须以 streams 模式启动，例如：

```
tsubasa-tun -mode server -tun-addr 10.9.0.1/24 -gateway -fec -streams -multi
```

密码经环境变量 `TSUBASA_PASSWORD` 注入；`-multi` 为多端口多路径（paths）。
部署细节、systemd 单元与配置样例见上游仓库 `deploy/` 目录。本 fork 不提供任何公共节点。

## 客户端配置

### 方式一：tsubasa:// 链接直接导入（推荐，v1.20.7-tsubasa.2 起）

官方分享链接格式（密码 percent-encode，`#` 后是节点名）：

```
tsubasa://你的密码@server.example.com:15300?obfs=tls&ip=10.9.0.0/24#Tokyo
```

四种入口都认：

- **粘贴导入**：「节点 → 添加节点」从剪贴板/扫码/文件/手动输入粘贴链接（可多条、可与其它协议链接混排），
  生成节点后进代理组。缺省 `paths: 4`、`fec/harq/streams` 开、`udp: true`；缺端口默认 15300；
  未知参数忽略不报错。
- **订阅**：订阅返回链接列表（明文多行或 base64 整段，含其它协议混排）可直接作为配置订阅导入，
  自动生成节点 + 选择组；YAML 配置里混了 `tsubasa://` 行也会被识别转换、并入第一个 select 组，
  不会整份导入失败。proxy-provider 订阅同样识别。
- **深链唤起**：在浏览器/其它 App 点 `tsubasa://...` 链接会唤起本 App，确认后导入为节点
  （确认框只显示节点名与服务器，不显示带密码的完整链接）。

tsubasa 内核版本：v314.67（Go module v1.314.67），与 310/312/313/314 世代服务端互通。

参数说明：`obfs=tls` 开 TLS 前缀混淆，`obfs=none`/不写为关（链接语义，与 YAML 里
`obfs: none` 表示开随机前缀不同，导入时已正确映射）；`look=quic&sni=站点名` 为 QUIC 伪装；
`ip=` 是 TUN 模式的客户端地址，本客户端是 streams 模式无 TUN 接口，接受但忽略；
`transport=faketcp`、`via=` 中继链暂不支持，导入时会明确报错说明原因，
不会静默按直连处理。`also=` 多地址已支持：逗号分隔的 IP 字面量，可带端口
（`also=2001:db8::7,192.0.2.1:52253`），不接受域名；无端口用主端口。
一个会话同时经主地址与 also 地址开路径（双栈），与官方客户端语义一致。

### 方式二：手写 YAML

1. 复制 [tsubasa-config-template.yaml](tsubasa-config-template.yaml)，把 `server` 改成你的服务端 IP/域名，
   `password` 改成你的服务端密码。
2. 在 App 内「配置/订阅 → 从文件导入」导入该 YAML 并启用。
3. 先测节点延迟（应有数值而非 timeout），再开 TUN 查出口 IP 应为服务端 IP。

节点字段（与 bejiba 的 Windows 版 YAML 对齐）：

| 字段 | 说明 |
|---|---|
| `type` | `tsubasa`（兼容别名 `tsubasa-tun`） |
| `server` / `port` | 服务端地址 / 起始 UDP 端口 |
| `password` | 服务端密码 |
| `udp` | 是否启用 UDP 转发，默认 true |
| `transport` | 仅支持 `udp`（faketcp 不走 Android protect 会回环，配置期直接报错拒绝） |
| `obfs` | `tls` / `none` / 布尔值，与服务端一致 |
| `fec` / `harq` | 前向纠错开关，与服务端一致 |
| `streams` | 必须为 true |
| `paths` | 多路径数，默认 4，与服务端端口数对应 |
| `also` | 额外服务端地址列表，IP 字面量可带端口，如 `also: ["2001:db8::7"]`；无端口用 `port`，不接受域名 |
| `look` / `look-name` | QUIC 伪装；`look-name` 不要填 google/youtube/facebook 等易被部分网络拦截的域名 |
| `obfs-prefix` | 不要填 `tls`（上游 v313 起应省略）；TLS 混淆用 `obfs: tls` 或链接参数 `obfs=tls` |
| `log` | true 时 relay 日志进 mihomo debug 日志，默认关 |

## 已知限制

- tsubasa 节点可在「添加节点」里以链接/YAML 导入；节点编辑 UI 对该类型只做 YAML 文本编辑。
- `transport` 仅 UDP；Android 防回环靠 VpnService.protect 透传到每条 path 的 UDP socket。
- Release 提供 Android arm64 APK（自签名，包名 `com.nep.bettbox.tsubasa`，与官方版共存）与 Windows amd64 安装包/便携版。
- App 内更新检查已指向本 fork，不会再被官方包覆盖。
- 代理组健康检查刚启动时首拨偶发超时是 mihomo 组初始竞态，健康检查判死坏节点后自动收敛。
