package api

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
)

// SessionCookie holds the login session token in the browser (design §4.2).
const SessionCookie = "ro_session"

// requireSession lets a request through only with a live login session, from
// the Bearer header (the CLI) or else the session cookie (the dashboard), and
// puts its account in the request context. Anything else is a 401 before the
// handler runs, so a WebSocket route never upgrades for a stranger.
func (h *handlers) requireSession(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, err := h.Accounts.Resolve(r.Context(), sessionToken(r))
		if errors.Is(err, accounts.ErrUnauthenticated) {
			unauthorized(w)
			return
		}
		if err != nil {
			h.internalError(w, "resolve session", err)
			return
		}
		next(w, r.WithContext(accounts.WithAccount(r.Context(), a)))
	})
}

// accountID is the signed-in account's id, which requireSession put in the
// context. It is empty if the account is missing, and the services refuse an
// empty account rather than answer for every account.
func accountID(r *http.Request) string {
	a, _ := accounts.FromContext(r.Context())
	return a.ID
}

// sessionToken returns the Bearer token if the request has an Authorization
// header, else the session cookie. A Bearer header, when present, is the only
// credential considered.
func sessionToken(r *http.Request) string {
	if v := r.Header.Get("Authorization"); v != "" {
		tok, ok := strings.CutPrefix(v, "Bearer ")
		if !ok {
			return ""
		}
		return strings.TrimSpace(tok)
	}
	if c, err := r.Cookie(SessionCookie); err == nil {
		return c.Value
	}
	return ""
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="ro"`)
	problem(w, http.StatusUnauthorized, "Unauthorized", "sign in first")
}

// checkOrigin refuses a state-changing request whose Origin is neither the
// control plane's own host nor one of RO_WEB_ORIGINS (design §5.1). With
// SameSite=Lax on the cookie this closes cross-site request forgery. A
// request with a Bearer header is exempt: the CLI sends no Origin, and a page
// on another site cannot add that header without a CORS preflight, which
// this server never grants.
func (h *handlers) checkOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") ||
			originAllowed(r.Header.Get("Origin"), r.Host, h.WebOrigins) {
			next.ServeHTTP(w, r)
			return
		}
		h.Log.Warn("cross-origin request refused", slog.String("method", r.Method),
			slog.String("path", r.URL.Path), slog.String("origin", r.Header.Get("Origin")))
		problem(w, http.StatusForbidden, "Forbidden", "request origin is not allowed")
	})
}

// originAllowed matches an Origin header the way the terminal stream's
// WebSocket check does: its host[:port] equals the request's host, or matches
// one of patterns (path.Match syntax), ignoring case.
func originAllowed(origin, host string, patterns []string) bool {
	u, err := url.Parse(origin)
	if origin == "" || err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, host) {
		return true
	}
	for _, p := range patterns {
		if ok, _ := path.Match(strings.ToLower(p), strings.ToLower(u.Host)); ok {
			return true
		}
	}
	return false
}

// clientIP is the address login attempts are limited by. The control plane
// binds to loopback and the dashboard proxies /api/v1/* to it, so a loopback
// peer is a local proxy: then the client is the rightmost address in
// X-Forwarded-For that is not loopback itself. Each proxy appends the peer it
// saw, so entries to the left of that one are the client's own claims and are
// ignored. A peer that is not loopback is the client.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return host
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop := strings.TrimSpace(hops[i])
		if ip := net.ParseIP(hop); ip != nil && !ip.IsLoopback() {
			return ip.String()
		}
	}
	return host
}
