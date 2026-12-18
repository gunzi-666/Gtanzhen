package api

import (
	"fmt"
	"log"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	var list []netip.Prefix
	for part := range strings.SplitSeq(raw, ",") {
		v := strings.TrimSpace(part)
		if v == "" {
			continue
		}
		if ip, err := netip.ParseAddr(v); err == nil {
			list = append(list, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(v)
		if err != nil || p.Bits() == 0 {
			return nil, fmt.Errorf("invalid trusted proxy %q", v)
		}
		list = append(list, p)
	}
	return list, nil
}

func (a *API) trusted(ip netip.Addr) bool {
	for _, p := range a.deps.TrustedProxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func clientIP(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

// 从直连对端向外逐跳解析，遇到首个未受信的地址即停止。
func (a *API) normalizeProxy(r *http.Request) bool {
	ip, _ := netip.ParseAddr(clientIP(r))
	ip = ip.Unmap()
	proxy := a.trusted(ip)
	proto := r.Header.Get("X-Forwarded-Proto")
	chain := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	if chain == "" {
		chain = r.Header.Get("X-Real-IP")
	}
	for _, key := range []string{"X-Real-IP", "X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host", "Forwarded"} {
		r.Header.Del(key)
	}
	if proxy {
		if proto == "https" {
			r.Header.Set("X-Forwarded-Proto", "https")
		}
		parts := strings.Split(chain, ",")
		for i := len(parts) - 1; i >= 0 && a.trusted(ip); i-- {
			next, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
			if err != nil {
				break
			}
			ip = next.Unmap()
		}
		r.RemoteAddr = net.JoinHostPort(ip.String(), "0")
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return ip.IsLoopback() && isLocalHost(strings.Trim(host, "[]"))
}

func secureRequest(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

// 明文访问每小时最多提示一次，避免刷满日志。
func (a *API) warnInsecure() {
	if a.deps.AllowInsecureHTTP {
		return
	}
	now := time.Now()
	last, _ := a.insecureWarned.Load().(time.Time)
	if now.Sub(last) < time.Hour && !last.IsZero() {
		return
	}
	a.insecureWarned.Store(now)
	log.Print("警告：检测到非本机明文 HTTP/WS 访问。公网部署请配置 HTTPS 反代并设置 -trusted-proxies；" +
		"确认链路可信可设 -allow-insecure-http 关闭本提示，需强制拒绝明文请设 -require-https")
}

// 前端与面板同源，包括开发时的 Vite 代理。浏览器不能跨源携带会话调用 API。
func (a *API) protectHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		local := a.normalizeProxy(r)
		scheme := "http"
		// 反代未转发 X-Forwarded-Proto 时面板无从得知真实协议，
		// 此时不比对 Origin 的协议，只认主机名，否则 HTTPS 页面的写操作会被误杀。
		anyScheme := true
		if secureRequest(r) {
			scheme = "https"
			anyScheme = false
		} else if local {
			anyScheme = false
		} else {
			// 默认只告警：老部署多为明文直连或未配置可信代理，
			// 直接拒绝会连同 Agent 接入一起断掉。开启 RequireHTTPS 才强制。
			if a.deps.RequireHTTPS {
				writeError(w, http.StatusForbidden, "请使用 HTTPS 或 WSS 连接面板")
				return
			}
			a.warnInsecure()
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			writeError(w, http.StatusForbidden, "cross-site request denied")
			return
		}
		// 浏览器自己判定的同源比对 Host 更可靠：反代改写 Host（宝塔反代到 IP 时的默认配置）
		// 会让同源请求的 Origin 与 Host 对不上。该标记由浏览器设置，页面脚本无法伪造。
		sameOrigin := r.Header.Get("Sec-Fetch-Site") == "same-origin"
		if origins := r.Header.Values("Origin"); len(origins) > 0 && !sameOrigin {
			u, err := url.Parse(origins[0])
			schemeOK := u != nil && (u.Scheme == scheme || anyScheme && (u.Scheme == "http" || u.Scheme == "https"))
			if err != nil || len(origins) != 1 || !schemeOK || !strings.EqualFold(u.Host, r.Host) || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
				writeError(w, http.StatusForbidden, "origin denied")
				return
			}
		}
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == "POST" || r.Method == "PUT" || r.Method == "PATCH" || r.Method == "DELETE" {
			if content, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); content != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func isLocalHost(host string) bool {
	ip, err := netip.ParseAddr(host)
	return strings.EqualFold(host, "localhost") || err == nil && ip.IsLoopback()
}
