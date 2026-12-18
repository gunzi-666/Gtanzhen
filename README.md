# Probe 探针监控

一个自研的轻量级服务器监控系统（面板 + Agent），使用 Go + WebSocket + Vue 3 实现。
设计上参考了哪吒探针的功能形态，但代码为完全重写，并**移除了 SSH / WebShell** 等高风险终端转发功能。

## 功能

- 实时指标监控：CPU、内存、磁盘、网络速率/累计流量、负载、TCP/UDP 连接数、进程数、运行时长。
- 历史图表：分钟级 / 小时级降采样，保留策略自动清理。
- 服务可用性监控：ICMP Ping、TCP 端口、HTTP(S) 探测，由指定 Agent 发起。
- 告警引擎：滑动窗口（持续时长）规则 + 触发/恢复状态机 + 离线告警。
- 通知渠道：Telegram、邮件（SMTP）、通用 Webhook（支持请求体模板）。
- 计划任务与远程执行：cron 定时下发命令、面板即时执行控制台。
- 月流量统计：处理 Agent 重启导致的计数器回退。
- 公开状态页 + 管理后台（单管理员账号 + Session 鉴权）。
- 单二进制部署：前端通过 `go:embed` 内嵌进面板二进制。

Linux Agent 从 `/proc/net/sockstat` 和 `/proc/net/sockstat6` 读取连接数，避免逐进程扫描文件描述符。TCP 统计 IPv4、IPv6 的在用套接字和 TIME_WAIT，UDP 统计两个地址族的在用套接字。多个套接字复用同一端口时，数值可能高于旧版按端点去重的结果。

状态页三种视图都显示实时 TCP、UDP 数量。展开服务器并选择「TCP / UDP」可对比两条历史曲线，近 1、6、24 小时按分钟取平均，近 7 天按已完成的小时取平均。升级面板后才开始保存连接数历史。阴影标出缺测区间，实线连接前后两个有效读数，仅表示趋势。未采样的时间点不补零，真实零值显示为 0。

## 服务器分组

- 添加或编辑服务器时可以选择已有分组，或输入新组名。在列表点组名可直接移动单台服务器。
- 搜索或筛选后，勾选多台服务器，点击「移动到分组」。表头复选框只选中本次筛选结果，改变筛选条件会清空选择。推荐名称来自共同的节点名称前缀或标签，确认后才生效。
- 进入「分组管理」可以新建分组并选择成员。点击组名可查看成员。整组重命名、合并、解散会影响该组的所有服务器，包括隐藏的服务器。解散仅将成员移至「未分组」，保留服务器及其历史。最后一台服务器移走后，空组自动消失。

状态页在后台暂停订阅，重新可见时立即请求快照并重新连接。长时间没有收到推送时，页面会通过 HTTP 补拉并自动重连。

## 换机与流量校正

换机前请先停用旧机的 Agent，在后台为原条目轮换密钥，再复制新的安装命令到新机。轮换会断开旧连接并使旧密钥和领用码失效，不会清空已统计的流量。同一密钥同时只接受一个活跃连接。若要同时监控两台机器，请分别添加服务器。

建议先备份数据库，再按下文升级面板和 Agent。新版面板保留当前账期已累计的流量。换机、重启 Agent 或开始新账期时，第一条有效读数只用作起点。新版 Agent 按网卡分别累计增量，同一进程断线重连时可以接续计数。旧版 Agent 缺少采集器标识，每次重连都会重新确定起点，断线期间的流量可能漏计。

面板不会自动改写已存的异常总量。若历史读数已误计入本期，请在后台「服务器」中点击「校正流量」，按账单填写本期入站和出站总量（GiB）并确认。两项都填 0 会清零本期，其他账期不受影响。校正后从下一条有效读数继续统计。各网卡的流量会相加，经过本机回环、网桥或隧道的流量可能与服务商的计费口径不同。

单张网卡的计数突然回落时，先保留之前的高位。若下一次恢复，只计算真正增加的部分。低位持续增长时按重置处理。入站和出站各自判断。修改重置日会使用独立的起始日期，已有同一起始日期的账期保留原累计量。

## 架构

```
Agent (被控端)  --WebSocket-->  Server (面板)  <--HTTP/WS-->  浏览器
  gopsutil 采集                  Hub 连接池
  任务执行器                     SQLite 存储 + 降采样
                                 告警引擎 / 监控调度 / 计划任务
```

- 通信协议：自定义 JSON 消息信封（见 `internal/protocol`）。
- 存储：SQLite（WAL 模式），`store` 层集中所有 SQL，便于以后替换为 PostgreSQL。

## 升级前请先阅读

