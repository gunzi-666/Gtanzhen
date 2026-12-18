package api

import (
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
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
		if secureRequest(r) {
			scheme = "https"
		} else if !local && !a.deps.AllowInsecureHTTP {
			writeError(w, http.StatusForbidden, "请使用 HTTPS 或 WSS 连接面板")
			return
		}
		if origins := r.Header.Values("Origin"); len(origins) > 0 {
			u, err := url.Parse(origins[0])
			if err != nil || len(origins) != 1 || u.Scheme != scheme || !strings.EqualFold(u.Host, r.Host) || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
				writeError(w, http.StatusForbidden, "origin denied")
				return
			}
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			writeError(w, http.StatusForbidden, "cross-site request denied")
			return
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
