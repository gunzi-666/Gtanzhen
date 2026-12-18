// Package api 提供 REST 接口、浏览器实时推送 WebSocket，以及内嵌的前端静态资源。
package api

import (
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"

	"probe/internal/server/hub"
	"probe/internal/server/store"
)

// Deps 是 API 层依赖的其它组件集合。
type Deps struct {
	Hub   *hub.Hub
	Store *store.Store

	Dispatcher        CommandDispatcher
	Cron              CronReloader
	OnServerDeleted   func(id uint64)
	TrustedProxies    []netip.Prefix
	AllowInsecureHTTP bool // 明文链路已确认可信，不再重复提示
	RequireHTTPS      bool // 强制拒绝非本机明文请求
}

// CommandDispatcher 抽象“向某台服务器下发一次性命令并等待结果”的能力。
type CommandDispatcher interface {
	RunCommand(serverID uint64, command string, timeout int) (string, error)
	Upgrade(serverID uint64, url string, timeout int) (string, error)
}

// API 聚合所有 HTTP 处理器。
type API struct {
	enrollment              enrollmentStore
	policyMu                sync.RWMutex
	codes                   codeStore
	loginLimit, statusLimit loginLimiter
	upgrades                sync.Map
	insecureWarned          atomic.Value // time.Time，明文访问提示的上次时间
	deps                    Deps
	sessions                *sessionStore
	statusSessions          *sessionStore // 状态页密码解锁会话
	pusher                  *pusher
	adminUser               string
	adminPass               string
}

// New 创建 API。
func New(deps Deps, adminUser, adminPass string) *API {
	a := &API{
		deps:           deps,
		sessions:       newSessionStore(),
		statusSessions: newSessionStore(),
		adminUser:      adminUser,
		adminPass:      adminPass,
	}
	a.pusher = newPusher(a)
	return a
}

// Routes 装配路由并返回 http.Handler。
// static 是内嵌前端的文件系统（可为 nil，此时只提供 API）。
func (a *API) Routes(static http.FileSystem) http.Handler {
	mux := http.NewServeMux()

	// Agent 接入。
	mux.HandleFunc("/api/agent", a.deps.Hub.HandleWS)
	mux.HandleFunc("/api/agent/enroll", a.handleEnroll)

	// 浏览器实时推送。
	mux.HandleFunc("/api/ws", a.pusher.handle)

	// 公开接口（无需登录；开启状态页密码后需先解锁）。
	mux.HandleFunc("/api/public/servers", a.handlePublicServers)
	mux.HandleFunc("/api/public/history", a.handleHistory)
	mux.HandleFunc("/api/public/unlock", a.handleStatusUnlock)

	// 认证。
	mux.HandleFunc("/api/login", a.handleLogin)
	mux.HandleFunc("/api/logout", a.handleLogout)
	mux.HandleFunc("/api/me", a.handleMe)
	mux.Handle("/api/admin/reauth", a.auth(http.HandlerFunc(a.handleReauth)))

	a.registerServerRoutes(mux)
	a.registerAlertRoutes(mux)
	a.registerMonitorRoutes(mux)
	a.registerCronRoutes(mux)
	a.registerSettingsRoutes(mux)
	a.registerSecurityRoutes(mux)

	// 前端静态资源（SPA fallback）。
	if static != nil {
		mux.Handle("/", spaHandler(static))
	}

	a.pusher.start()
	return a.protectHTTP(mux)
}
