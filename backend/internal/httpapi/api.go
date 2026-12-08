package httpapi

import (
	"math"
	"mime"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	httpSwagger "github.com/swaggo/http-swagger/v2"

	_ "uptime-app/backend/docs"
	"uptime-app/backend/internal/auth"
	"uptime-app/backend/internal/config"
	"uptime-app/backend/internal/httpx"
	"uptime-app/backend/internal/monitor"
	"uptime-app/backend/internal/upload"
)

type route struct {
	handler http.HandlerFunc
	limit   int
}

type methods map[string]route

const (
	monitorItemRoute    = "/api/monitors/{id}"
	monitorFaviconRoute = "/api/monitors/{id}/favicon"
	monitorHistoryRoute = "/api/monitors/{id}/availability"
	monitorStatusRoute  = "/api/monitors/status"
)

func (m methods) allowed() string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

type API struct {
	routes  map[string]methods
	origins map[string]bool
	limiter *limiter
	now     func() time.Time
	avatars http.HandlerFunc
	uploads http.HandlerFunc
	swagger http.HandlerFunc
}

// New assembles module routes with shared guards, allowed origins and process-local rate limits.
func New(authHandler *auth.Handler, healthHandler http.Handler, uploadHandler *upload.Handler, monitorHandler *monitor.Handler, cfg config.Config) *API {
	a := &API{
		avatars: authHandler.AvatarFile,
		uploads: uploadHandler.File,
		swagger: httpSwagger.Handler(httpSwagger.URL("/swagger/doc.json")),
		origins: make(map[string]bool), limiter: newLimiter(), now: time.Now,
	}
	a.routes = map[string]methods{
		"/api/auth/register": {http.MethodPost: {authHandler.Register, 5}},
		"/api/auth/login":    {http.MethodPost: {authHandler.Login, 10}},
		"/api/auth/refresh":  {http.MethodPost: {authHandler.Refresh, 30}},
		"/api/auth/logout":   {http.MethodPost: {authHandler.Logout, 0}},
		"/api/auth/me":       {http.MethodGet: {authHandler.Me, 0}},
		"/api/auth/profile":  {http.MethodPatch: {authHandler.UpdateProfile, 0}},
		"/api/auth/avatar":   {http.MethodPost: {authHandler.UploadAvatar, 10}},
		"/api/uploads":       {http.MethodPost: {authHandler.RequireUser(uploadHandler.Upload), 10}},
		"/api/monitors": {
			// Authenticate first so rate limits follow the account across tokens and connections.
			http.MethodGet:  {authHandler.RequireUser(a.limitUser(monitorHandler.ServeHTTP, 60)), 0},
			http.MethodPost: {authHandler.RequireUser(a.limitUser(monitorHandler.ServeHTTP, 10)), 0},
		},
		monitorItemRoute: {
			http.MethodPatch:  {authHandler.RequireUser(a.limitUser(monitorHandler.ServeHTTP, 10)), 0},
			http.MethodDelete: {authHandler.RequireUser(a.limitUser(monitorHandler.ServeHTTP, 10)), 0},
		},
		monitorFaviconRoute: {
			http.MethodGet: {authHandler.RequireUser(a.limitUser(monitorHandler.Favicon, 120)), 0},
		},
		monitorStatusRoute: {
			http.MethodGet: {authHandler.RequireUser(a.limitUser(monitorHandler.Statuses, 60)), 0},
		},
		monitorHistoryRoute: {
			http.MethodGet: {authHandler.RequireUser(a.limitUser(monitorHandler.Availability, 60)), 0},
		},
		"/healthz": {http.MethodGet: {healthHandler.ServeHTTP, 0}},
	}
	for _, origin := range cfg.AllowedOrigins {
		a.origins[origin] = true
	}
	return a
}

