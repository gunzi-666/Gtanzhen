package api

import (
	"cmp"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// registerSettingsRoutes 装配站点设置相关路由。
func (a *API) registerSettingsRoutes(mux *http.ServeMux) {
	mux.Handle("/api/admin/settings", a.auth(http.HandlerFunc(a.handleSettings)))
	// 公开：站点名与状态页背景（锁屏界面也需要，故不做密码拦截）。
	mux.HandleFunc("/api/public/site", a.handlePublicSite)
}

// 设置项的键名。
const (
	settingRepo          = "github_repo"           // GitHub 仓库 owner/name，用于生成一键安装命令
	settingPublicURL     = "public_ws_url"         // 面板对外 WS 地址，例如 ws://1.2.3.4:8008/api/agent
	settingAgentName     = "agent_name"            // Agent 实例名，多面板共存时用于区分 systemd 服务
	settingExpireEnabled = "expire_notify_enabled" // 到期 TG 提醒开关（"1"/"0"）
	settingExpireTime    = "expire_notify_time"    // 每日提醒时间，格式 HH:MM
	settingSiteName      = "site_name"             // 站点名称，显示在状态页标题
	settingStatusBG      = "status_background"     // 状态页背景图 URL，空 = 纯色背景
)

// handlePublicSite 返回状态页需要的站点外观信息。
func (a *API) handlePublicSite(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"site_name":         a.deps.Store.GetSetting(settingSiteName, "探针监控"),
		"status_background": a.deps.Store.GetSetting(settingStatusBG, ""),
	})
}

func (a *API) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		current, err := a.deps.Store.AllSettings()
		if err != nil {
			writeError(w, 503, "配置读取失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"github_repo":             current[settingRepo],
			"public_ws_url":           current[settingPublicURL],
			"agent_name":              current[settingAgentName],
			"expire_notify_enabled":   current[settingExpireEnabled] == "1" && a.tgBound(),
			"expire_notify_time":      cmp.Or(current[settingExpireTime], "09:00"),
			"status_password_enabled": current[settingStatusPwEnabled] == "1",
			"status_password_set":     current[settingStatusPwHash] != "",
			"site_name":               current[settingSiteName],
			"status_background":       current[settingStatusBG],
		})
	case http.MethodPut:
		// 只修改当前设置页显式提交的字段，避免跨标签覆盖草稿。
		var body struct {
			GithubRepo            *string `json:"github_repo"`
			PublicWSURL           *string `json:"public_ws_url"`
			AgentName             *string `json:"agent_name"`
			ExpireNotifyEnabled   *bool   `json:"expire_notify_enabled"`
			ExpireNotifyTime      *string `json:"expire_notify_time"`
			StatusPasswordEnabled *bool   `json:"status_password_enabled"`
			StatusPassword        string  `json:"status_password"`
			SiteName              *string `json:"site_name"`
			StatusBackground      *string `json:"status_background"`
		}
		if err := readJSON(r, &body); err != nil {
			writeError(w, 400, "bad request")
			return
		}
		pairs := make(map[string]string)
		for key, field := range map[string]*string{
			settingRepo: body.GithubRepo, settingPublicURL: body.PublicWSURL, settingAgentName: body.AgentName,
			settingSiteName: body.SiteName, settingStatusBG: body.StatusBackground,
		} {
			if field != nil {
				pairs[key] = strings.TrimSpace(*field)
			}
		}
		if v := pairs[settingRepo]; v != "" && !validRepo.MatchString(v) {
			writeError(w, 400, "仓库名应为 owner/name")
			return
		}
		if v := pairs[settingAgentName]; v != "" && !validAgentName.MatchString(v) {
			writeError(w, 400, "实例名仅支持字母、数字、下划线和短横线")
			return
		}
		if v := pairs[settingPublicURL]; v != "" {
			u, err := url.Parse(v)
			if err != nil || u.Hostname() == "" || !strings.HasSuffix(u.Path, "/api/agent") || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Scheme != "wss" && !(u.Scheme == "ws" && (a.deps.AllowInsecureHTTP || isLocalHost(u.Hostname()))) {
				writeError(w, 400, "请使用以 /api/agent 结尾的 wss:// 地址，不能包含凭据、查询或片段")
				return
			}
		}
		if body.ExpireNotifyTime != nil {
			value := *body.ExpireNotifyTime
			if value == "" {
				value = "09:00"
			}
			if _, err := time.Parse("15:04", value); err != nil {
				writeError(w, 400, "提醒时间格式应为 HH:MM")
				return
			}
			pairs[settingExpireTime] = value
		}
		if body.StatusPassword != "" {
			if len(body.StatusPassword) < 8 || len(body.StatusPassword) > 72 {
				writeError(w, 400, "状态页密码长度应为 8 至 72 字节")
				return
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(body.StatusPassword), bcrypt.DefaultCost)
			if err != nil {
				writeError(w, 500, "密码保存失败")
				return
			}
			pairs[settingStatusPwHash] = string(hash)
		}
		a.policyMu.Lock()
		defer a.policyMu.Unlock()
		if body.ExpireNotifyEnabled != nil {
			if *body.ExpireNotifyEnabled && !a.tgBound() {
				writeError(w, 412, "开启到期提醒前请先绑定 Telegram Bot")
				return
			}
			pairs[settingExpireEnabled] = settingBool(*body.ExpireNotifyEnabled)
		}
		if body.StatusPasswordEnabled != nil {
			if *body.StatusPasswordEnabled && pairs[settingStatusPwHash] == "" {
				hash, _, err := a.deps.Store.LookupSetting(settingStatusPwHash)
				if err != nil {
					writeError(w, 503, "配置读取失败")
					return
				}
				if hash == "" {
					writeError(w, 400, "请先设置状态页访问密码")
					return
				}
			}
			pairs[settingStatusPwEnabled] = settingBool(*body.StatusPasswordEnabled)
		}
		oldLocked, err := a.statusPolicy()
		if err != nil {
			writeError(w, 503, "配置读取失败")
			return
		}
		if err := a.deps.Store.SetSettings(pairs); err != nil {
			writeError(w, 500, "保存失败")
			return
		}
		if body.StatusPassword != "" || body.StatusPasswordEnabled != nil && *body.StatusPasswordEnabled != oldLocked {
			a.statusSessions.revokeAll()
			if a.pusher != nil {
				a.pusher.disconnect(func(*browserClient) bool { return true })
			}
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

var validRepo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_-][A-Za-z0-9_.-]{0,99}$`)
var validAgentName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,62}$`)

func settingBool(value bool) string {
	if value {
		return "1"
	}
	return "0"
}
