package server

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// Per-Server partitioned HTTP concurrency limits. Separate pools ensure
// unauthenticated public traffic cannot starve authenticated operators or
// log ingestion, and separate Server instances never share a global semaphore.
const (
	maxConcurrentIngest = 32
	maxConcurrentUI     = 20
	maxConcurrentPublic = 12
)

const httpTimeout = 5 * time.Second

func (s *Server) semFor(r *http.Request) chan struct{} {
	switch r.URL.Path {
	case "/api/v1/batches", "/v1/logs":
		return s.semIngest
	case "/api/experimental/skeleton/batches":
		if s.hasLocal {
			return s.semIngest
		}
		return s.semPublic
	case "/investigate", "/investigate/search", "/investigate/detail", "/investigate/context", "/investigate/export", "/investigate/live",
		"/errors", "/errors/open", "/errors/resolved", "/errors/ignored", "/errors/all", "/errors/list", "/errors/detail", "/errors/status",
		"/alerts", "/alerts/create", "/alerts/toggle", "/alerts/delete", "/alerts/test",
		"/admin", "/admin/sources", "/admin/ingest", "/admin/tokens", "/admin/health", "/admin/theme",
		"/admin/updates", "/admin/updates/mode", "/admin/updates/check", "/admin/updates/apply", "/admin/updates/status",
		"/admin/api-tokens/create", "/admin/api-tokens/revoke", "/admin/diagnostics", "/security", "/security/passkeys/remove", "/logout",
		"/api/v1/query", "/api/v1/live/tail", "/api/v1/live/poll", "/api/v1/sources", "/api/v1/views", "/api/v1/diagnostics",
		"/api/v1/errors", "/api/v1/errors/query",
		"/api/v1/alerts", "/api/v1/alerts/deliveries",
		"/mcp":
		return s.semUI
	default:
		if strings.HasPrefix(r.URL.Path, "/api/v1/events/") || strings.HasPrefix(r.URL.Path, "/api/v1/errors/") || strings.HasPrefix(r.URL.Path, "/api/v1/alerts/") {
			return s.semUI
		}
		return s.semPublic
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Vary", "HX-Request")
	w.Header().Set("Referrer-Policy", "strict-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	if s.isHTTPS {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	}

	if r.Host != s.host {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	allowQuery := r.Method == http.MethodGet && r.URL.Path == "/auth/callback" && s.oidc != nil
	if r.URL.RawQuery != "" && !allowQuery {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	if sem := s.semFor(r); sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			if r.Method == http.MethodPost && r.URL.Path == "/api/experimental/skeleton/batches" && s.hasLocal {
				w.Header().Set("Retry-After", "5")
				skeletonError(w, http.StatusServiceUnavailable, "busy", "Service busy", true)
				return
			}
			w.Header().Set("Retry-After", "5")
			if strings.HasPrefix(r.URL.Path, "/investigate") || strings.HasPrefix(r.URL.Path, "/errors") || strings.HasPrefix(r.URL.Path, "/alerts") {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusServiceUnavailable)
				w.Write([]byte(busyPage))
				return
			}
			safeError(w, http.StatusServiceUnavailable, "busy", "Service busy", true)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), httpTimeout)
	defer cancel()
	r = r.WithContext(ctx)

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/":
		if _, err := s.readSession(r); err == nil {
			http.Redirect(w, r, "/investigate", http.StatusSeeOther)
		} else {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		}
	case r.Method == http.MethodGet && r.URL.Path == "/health":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	case r.Method == http.MethodGet && r.URL.Path == "/login":
		s.login(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/login":
		s.login(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/login/passkey":
		s.loginPasskeyGET(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/login/passkey/begin":
		s.loginPasskeyBeginPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/login/passkey/finish":
		s.loginPasskeyFinishPOST(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/login/totp":
		s.loginTOTPGET(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/login/totp":
		s.loginTOTPPOST(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/setup/passkey":
		s.setupPasskeyGET(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/setup/totp":
		s.setupTOTPGET(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/setup/totp":
		s.setupTOTPPOST(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/setup/") && len(r.URL.Path) > len("/setup/"):
		s.setupLinkGET(w, r)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/setup/") && len(r.URL.Path) > len("/setup/"):
		s.setupLinkPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/passkeys/begin":
		s.passkeyRegisterBeginPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/passkeys/finish":
		s.passkeyRegisterFinishPOST(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/security":
		s.securityGET(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/security/passkeys/remove":
		s.securityPasskeyRemovePOST(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/auth/login":
		s.oidcLogin(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/auth/callback":
		s.oidcCallback(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/logout":
		s.logoutPOST(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/admin":
		s.adminIndexGET(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/sources":
		s.adminSourcesGET(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/sources":
		s.adminSourcesPOST(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/ingest":
		s.adminIngestGET(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/tokens":
		s.adminTokensGET(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/health":
		s.adminHealthGET(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/theme":
		s.adminThemeGET(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/updates":
		s.adminUpdatesGET(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/updates/mode":
		s.adminUpdatesModePOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/updates/check":
		s.adminUpdatesCheckPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/updates/apply":
		s.adminUpdatesApplyPOST(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/updates/status":
		s.adminUpdatesStatusGET(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/api-tokens/create":
		s.adminAPITokenCreatePOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/api-tokens/revoke":
		s.adminAPITokenRevokePOST(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/diagnostics":
		s.adminDiagnosticsGET(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/investigate":
		s.investigateGET(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/investigate/search":
		s.searchPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/investigate/detail":
		s.detailPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/investigate/context":
		s.contextPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/investigate/export":
		s.exportPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/investigate/live":
		s.livePOST(w, r)
	case r.Method == http.MethodGet && (r.URL.Path == "/errors" || r.URL.Path == "/errors/open"):
		s.errorsListGET(w, r, "open")
	case r.Method == http.MethodGet && r.URL.Path == "/errors/resolved":
		s.errorsListGET(w, r, "resolved")
	case r.Method == http.MethodGet && r.URL.Path == "/errors/ignored":
		s.errorsListGET(w, r, "ignored")
	case r.Method == http.MethodGet && r.URL.Path == "/errors/all":
		s.errorsListGET(w, r, "all")
	case r.Method == http.MethodPost && r.URL.Path == "/errors/list":
		s.errorsListPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/errors/detail":
		s.errorsDetailPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/errors/status":
		s.errorsStatusPOST(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/alerts":
		s.alertsGET(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/alerts/create":
		s.alertsCreatePOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/alerts/toggle":
		s.alertsTogglePOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/alerts/delete":
		s.alertsDeletePOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/alerts/test":
		s.alertsTestPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/experimental/skeleton/batches" && s.hasLocal:
		s.ingest(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/batches":
		s.nativeIngest(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/query":
		s.apiQueryPOST(w, r)
	case (r.Method == http.MethodGet || r.Method == http.MethodPost) && strings.HasPrefix(r.URL.Path, "/api/v1/events/") && strings.HasSuffix(r.URL.Path, "/context"):
		s.apiEventContext(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/events/"):
		s.apiEventGET(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/live/tail":
		s.apiLiveTailPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/live/poll":
		s.apiLivePollPOST(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/sources":
		s.apiSourcesGET(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/views":
		s.apiViewsGET(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/diagnostics":
		s.apiDiagnosticsGET(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/errors":
		s.apiErrorsListGET(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/errors/query":
		s.apiErrorsQueryPOST(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/errors/"):
		s.apiErrorDetailGET(w, r)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/errors/") && strings.HasSuffix(r.URL.Path, "/status"):
		s.apiErrorStatusPOST(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/alerts":
		s.apiAlertsListGET(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/alerts/deliveries":
		s.apiAlertDeliveriesGET(w, r)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/alerts/") && strings.HasSuffix(r.URL.Path, "/test"):
		s.apiAlertTestPOST(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/logs":
		s.otlpIngest(w, r)
	case r.URL.Path == "/mcp":
		s.mcpHTTP(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/favicon.ico":
		s.serveWebAsset(w, r, "favicon.ico", "image/x-icon")
	case r.Method == http.MethodGet && r.URL.Path == "/favicon.svg":
		s.serveWebAsset(w, r, "favicon.svg", "image/svg+xml")
	case r.Method == http.MethodGet && len(r.URL.Path) > 8 && r.URL.Path[:8] == "/assets/":
		s.assets(w, r)
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}
