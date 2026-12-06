# LanLink · 通用局域网联机 P2P 穿透

一个 **手机 / 电脑双端通用** 的内网穿透工具，不绑定任何特定游戏：**任意 TCP / UDP 端口**都能通过 P2P 打洞直连，并内置主流局域网联机游戏的端口预设与广播发现桥。

不需要公网服务器、不需要内网穿透账号：双方交换两段「邀请码」后，工具通过 UDP 打洞建立 **QUIC 加密直连**，把远方朋友的服务变成你本机的 `127.0.0.1:<端口>`。

- **纯 P2P**：没有中转流量，延迟取决于你和朋友之间的网络质量
- **通用协议**：TCP 多端口、UDP、端口范围、局域网广播 / 组播发现全部支持
- **内置预设**：Minecraft Java / 基岩、泰拉瑞亚、帕鲁、CS2、瓦尔海姆、异星工厂等 20+ 款
- **双端通用**：Windows / macOS / Linux 桌面程序 + Android APK，内置响应式网页控制台
- **一条命令 / 一个网页**：扫码或复制粘贴邀请码即可

---

## 它是怎么工作的

```
        房主（运行游戏 / 服务的机器）                      玩家（你的电脑 / 手机）
 ┌─────────────────────────────────────┐        ┌─────────────────────────────────────┐
 │  游戏服务端 / 已开放局域网的世界       │        │  游戏客户端                           │
 │            │ TCP / UDP              │        │            │ 连接 127.0.0.1:<端口>    │
 │            ▼                        │        │            ▼                        │
 │   lanlink host  ──┐                 │        │   lanlink join  ◄──┐                 │
 └────────────────────┼────────────────┘        └────────────────────┼────────────────┘
                      │   QUIC over UDP（打洞后的直连，TLS 1.3 加密）  │
                      └──────────────────  P2P  ────────────────────┘
```

1. **房主生成 Offer**：在同一个 UDP 套接字上用 STUN 探测公网地址，加上局域网 IPv4 / 全局 IPv6，得到一组候选地址，连同随机密钥、转发规则（协议 + 端口）编码成邀请码。
2. **玩家生成 Answer**：粘贴 Offer 后，玩家收集自己的候选地址，按房主的规则在本地绑定同名端口（被占用会自动顺延），生成应答码并立即开始向房主发包。
3. **双方打洞**：房主粘贴 Answer 后，两边同时向对方候选地址发送 QUIC 握手包，穿透双方的 NAT。
4. **身份校验**：连接建立后用邀请码里的随机密钥做 HMAC 校验，防止别人连到你的房间。
5. **转发流量**：
   - TCP：每条连接映射为一条 QUIC 双向流，流首携带目标端口，房主转发到对应本机端口。
   - UDP：使用 QUIC 数据报，按「端口 + 会话」维护本地 UDP 套接字并回写响应。
   - 局域网发现：加入端可以监听广播 / 组播端口，把发现包经隧道送达房主所在局域网，再把房主的响应广播回本地网络。

> 邀请码 = 地址 + 规则 + 一次性密钥，**只发给要一起玩的人**。

---

## 快速开始

### 方式一：网页控制台（推荐，电脑与手机通用）

**电脑**：下载对应平台的可执行文件后运行

```bash
# Linux / macOS
./lanlink-linux-amd64 ui
# Windows
lanlink-windows-amd64.exe ui
```

浏览器会自动打开 `http://127.0.0.1:8765`。若在手机上用浏览器操作，可监听局域网地址：

```bash
lanlink ui --addr 0.0.0.0:8765
```

**Android**：安装 `release/lanlink-0.2.1.apk`，打开后就是同一个控制台（原生 WebView + 前台服务，切后台不中断）。

### 方式二：命令行

房主选择预设或直接指定端口：

```bash
# Minecraft Java：自动监听日志里的「对局域网开放」端口
lanlink host --preset minecraft-java --mc-dir ~/.minecraft --auto-lan

# 其他游戏直接选预设
lanlink host --preset terraria
lanlink host --preset palworld

# 完全自定义：任意 TCP / UDP 端口或范围
lanlink host --tcp 8080,9000 --udp 7777-7778 --discovery 4445 --app "我的服务"
```