1. **先备份 SQLite 数据库**。建议使用 SQLite 在线备份或停服后完整备份，妥善保管其中的敏感配置。新版自动扩充表结构，按升级时各节点的重置日，把旧月份键补成完整账期起始日期。旧库没有保留历次重置日，无法还原已串账的历史。回退到旧版需同时恢复匹配的数据库备份。
2. **先部署 HTTPS 反代**。生产环境使用 HTTPS 和 WSS。保留浏览器的 Host（含非默认端口），支持 WebSocket 升级，覆盖 X-Forwarded-Proto 和 X-Forwarded-For。在面板用 `PROBE_TRUSTED_PROXIES` 或 `-trusted-proxies` 明确列出直连反代地址或 CIDR，逗号分隔。仅允许反代访问后端端口。浏览器与 API 同源，前端开发用 Vite 代理。
3. **先升级面板，再逐台升级 Agent**。旧版 Agent 升级前照常上报，远程命令、计划任务和一键升级也继续可用：面板会按连接自动选择签名版本，旧连接沿用 v1 格式，两端都是新版后才用 v2。第一次迁移请使用本版管理脚本，不要用旧版菜单覆盖新配置。新装面板的初始密码至少 12 字节；升级时沿用的短口令只提示不阻断，请尽快在后台修改。后台已设置的凭据优先。
4. **检查签名公钥**。使用发行方通过独立可信渠道提供的 Ed25519 公钥，设置 `PROBE_UPGRADE_KEY_FILE` 指向 PKIX PEM 文件。脚本会将其固定为实例目录下的 `upgrade.pub`。未固定公钥的实例按旧方式升级，只提示不验证签名；固定公钥后不允许降级到无签名更新，制品被改动或签名缺失一律拒绝。
5. **检查旧凭据**。旧安装脚本可能把凭据写入服务配置或命令行。迁移后请轮换原密钥、检查服务配置及既有日志。安装命令依赖对应版本的安装脚本和已发布二进制，测试分支与旧版 Release 不要混用。

## 访问与任务安全

- 跨机明文 HTTP/WS 默认放行，但面板每小时记一次警告，Agent 启动时也会提示。明文会暴露身份和通信内容，公网务必配置 HTTPS 反代并用 `-trusted-proxies` 列出反代地址。确认链路可信后可用 `-allow-insecure-http`（或 `PROBE_ALLOW_INSECURE_HTTP=1`）关闭提示；要彻底拒绝非本机明文请求，用 `-require-https`（或 `PROBE_REQUIRE_HTTPS=1`）。
- 状态页密码或保护策略变化时，旧访客授权和实时连接失效。退出时同时注销当前浏览器的管理员和访客会话。登录验证超过 15 分钟后，后台写操作和按需读取密钥需要再验证管理员密码。安全配置读取失败时拒绝放行。
- 公开页面隐藏节点和停用监控的历史同步隐藏。服务监控只展示必要的结果摘要。管理员列表不再批量返回完整密钥。通知渠道编辑时，敏感字段留空保留原值，更改接收目标时需要重新设置。
- 命令和自升级使用独立于旧版的 v2 消息格式。HMAC-SHA256 覆盖任务类型、目标、连接随机标识、超时、任务 ID、时间和随机串。签名有效期 5 分钟，最多允许时钟领先 30 秒。去重表最多容纳 4096 条有效任务，满时拒绝新任务。Agent 重连时产生新连接标识。
- 使用 `-disable-command` 或 `-disable-upgrade` 可分别禁用远程命令和面板自升级。Agent 和计划任务各有限制并发的机制。单个命令默认 60 秒超时，输出上限 1 MiB，必要时还会缩短以适应消息帧。即时结果仅在当次响应显示，提醒和新任务日志不含命令原文或输出。
- 原有日志仍在数据库中。可选设置 `PROBE_LOG_RETENTION_DAYS` 为正整数，按天自动清理过期任务日志和告警事件，启用前请备份。默认不删除这两类历史。

## 一键部署（推荐）

> 前提：已在 GitHub 上打过 tag 触发 Release，生成了各平台二进制。

### 部署面板（Linux）

```bash
curl -fsSL https://raw.githubusercontent.com/gunzi-666/Gtanzhen/main/scripts/install-server.sh -o install-server.sh && sudo PROBE_TRUSTED_PROXIES=127.0.0.1 bash install-server.sh
```

> 注意：不要用 `sudo bash <(curl ...)` 的写法（sudo 会关闭进程替换的文件描述符导致报 `/dev/fd/63: No such file or directory`），也不要用 `curl | sudo bash` 管道（脚本有交互式输入）。

示例假设反代与面板同机且来源为 127.0.0.1，请按实际反代配置。可通过 `PORT`、`ADMIN_USER`、`PROBE_PASS_FILE`、`REPO`、`VERSION` 自定义。初次安装留空会随机生成口令，保存在仅所有者可读的 `/opt/probe/admin.pass`。脚本同时安装 `gtanzhen` 管理命令。

### 管理命令 gtanzhen

部署面板后（或单独安装），在服务器上输入 `gtanzhen` 即可唤出交互式管理菜单：

