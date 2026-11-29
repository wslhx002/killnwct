# MCTunnel · 我的世界 Java 版 P2P 联机穿透

一个 **手机 / 电脑双端通用** 的内网穿透工具，专为 **Minecraft Java 版** 联机设计。

不需要公网服务器、不需要内网穿透账号：双方交换两段「邀请码」后，工具通过 UDP 打洞建立 **QUIC 加密直连**，把远方的 Minecraft 世界变成你本机的 `127.0.0.1:25565`。

- **纯 P2P**：没有中转流量，延迟取决于你和朋友之间的网络质量
- **双端通用**：Windows / macOS / Linux 桌面程序 + Android APK，内置响应式网页控制台
- **内置联机工具**：自动识别「对局域网开放」端口、自动读取世界名称、局域网广播桥、服务器状态检测
- **一条命令 / 一个网页**：不用改配置文件，扫码或复制粘贴邀请码即可

---

## 它是怎么工作的

```
        房主（运行 Minecraft 的电脑/手机）                玩家（你的电脑/手机）
 ┌─────────────────────────────────────┐        ┌─────────────────────────────────────┐
 │  Minecraft 服务端 / 对局域网开放      │        │  Minecraft 客户端                     │
 │            │ TCP                    │        │            │ 连接 127.0.0.1:25565     │
 │            ▼                        │        │            ▼                        │
 │   mctunnel host  ──┐                │        │   mctunnel join  ◄──┐                │
 └────────────────────┼────────────────┘        └────────────────────┼────────────────┘
                      │   QUIC over UDP（打洞后的直连，TLS 1.3 加密）  │
                      └──────────────────  P2P  ────────────────────┘
```

1. **房主生成 Offer**：在同一个 UDP 套接字上用 STUN 探测公网地址，加上局域网 IPv4 / 全局 IPv6，得到一组候选地址，连同随机密钥编码成邀请码。
2. **玩家生成 Answer**：粘贴 Offer 后，玩家也收集自己的候选地址，生成应答码并立即开始向房主的候选地址发包。
3. **双方打洞**：房主粘贴 Answer 后，两边同时向对方候选地址发送 QUIC 握手包，穿透双方的 NAT。
4. **身份校验**：连接建立后，用邀请码里的随机密钥做一次 HMAC 校验，防止别人连到你的房间。
5. **转发游戏流量**：玩家本机监听 `127.0.0.1:25565`，每个 TCP 连接映射为一条 QUIC 双向流，房主再把它转发到本机 Minecraft 端口。

> 邀请码 = 地址 + 一次性密钥，**只发给要一起玩的人**。

---

## 快速开始

### 方式一：网页控制台（推荐，电脑与手机通用）

**电脑**：下载对应平台的可执行文件后运行

```bash
# Linux / macOS
./mctunnel-linux-amd64 ui
# Windows
mctunnel-windows-amd64.exe ui
```

浏览器会自动打开 `http://127.0.0.1:8765`。若在手机上用浏览器操作，可监听局域网地址：

```bash
mctunnel ui --addr 0.0.0.0:8765
```

**Android**：安装 `release/mctunnel-0.1.0.apk`，打开后就是同一个控制台（原生 WebView + 前台服务，切后台不中断）。

### 方式二：命令行

```bash
# 房主：自动监听游戏日志里的「对局域网开放」端口
mctunnel host --mc-dir ~/.minecraft --auto-lan
# 专用服务器也可以直接指定端口
mctunnel host --mc-port 25565
```

终端会打印邀请码和二维码。把它发给朋友，朋友执行：

```bash
mctunnel join --offer "MCTB-XXXXXX-XXXXXX-..."
```

玩家端会打印：

```
本地服务器地址: 127.0.0.1:25565
```

把玩家端生成的 **应答码** 发回房主，房主粘贴后回车，双方自动打通。然后在 Minecraft 里「多人游戏 → 添加服务器」，地址填 `127.0.0.1:25565` 即可。

### 同一 WiFi 的朋友也想玩？

玩家端启动时开启局域网广播桥：

```bash
mctunnel join --offer "..." --lan
```

这样同一 WiFi 下的其他 Minecraft 客户端会直接在「多人游戏」列表里看到这个房间，无需手动填地址（需要监听 `0.0.0.0`，请确认你信任当前网络）。

---

## 我的世界适配细节

| 场景 | 用法 |
| --- | --- |
| 单人游戏「对局域网开放」 | `host --mc-dir <你的 .minecraft 目录> --auto-lan`，工具会自动读取 `logs/latest.log` 中的 `Started serving on <端口>`，并自动获取世界名称 |
| 专用服务器 | `host --mc-port 25565`（或你的 `server.properties` 端口） |
| 任意 Java 版客户端 | 玩家端纯 TCP 透传，兼容所有 Java 版与大多数模组 |
| 检查是否真的连上 | 网页控制台点「测试连接」，或 `GET /api/mc/status?addr=127.0.0.1:25565` |

