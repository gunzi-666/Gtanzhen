package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"probe/internal/server/alert"
	"probe/internal/server/store"
)

// registerAlertRoutes 装配告警规则、告警事件、通知渠道相关路由（均需登录）。
func (a *API) registerAlertRoutes(mux *http.ServeMux) {
	mux.Handle("/api/admin/alerts", a.auth(http.HandlerFunc(a.handleAlerts)))
	mux.Handle("/api/admin/alerts/", a.auth(http.HandlerFunc(a.handleAlertItem)))
	mux.Handle("/api/admin/alert-events", a.auth(http.HandlerFunc(a.handleAlertEvents)))

	mux.Handle("/api/admin/notifications", a.auth(http.HandlerFunc(a.handleNotifications)))
	mux.Handle("/api/admin/notifications/", a.auth(http.HandlerFunc(a.handleNotificationItem)))
}

func (a *API) handleAlerts(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rules, err := a.deps.Store.ListAlertRules()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "操作失败，请检查面板存储或配置")
			return
		}
		writeJSON(w, http.StatusOK, rules)
	case http.MethodPost:
		var rule store.AlertRule
		if err := readJSON(r, &rule); err != nil {
			writeError(w, http.StatusBadRequest, "bad request")
			return
		}
		id, err := a.deps.Store.CreateAlertRule(rule)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "操作失败，请检查面板存储或配置")
			return
		}
		writeJSON(w, http.StatusOK, map[string]uint64{"id": id})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *API) handleAlertItem(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(strings.TrimPrefix(r.URL.Path, "/api/admin/alerts/"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid id")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var rule store.AlertRule
		if err := readJSON(r, &rule); err != nil {
			writeError(w, http.StatusBadRequest, "bad request")
			return
		}
		rule.ID = id
		if err := a.deps.Store.UpdateAlertRule(rule); err != nil {
			writeError(w, http.StatusInternalServerError, "操作失败，请检查面板存储或配置")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case http.MethodDelete:
		if err := a.deps.Store.DeleteAlertRule(id); err != nil {
			writeError(w, http.StatusInternalServerError, "操作失败，请检查面板存储或配置")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *API) handleAlertEvents(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, err := a.deps.Store.ListAlertEvents(min(limit, 1000))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "操作失败，请检查面板存储或配置")
		return
	}
	writeJSON(w, http.StatusOK, events)
}

// 只接收通知发送器实际使用的字段。编辑响应另用白名单组装，禁止直接序列化数据库配置。
type channelConfig struct {
	BotToken    string `json:"bot_token,omitempty"`
	ChatID      string `json:"chat_id,omitempty"`
	Host        string `json:"host,omitempty"`
	Port        int    `json:"port,omitempty"`
	Username    string `json:"username,omitempty"`
	Password    string `json:"password,omitempty"`
	From        string `json:"from,omitempty"`
	To          string `json:"to,omitempty"`
	URL         string `json:"url,omitempty"`
	Method      string `json:"method,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	Body        string `json:"body,omitempty"`
}

func readChannel(n store.Notification) (channelConfig, error) {
	var c channelConfig
	if json.Unmarshal([]byte(n.Config), &c) != nil {
		return channelConfig{}, errors.New("通知配置格式错误")
	}
	switch n.Type {
	case "telegram":
		return channelConfig{ChatID: c.ChatID, BotToken: c.BotToken}, nil
	case "email":
		return channelConfig{Host: c.Host, Port: c.Port, Username: c.Username, Password: c.Password, From: c.From, To: c.To}, nil
	case "webhook":
		return channelConfig{URL: c.URL, Method: c.Method, ContentType: c.ContentType, Body: c.Body}, nil
	default:
		return channelConfig{}, errors.New("不支持的通知类型")
	}
}

// 空白凭据只在原渠道及原目标内复用。
func (c *channelConfig) merge(kind string, old channelConfig, clearBody bool) error {
	switch kind {
	case "telegram":
		c.BotToken = strings.TrimSpace(c.BotToken)
		c.ChatID = strings.TrimSpace(c.ChatID)
		if c.BotToken == "" && old.ChatID == c.ChatID {
			c.BotToken = old.BotToken
		}
		if c.ChatID == "" || c.BotToken == "" {
			return errors.New("请填写 Chat ID 和 Bot Token，更改 Chat ID 后需要重新输入 Token")
		}
	case "email":
		if c.Password == "" && old.Password != "" {
			if c.Host != old.Host || c.Port != old.Port || c.Username != old.Username || c.From != old.From || c.To != old.To {
				return errors.New("更改邮件服务器、账号或收发地址后需要重新输入密码")
			}
			c.Password = old.Password
		}
		if strings.TrimSpace(c.Host) == "" || c.Port < 1 || c.Port > 65535 || strings.TrimSpace(c.To) == "" ||
			(c.From == "" && c.Username == "") || (c.Username != "" && c.Password == "") {
			return errors.New("请检查邮件主机、端口、账号、密码和收发地址")
		}
	case "webhook":
		c.URL = strings.TrimSpace(c.URL)
		if c.URL == "" {
			c.URL = old.URL
		}
		u, err := url.Parse(c.URL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return errors.New("请填写有效的 Webhook 地址")
		}
		if clearBody {
			if c.Body != "" {
				return errors.New("清空模板时请勿同时填写新模板")
			}
		} else if c.Body == "" && old.Body != "" {
			if c.URL != old.URL {
				return errors.New("更改 Webhook 地址时请重新输入模板，或选择清空模板")
			}
			c.Body = old.Body
		}
	}
	return nil
}

func readNotification(r *http.Request, previous *store.Notification) (store.Notification, error) {
	var body struct {
		store.Notification
		ClearBody bool `json:"clear_body"`
	}
	if readJSON(r, &body) != nil || strings.TrimSpace(body.Name) == "" {
		return store.Notification{}, errors.New("请填写通知渠道名称和配置")
	}
	c, err := readChannel(body.Notification)
	if err != nil {
		return store.Notification{}, err
	}
	var old channelConfig
	if previous != nil && body.Type == previous.Type {
		old, err = readChannel(*previous)
		if err != nil {
			return store.Notification{}, err
		}
	}
	if err = c.merge(body.Type, old, body.ClearBody); err != nil {
		return store.Notification{}, err
	}
	config, err := json.Marshal(c)
	if err != nil {
		return store.Notification{}, errors.New("无法保存通知配置")
	}
	body.Config = string(config)
	return body.Notification, nil
}

func (a *API) handleNotifications(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := a.deps.Store.ListNotifications()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "通知渠道读取失败")
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost:
		n, err := readNotification(r, nil)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		id, err := a.deps.Store.CreateNotification(n)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "通知渠道创建失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]uint64{"id": id})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *API) handleNotificationItem(w http.ResponseWriter, r *http.Request) {
	idStr, action, hasAction := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/admin/notifications/"), "/")
	id, err := strconv.ParseUint(idStr, 10, 63)
	if err != nil || id == 0 || (hasAction && action != "edit" && action != "test") {
		writeError(w, http.StatusBadRequest, "invalid notification")
		return
	}
	if (hasAction && r.Method != http.MethodPost) || (!hasAction && r.Method != http.MethodPut && r.Method != http.MethodDelete) {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	n, err := a.deps.Store.GetNotification(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "通知渠道不存在或无法读取")
		return
	}
	switch {
	case action == "test":
		sender, err := alert.BuildSender(n)
		if err != nil {
			writeError(w, http.StatusBadRequest, "通知配置无效")
			return
		}
		if err := sender.Send("[探针测试]", "这是一条来自探针面板的测试通知。"); err != nil {
			writeError(w, http.StatusBadGateway, "发送失败，请检查渠道配置和网络")
			return
		}
	case action == "edit":
		c, err := readChannel(*n)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		// 白名单响应不包含任何已保存的 Token、密码、URL 或模板。
		writeJSON(w, http.StatusOK, map[string]any{
			"id": n.ID, "name": n.Name, "type": n.Type, "enabled": n.Enabled,
			"has_secret": c.BotToken != "" || c.Password != "" || c.URL != "",
			"has_body":   c.Body != "",
			"config": channelConfig{ChatID: c.ChatID, Host: c.Host, Port: c.Port, Username: c.Username,
				From: c.From, To: c.To, Method: c.Method, ContentType: c.ContentType},
		})
		return
	case r.Method == http.MethodPut:
		next, err := readNotification(r, n)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		next.ID = id
		if err = a.deps.Store.UpdateNotification(next, *n); err == store.ErrNotFound {
			writeError(w, http.StatusConflict, "渠道已更新，请刷新后重试")
			return
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, "通知渠道保存失败")
			return
		}
	case r.Method == http.MethodDelete:
		if err := a.deps.Store.DeleteNotification(id); err != nil {
			writeError(w, http.StatusInternalServerError, "通知渠道删除失败")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