```bash
# 若面板脚本已装则直接：
sudo gtanzhen
# 或单独安装管理命令：
curl -fsSL https://raw.githubusercontent.com/gunzi-666/Gtanzhen/main/scripts/gtanzhen.sh -o gtanzhen.sh && sudo bash gtanzhen.sh
```

菜单功能：安装/升级/卸载面板与 Agent、修改面板配置（端口/账号/密码）、启停与查看实时日志、显示面板与 Agent 版本。Agent 支持多实例（同机连多个面板），升级会先备份旧二进制，失败自动回滚。

### 上线 Agent（Linux）

1. 在「服务器 → 安装设置」填写受信任的 GitHub 仓库和对外地址，例如 `wss://monitor.example.com/api/agent`。请确认 HTTPS 代理也转发同一路径下的 `/enroll` 请求。
2. 在对应服务器点击「一键命令」，在目标机上执行。命令使用 5 分钟内有效的单次领用码。重新复制、轮换密钥或注销当前登录会使旧码失效。请勿分享剪贴板内容。长期密钥通过管道交给脚本，存入仅所有者可读的 `agent.secret` 文件。
3. 若需手动安装，先把密钥写入受限文件，再从可信来源取得安装脚本。需要多实例时设置不同的 `--name`。可用以下命令安装命名实例。

```bash
sudo PROBE_UPGRADE_KEY_FILE=/etc/probe/release.pub PROBE_SECRET_FILE=/etc/probe/agent.secret bash scripts/install-agent.sh wss://monitor.example.com/api/agent --name hk
```

默认服务为 `probe-agent`，命名实例为 `probe-agent-hk`。管理脚本与两个安装入口依赖匹配版本的 `scripts/installer-v2.sh`。同目录找不到时会通过 HTTPS 获取，并先核对入口固定的 SHA-256 摘要。修改公共实现需同步更新三个入口及运行 `bash scripts/tests/install.sh`。

## 自动构建与发布（CI）

仓库包含 [.github/workflows/release.yml](.github/workflows/release.yml)：推送形如 `v1.0.0` 的 tag 时，自动构建前端、交叉编译六个平台（linux amd64/arm64/arm、windows amd64、darwin amd64/arm64）的面板与 Agent 二进制，并发布到 GitHub Release（含 `checksums.txt`）。

```bash
git tag v1.0.0
git push origin v1.0.0
```

### 为发布制品签名

发布工作流产生的校验和只用于核对文件内容。维护者需在受信任的签名环境对本次发布的原始文件签名，并将同名 `.sig` 文件加入对应 Release。密钥和签名操作由发行方控制，私钥不得存入仓库或发布目录。使用 OpenSSL 3：

```bash
PROBE_SIGNING_KEY_FILE=/secure/release-key.pem bash scripts/sign-release.sh dist-bin/probe-{agent,server}-*
```

签名绑定 SHA-256 摘要和对应平台文件名。未提供可信公钥、缺少签名、文件被改动或校验失败时，Agent 拒绝远程更新。不要直接信任与待验证制品同时下载的未知公钥。

## 快速开始（手动构建）

### 1. 构建

需要 Go 1.25+ 与 Node.js 18+。

```bash
# 构建前端
cd web
npm install
npm run build
cd ..

# 构建面板（内嵌前端）
go build -o probe-server ./cmd/server

# 构建 Agent
go build -o probe-agent ./cmd/agent
```

Windows PowerShell 下分别执行上述命令即可（不要使用 `&&` 连接）。

### 2. 启动面板

```bash
probe-server -addr 127.0.0.1:8008 -db probe.db -user admin -pass-file /etc/probe/admin.pass
```

也可用 `PROBE_ADDR`、`PROBE_DB`、`PROBE_USER` 和 `PROBE_PASS_FILE`。凭据文件在 Unix 上使用 0600 或 0400 权限。

在本机打开 `http://127.0.0.1:8008` 查看状态页，`#/login` 进入管理后台。

### 3. 添加服务器并部署 Agent

1. 后台「服务器」页点击「添加服务器」，复制生成的 secret。
2. 在目标机器运行：

```bash
probe-agent -server wss://monitor.example.com/api/agent -secret-file /etc/probe/agent.secret
```

可选参数：`-period` 上报间隔（秒）、`-disable-command` 禁用远程执行。
也支持环境变量 `PROBE_SERVER` 和 `PROBE_SECRET_FILE`。

## 开发

前端开发（热更新，API 代理到 :8008）：

```bash
cd web
npm run dev
```

## 目录结构

```
cmd/server        面板入口
cmd/agent         Agent 入口
internal/protocol 通信协议（两端共用）
internal/agent    采集、连接、任务执行
internal/server/hub      Agent 连接管理
internal/server/store    SQLite 存储 + 降采样
internal/server/alert    告警引擎 + 通知渠道
internal/server/monitor  服务监控调度
internal/server/task     任务下发与结果回收
internal/server/cron     计划任务调度
internal/server/api      REST + 浏览器 WS 推送 + 内嵌前端
web               Vue 3 前端
```