终端会打印邀请码和二维码。把它发给朋友，朋友执行：

```bash
lanlink join --offer "LNK2-XXXXXX-XXXXXX-..."
```

玩家端会打印每个端口的本地映射：

```
本地映射：
  tcp       对方端口 25565 → 本地 127.0.0.1:25565
  udp       对方端口 19132 → 本地 127.0.0.1:19132
```

把玩家端生成的 **应答码** 发回房主，房主粘贴后回车，双方自动打通。然后在游戏里连接打印出的本地地址即可。

### 同一 WiFi 的朋友也想玩？

玩家端启动时开启局域网广播桥：

```bash
lanlink join --offer "..." --lan
```

这样同一 WiFi 下、支持「局域网发现」的游戏（如 Minecraft Java）会直接在多人游戏列表里看到这个房间，无需手动填地址（会监听 `0.0.0.0`，请确认你信任当前网络）。

---

## 内置预设

运行 `lanlink presets` 可查看完整列表。常用预设：

| ID | 名称 | 端口 |
| --- | --- | --- |
| `minecraft-java` | Minecraft Java 版 | `tcp:25565` + 发现 `4445` |
| `minecraft-bedrock` | Minecraft 基岩版 | `udp:19132` |
| `terraria` | 泰拉瑞亚 | `tcp:7777` |
| `stardew-valley` | 星露谷物语 | `tcp:24642` |
| `among-us` | Among Us | `udp:22023` |
| `cs2` | CS2 / CS:GO | `udp:27015-27020`, `tcp:27015` |
| `l4d2` | 求生之路 2 | `udp:27015,27020-27021` |
| `valheim` | 英灵神殿 | `udp:2456-2457` |
| `palworld` | 幻兽帕鲁 | `udp:8211` |
| `ark` | 方舟：生存进化 | `udp:7777-7778,27015` |
| `rust` | 腐蚀 | `udp:28015-28016` |
| `factorio` | 异星工厂 | `udp:34197` |
| `7dtd` | 七日杀 | `udp+tcp:26900-26903` |
| `openttd` / `warcraft3` / `satisfactory` / `mindustry` | 其他联机游戏 | 见 `lanlink presets` |
| `custom` | 自定义端口 | 任意 TCP / UDP / 范围 |

所有预设都可以在网页或命令行里继续追加自定义端口；`--tcp` / `--udp` 也支持直接写 `tcp:8080`、`udp:19132` 前缀。

---

## 命令参考

```
lanlink ui      [--addr 127.0.0.1:8765] [--no-open]
lanlink host    --preset <游戏ID> [--tcp 7777] [--udp 27015-27020]
                [--discovery 4445] [--app 名称]
                [--mc-dir DIR] [--mc-port 25565] [--auto-lan=true]
                [--udp-port N] [--advertise ip:port] [--no-stun] [--answer CODE]
lanlink join    [--offer CODE] [--lan] [--bind 0.0.0.0]
                [--udp-port N] [--advertise ip:port] [--no-stun] [--qr=true]
lanlink presets
lanlink version
```

- `--discovery`：需要桥接的局域网发现端口（UDP），支持逗号分隔。
- `--advertise`：手动补充公网地址（例如你知道自己的公网 IP，或做了端口映射）。
- `--no-stun`：关闭 STUN，仅用局域网 / IPv6 直连。
- `--udp-port`：固定打洞使用的 UDP 端口，便于自己配置防火墙。
- `--lan`：加入端桥接局域网发现，并允许同网设备连接。

---

## 构建

需要 **Go 1.25+**。

```bash
# 桌面 / Termux / Android 内核二进制
./scripts/build-all.sh

# Android APK（需要 Android SDK + JDK 17~21）
ANDROID_HOME=/path/to/android-sdk VERSION=0.2.1 ./scripts/build-android.sh
```

产物：

- `dist/lanlink-<os>-<arch>`：各平台可执行文件
- `dist/lanlink-<version>.apk`：Android 安装包
- `release/lanlink-0.2.1.apk`：仓库内预构建的 Android 安装包

