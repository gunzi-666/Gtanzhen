// 面板 Server 入口。
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"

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
	adminPass := flag.String("pass", envOr("PROBE_PASS", "admin"), "管理员密码")
	period := flag.Int("period", 2, "Agent 上报间隔（秒）")
	showVersion := flag.Bool("version", false, "打印版本号并退出")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}

	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer st.Close()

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
		OnServerDeleted: func(id uint64) {
			agg.ForgetServer(id)
			engine.ForgetServer(id)
		},
	}
	a := api.New(deps, *adminUser, *adminPass)

	handler := a.Routes(web.Dist())

	log.Printf("probe server %s listening on %s (admin user: %s)", version, *addr, *adminUser)
	if err := http.ListenAndServe(*addr, handler); err != nil {
		log.Fatal(err)
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