控制台内置的联机工具会显示：运行状态、公网地址、本地 UDP 端口、候选地址、世界名称、实时日志。

---

## 命令参考

```
mctunnel ui    [--addr 127.0.0.1:8765] [--no-open]
mctunnel host  [--mc-dir DIR] [--mc-port 25565] [--auto-lan=true]
               [--udp-port N] [--advertise ip:port] [--no-stun] [--answer CODE]
mctunnel join  [--offer CODE] [--local-port 25565] [--lan]
               [--bind 127.0.0.1] [--udp-port N] [--advertise ip:port] [--no-stun]
mctunnel version
```

- `--advertise`：手动补充公网地址（例如你知道自己的公网 IP，或做了端口映射）。
- `--no-stun`：关闭 STUN，仅用局域网 / IPv6 直连。
- `--udp-port`：固定打洞使用的 UDP 端口，便于自己配置防火墙。

---

## 构建

需要 **Go 1.25+**。

```bash
# 桌面 / Termux / Android 内核二进制
./scripts/build-all.sh

# Android APK（需要 Android SDK + JDK 17~21）
ANDROID_HOME=/path/to/android-sdk ./scripts/build-android.sh
```

产物：

- `dist/mctunnel-<os>-<arch>`：各平台可执行文件
- `dist/mctunnel-<version>.apk`：Android 安装包
- `release/mctunnel-0.1.0.apk`：仓库内预构建的 Android 安装包

### Android 构建说明

- APK 内嵌的是 **纯 Go 内核**，以 `lib/arm64-v8a/libmctunnel.so` 形式随包分发，App 由前台服务拉起它，WebView 再加载本地控制台。
- 目前只支持 **arm64-v8a**（2017 年之后绝大多数手机）。Go 的 32 位 Android 目标需要 NDK 外部链接，仓库暂未包含。
- APK 使用 **调试签名**，仅供自用与测试；如需上架请自行生成正式签名。
- d8 无法处理 JDK 22+ 生成的 class 文件，构建脚本会强制寻找 JDK 17~21（`JAVA17_HOME` 或 `/opt/jdk17`）。

---

## 目录结构

```
cmd/mctunnel/        命令行入口（ui / host / join）
internal/ticket/     邀请码编解码（Base32 + CRC32 + 随机密钥）
internal/stun/       最小 STUN 客户端（在已有 UDP 套接字上探测公网地址）
internal/p2p/        QUIC over UDP、同时打洞、HMAC 认证、TCP 流代理
internal/mc/         局域网广播协议、日志端口监听、Server List Ping、广播桥
internal/app/        房主 / 加入者会话状态机与自动重连
internal/web/        响应式控制台与本地 HTTP API（go:embed）
android/             Android 壳工程（Manifest + WebView + 前台服务）
scripts/             交叉编译与 APK 打包脚本
```

---

## API（本地控制台）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/status` | 当前模式、状态、邀请码、日志 |
| POST | `/api/host/start` | 创建房间，返回 Offer |
| POST | `/api/host/answer` | 提交 Answer，开始打洞 |
| POST | `/api/join/start` | 加入房间，返回 Answer 与本地地址 |
| POST | `/api/stop` | 停止当前会话 |
| GET | `/api/qr?text=` | 生成邀请码二维码 PNG |
| GET | `/api/mc/status?addr=` | 对 Minecraft 做 Server List Ping |

---

## 已知限制

- **没有中转服务器**。打洞成功率取决于双方 NAT：两端都是「锥形 NAT」或至少一端有公网 / 全局 IPv6 时成功率最高；**对称 NAT、运营商级 NAT（CGNAT）** 可能无法直连。
- 打洞失败时工具会持续重试并在日志中提示；可以尝试：换用 IPv6、让双方连同一个 WiFi、或让其中一方在有公网 IP 的网络中开房。
- 邀请码默认 **10 分钟** 有效，过期请重新生成。
- 需要双方都能收发 UDP；部分公司 / 校园网会封锁 UDP。
- Android 端目前仅提供 arm64 安装包，且未在真机上做自动化回归（构建与签名已通过校验）。

## 安全说明

- 游戏流量走 QUIC（TLS 1.3）加密；对端身份由邀请码中的随机密钥派生 HMAC 校验。
- 邀请码本身就是进入房间的凭证，**不要公开分享**；失效后立即停止房间。
- 开启 `--lan` 会把房间广播到当前局域网，并监听 `0.0.0.0`，请只在可信网络使用。

## 免责声明

本项目仅用于和朋友一起游玩 Minecraft Java 版，请遵守 Mojang / Microsoft 的最终用户许可协议，不要用于任何商业代服或未经授权的用途。