### Android 构建说明

- APK 内嵌的是 **纯 Go 内核**，以 `lib/arm64-v8a/liblanlink.so` 形式随包分发，App 由前台服务拉起它，WebView 再加载本地控制台。
- 目前只支持 **arm64-v8a**（2017 年之后绝大多数手机）。Go 的 32 位 Android 目标需要 NDK 外部链接，仓库暂未包含。
- APK 使用 **调试签名**，仅供自用与测试；如需上架请自行生成正式签名。
- d8 无法处理 JDK 22+ 生成的 class 文件，构建脚本会强制寻找 JDK 17~21（`JAVA17_HOME` 或 `/opt/jdk17`）。

---

## 目录结构

```
cmd/lanlink/         命令行入口（ui / host / join / presets）
internal/rules/      通用转发规则、端口范围解析、游戏预设
internal/ticket/     邀请码编解码 v2（应用名 + 规则 + 发现端口 + 随机密钥）
internal/stun/       最小 STUN 客户端（在已有 UDP 套接字上探测公网地址）
internal/p2p/        QUIC over UDP、同时打洞、HMAC 认证、TCP 流 / UDP 数据报
internal/mc/         Minecraft 专用工具（局域网查询、日志端口监听、Server List Ping）
internal/app/        房主 / 加入者会话状态机、多端口绑定、UDP 中继、发现桥
internal/web/        响应式控制台与本地 HTTP API（go:embed）
android/             Android 壳工程（Manifest + WebView + 前台服务）
scripts/             交叉编译与 APK 打包脚本
```

---

## API（本地控制台）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/status` | 当前模式、状态、邀请码、端口映射、日志 |
| GET | `/api/presets` | 内置游戏预设列表 |
| POST | `/api/host/start` | 创建房间，返回 Offer |
| POST | `/api/host/answer` | 提交 Answer，开始打洞 |
| POST | `/api/join/start` | 加入房间，返回 Answer 与本地端口映射 |
| POST | `/api/stop` | 停止当前会话 |
| GET | `/api/qr?text=` | 生成邀请码二维码 PNG |
| GET | `/api/mc/status?addr=` | 对 Minecraft 做 Server List Ping |

`/api/host/start` 支持 `preset`、`tcpPorts`、`udpPorts`、`discoveryPorts`、`appName` 等字段；旧版 v1 邀请码会提示升级到 v0.2.0。

---

## 已知限制

- **没有中转服务器**。打洞成功率取决于双方 NAT：两端都是「锥形 NAT」或至少一端有公网 / 全局 IPv6 时成功率最高；**对称 NAT、运营商级 NAT（CGNAT）** 可能无法直连。
- 打洞失败时工具会持续重试并在日志中提示；可以尝试：换用 IPv6、让双方连同一个 WiFi、或让其中一方在有公网 IP 的网络中开房。
- 邀请码默认 **10 分钟** 有效，过期请重新生成。
- 需要双方都能收发 UDP；部分公司 / 校园网会封锁 UDP。
- UDP 走 QUIC 数据报，单包上限约 **1150 字节**；发送超大 UDP 包的游戏可能不兼容，超限包会被丢弃并记录日志。
- 「局域网发现桥」只适用于通过广播 / 组播发现房间的游戏；基于官方服务器列表或 Steam 匹配的游戏无需该功能。
- Android 端目前仅提供 arm64 安装包，且未在真机上做自动化回归（构建与签名已通过校验）。

## 安全说明

- 游戏流量走 QUIC（TLS 1.3）加密；对端身份由邀请码中的随机密钥派生 HMAC 校验。
- 邀请码本身就是进入房间的凭证，**不要公开分享**；失效后立即停止房间。
- 开启 `--lan` 会把房间广播到当前局域网，并监听 `0.0.0.0`，请只在可信网络使用。

## 免责声明

本项目仅用于和朋友一起联机游戏或访问自己的服务，请遵守对应游戏与平台的最终用户许可协议，不要用于任何商业代服或未经授权的用途。
