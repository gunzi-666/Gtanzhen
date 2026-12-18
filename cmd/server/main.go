// 面板 Server 入口。
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"probe/internal/protocol"
	"probe/internal/server/alert"
	"probe/internal/server/api"
	"probe/internal/server/cron"
	"probe/internal/server/expiry"
	"probe/internal/server/hub"
	"probe/internal/server/monitor"
	"probe/internal/server/store"
	"probe/internal/server/task"
	"probe/internal/server/tgbot"
	"probe/web"
)

// version 由构建时通过 -ldflags "-X main.version=..." 注入。
var version = "dev"

func main() {
	addr := flag.String("addr", envOr("PROBE_ADDR", ":8008"), "监听地址")
	dbPath := flag.String("db", envOr("PROBE_DB", "probe.db"), "SQLite 数据库路径")
	adminUser := flag.String("user", envOr("PROBE_USER", "admin"), "管理员用户名")
	adminPass := flag.String("pass", os.Getenv("PROBE_PASS"), "初始管理员密码，推荐改用 -pass-file")
	passFile := flag.String("pass-file", os.Getenv("PROBE_PASS_FILE"), "初始管理员密码文件")
	proxyList := flag.String("trusted-proxies", os.Getenv("PROBE_TRUSTED_PROXIES"), "可信反向代理 IP 或 CIDR，以逗号分隔")
	insecure := flag.Bool("allow-insecure-http", os.Getenv("PROBE_ALLOW_INSECURE_HTTP") == "1", "确认明文链路可信，关闭明文访问提示")
	requireHTTPS := flag.Bool("require-https", os.Getenv("PROBE_REQUIRE_HTTPS") == "1", "强制拒绝非本机的明文 HTTP/WS 请求")
	period := flag.Int("period", 2, "Agent 上报间隔（秒）")
	showVersion := flag.Bool("version", false, "打印版本号并退出")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}

	restrictFiles()
	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer st.Close()
	password, err := bootstrapPassword(st, *adminPass, *passFile)
	if err != nil {
		log.Fatal(err)
	}
	proxies, err := api.ParseTrustedProxies(*proxyList)
	if err != nil {
		log.Fatal(err)
	}
	if *insecure {
		log.Print("警告：已显式允许非本机明文 HTTP/WS")
	}
	if *requireHTTPS {
		log.Print("已开启 HTTPS 强制模式：非本机的明文请求将被拒绝")
	}

	agg := store.NewAggregator(st)
	st.RollupWorker(agg)

	h := hub.New(st.AuthBySecret, *period)
	engine := alert.NewEngine(st, h)
	h.SetMetricsHandler(func(serverID uint64, m protocol.Metrics) {
		agg.Add(serverID, m)
		engine.OnMetrics(serverID, m)
	})
	h.OfflineWatcher(func(serverID uint64) {
		engine.OnOffline(serverID)
	})
	h.SetOnlineHandler(func(serverID uint64, fresh bool) {
		// 记录上线时间，并判断是否为该机首次上线。
		first, err := st.MarkOnline(serverID)
		if fresh {
			// 内存无状态：只有确认从未上线过才通知（首次上线），
			// 否则是面板重启后的回连，静默处理避免群发。
			if err == nil && first {
				engine.OnOnline(serverID, true)
			}
			return
		}
		engine.OnOnline(serverID, false)
	})
	h.SetConnectHandler(func(serverID uint64, ip string) {
		// 每次接入都持久化来源 IP，离线/面板重启后后台仍能看到。
		engine.ForgetServer(serverID)
		_ = st.SaveLastIP(serverID, ip)
	})
	h.SetHostIPHandler(func(serverID uint64, ipv4, ipv6 string) {
		// 持久化 Agent 自测的公网 IPv4/IPv6（双栈机器两个都记录）。
		_ = st.SaveHostIPs(serverID, ipv4, ipv6)
	})

	// 任务管理器：下发探测/命令并回收结果。
	tm := task.NewManager(h, st.SecretOf)
	h.SetTaskResultHandler(tm.OnResult)

	// 服务监控调度与计划任务调度。
	monitor.New(st, tm).Run()
	cronRunner := cron.New(st, tm)
	cronRunner.Start()

	// 服务器到期每日 TG 提醒。
	expiry.Run(st)

	// TG Bot 命令查询（/overview、/server）。
	tgbot.Run(st, h)

	deps := api.Deps{
		Hub: h, Store: st, Dispatcher: tm, Cron: cronRunner,
		TrustedProxies: proxies, AllowInsecureHTTP: *insecure, RequireHTTPS: *requireHTTPS,
		OnServerDeleted: func(id uint64) {
			agg.ForgetServer(id)
			engine.ForgetServer(id)
		},
	}
	a := api.New(deps, *adminUser, password)

	handler := a.Routes(web.Dist())

	log.Printf("probe server %s listening on %s (admin user: %s)", version, *addr, *adminUser)
	server := http.Server{Addr: *addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 90 * time.Second}
	if err := server.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