// ServeHTTP applies origin, method, content-type and IP guards before dispatching a route.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Add("Vary", "Origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	origin := r.Header.Get("Origin")
	if origin != "" {
		if !a.origins[origin] {
			httpx.WriteError(w, http.StatusForbidden, "forbidden_origin", "Origin is not allowed")
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Credentials", "true")
	}
	path := r.URL.Path
	if id, isMonitor := strings.CutPrefix(path, "/api/monitors/"); isMonitor && path != monitorStatusRoute {
		id, segment, _ := strings.Cut(id, "/")
		routePath := map[string]string{"": monitorItemRoute, "favicon": monitorFaviconRoute, "availability": monitorHistoryRoute}
		route, known := routePath[segment]
		if id != "" && known && !strings.HasSuffix(path, "/") {
			path = route
			r.SetPathValue("id", id)
		}
	}
	matched, ok := a.routes[path]
	if strings.HasPrefix(r.URL.Path, "/uploads/avatars/") {
		matched, ok = methods{http.MethodGet: {a.avatars, 0}}, true
	}
	if strings.HasPrefix(r.URL.Path, "/uploads/files/") {
		matched, ok = methods{http.MethodGet: {a.uploads, 0}}, true
	}
	if strings.HasPrefix(r.URL.Path, "/swagger/") {
		matched, ok = methods{http.MethodGet: {a.swagger, 0}}, true
	}
	if !ok {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "Route not found")
		return
	}
	if r.Method == http.MethodOptions {
		a.preflight(w, r, matched)
		return
	}
	selected, ok := matched[r.Method]
	if !ok {
		w.Header().Set("Allow", matched.allowed()+", OPTIONS")
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed")
		return
	}
	r.Pattern = path
	expectsBody := r.Method == http.MethodPost || r.Method == http.MethodPatch
	if origin == "" && (expectsBody || r.Method == http.MethodDelete) {
		httpx.WriteError(w, http.StatusForbidden, "forbidden_origin", "Origin is required")
		return
	}
	if expectsBody {
		contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		expectedType := "application/json"
		if r.URL.Path == "/api/auth/avatar" || r.URL.Path == "/api/uploads" {
			expectedType = "multipart/form-data"
		}
		if err != nil || contentType != expectedType {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_request", "Content-Type must be "+expectedType)
			return
		}
	}
	if !a.allow(w, r, "ip:"+remoteIP(r.RemoteAddr), selected.limit) {
		return
	}
	selected.handler(w, r)
}

func (a *API) limitUser(next http.HandlerFunc, limit int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.allow(w, r, "user:"+strconv.FormatUint(httpx.UserID(r.Context()), 10), limit) {
			next(w, r)
		}
	}
}

func (a *API) allow(w http.ResponseWriter, r *http.Request, identity string, limit int) bool {
	if limit == 0 {
		return true
	}
	key := r.Pattern + ":" + r.Method + ":" + identity
	if ok, retry := a.limiter.allow(key, limit, a.now()); !ok {
		// Round up fractional seconds so clients do not retry before the window ends.
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(retry.Seconds()))))
		httpx.WriteError(w, http.StatusTooManyRequests, "rate_limited", "Too many requests")
		return false
	}
	return true
}

func (a *API) preflight(w http.ResponseWriter, r *http.Request, matched methods) {
	w.Header().Add("Vary", "Access-Control-Request-Method")
	w.Header().Add("Vary", "Access-Control-Request-Headers")
	_, supported := matched[r.Header.Get("Access-Control-Request-Method")]
	if r.Header.Get("Origin") == "" || !supported {
		httpx.WriteError(w, http.StatusForbidden, "forbidden_origin", "Preflight is not allowed")
		return
	}
	for _, header := range strings.Split(r.Header.Get("Access-Control-Request-Headers"), ",") {
		h := strings.TrimSpace(strings.ToLower(header))
		if h != "" && h != "authorization" && h != "content-type" {
			httpx.WriteError(w, http.StatusForbidden, "forbidden_origin", "Request header is not allowed")
			return
		}
	}
	w.Header().Set("Access-Control-Allow-Methods", matched.allowed())
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
	w.WriteHeader(http.StatusNoContent)
}

func remoteIP(addr string) string {
	// Proxy headers are client-controlled unless a trusted proxy policy is explicitly configured.
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return "unknown"
}
