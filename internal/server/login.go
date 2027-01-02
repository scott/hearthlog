package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"github.com/getledge/ledge/internal/storage/sqlite"
)

type loginPageData struct {
	Local     bool
	OwnerAuth bool
	UseTOTP   bool
	OIDC      bool
	Username  string
	Notice    string
	Error     string
}

var loginTmpl = template.Must(template.New("login").Parse(`<!DOCTYPE html>
<html lang="en"><head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="strict-origin">
<title>Sign in — Ledge</title>
<link rel="icon" type="image/svg+xml" href="/assets/favicon.svg">
<link rel="icon" href="/favicon.ico" sizes="32x32">
<link rel="stylesheet" href="/assets/style.css">
<script src="/assets/theme.js"></script>
</head>
<body class="login-body">
<main class="login-card">
<div class="login-brand">
<div class="login-brand-left">
<span class="brand-mark" aria-hidden="true"><svg width="14" height="14" viewBox="0 0 16 16" fill="none"><path d="M3 2.5H6V10.5H13.5V13.5H3V2.5Z" fill="#fff"/><rect x="8" y="6" width="5.5" height="2.4" rx="1" fill="#b7dcff"/></svg></span>
<h1>Ledge</h1>
</div>
<button type="button" id="btn-theme-toggle" class="btn-secondary theme-toggle" data-theme-toggle aria-label="Toggle light theme" aria-pressed="false" title="Switch to light theme"><svg class="theme-icon theme-icon-sun" width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true"><circle cx="8" cy="8" r="3" stroke="currentColor" stroke-width="1.4"/><path d="M8 1.5V3M8 13V14.5M1.5 8H3M13 8H14.5M3.4 3.4L4.5 4.5M11.5 11.5L12.6 12.6M12.6 3.4L11.5 4.5M4.5 11.5L3.4 12.6" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg><svg class="theme-icon theme-icon-moon" width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true"><path d="M13.2 9.9A5.5 5.5 0 0 1 6.1 2.8a5.5 5.5 0 1 0 7.1 7.1Z" stroke="currentColor" stroke-width="1.4" stroke-linejoin="round"/></svg><span class="theme-toggle-text" aria-hidden="true"><span class="theme-label-light">Light</span><span class="theme-label-dark">Dark</span></span></button>
</div>
{{if .OwnerAuth}}
<div class="step-pills" aria-hidden="true"><span class="step-bar step-on"></span><span class="step-bar"></span></div>
{{if .UseTOTP}}
<p class="login-sub">Step 1 of 2 — Sign in with your password, then confirm with your authenticator code.</p>
{{else}}
<p class="login-sub">Step 1 of 2 — Sign in with your password, then confirm with your passkey.</p>
{{end}}
{{else}}
<p class="login-sub">Single-node structured logs &amp; error tracking</p>
{{end}}
{{if .Notice}}<p id="login-notice" class="notice-banner" role="status" aria-live="polite">{{.Notice}}</p>{{end}}
{{if .Error}}<p class="login-error" role="alert">{{.Error}}</p>{{end}}
{{if .OwnerAuth}}
<form class="login-form" method="POST" action="/login">
<label for="login-username">Username</label>
<input id="login-username" type="text" name="username" required maxlength="64" autocomplete="username" value="{{.Username}}" placeholder="owner username">
<label for="login-password">Password</label>
<input id="login-password" type="password" name="password" required maxlength="128" autocomplete="current-password">
<button type="submit" class="btn-primary">{{if .UseTOTP}}Continue to authenticator{{else}}Continue to passkey{{end}}</button>
</form>
{{end}}
{{if .Local}}
<form class="login-form" method="POST" action="/login">
<label for="login-token">Access Token</label>
<input id="login-token" type="password" name="token" required autocomplete="off" placeholder="64-hex read token">
<button type="submit" class="btn-primary">Sign in</button>
</form>
{{end}}
{{if .OIDC}}
<p class="login-oidc"><a class="btn-link-primary" href="/auth/login">Sign in with OIDC</a></p>
{{end}}
</main>
</body></html>`))

func (s *Server) renderLogin(w http.ResponseWriter, status int, username, errMsg string) {
	s.renderLoginWithNotice(w, status, username, "", errMsg)
}

func (s *Server) renderLoginWithNotice(w http.ResponseWriter, status int, username, notice, errMsg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = loginTmpl.Execute(w, loginPageData{
		Local:     s.hasLocal,
		OwnerAuth: s.hasOwnerAuth,
		UseTOTP:   s.hasOwnerAuth && s.wa == nil,
		OIDC:      s.oidc != nil,
		Username:  username,
		Notice:    notice,
		Error:     errMsg,
	})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		notice := s.consumeNoticeCookie(w, r)
		if _, err := s.readSession(r); err == nil {
			http.Redirect(w, r, "/investigate", http.StatusSeeOther)
			return
		}
		s.renderLoginWithNotice(w, http.StatusOK, "", notice, "")
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if !s.hasLocal && !s.hasOwnerAuth {
		s.diag.authDenied.Add(1)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	if r.Header.Get("Origin") != s.origin {
		s.diag.authDenied.Add(1)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	if s.hasOwnerAuth && (r.PostFormValue("username") != "" || !s.hasLocal) {
		s.loginOwnerPOST(w, r)
		return
	}

	if !s.hasLocal {
		s.diag.authDenied.Add(1)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	token := r.PostFormValue("token")
	if len(token) != 64 {
		s.diag.authDenied.Add(1)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	if _, err := hex.DecodeString(token); err != nil {
		s.diag.authDenied.Add(1)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	tokenHash := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(tokenHash[:], s.readHash[:]) != 1 {
		s.diag.authDenied.Add(1)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	session, err := s.createSession(r.Context(), demoWorkspace, sqlite.RoleOperator, "local", "local_demo", true)
	if err != nil {
		if errors.Is(err, sqlite.ErrBusy) {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "service busy", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	s.setSessionCookie(w, session)
	http.Redirect(w, r, "/investigate", http.StatusSeeOther)
}

func (s *Server) loginOwnerPOST(w http.ResponseWriter, r *http.Request) {
	now := s.store.AuthNow()
	username := strings.TrimSpace(r.PostFormValue("username"))
	if allowed, waitSec := s.ownerLoginLimiter.allow("owner:"+s.clientIPKeyForRequest(r), now); !allowed {
		s.diag.authDenied.Add(1)
		w.Header().Set("Retry-After", strconv.Itoa(waitSec))
		s.renderLogin(w, http.StatusTooManyRequests, username, "Too many sign-in attempts. Please wait and try again.")
		return
	}

	password := r.PostFormValue("password")
	if !sqlite.IsValidOwnerUsername(username) || len(password) == 0 || len(password) > sqlite.MaxOwnerPassLen {
		sqlite.VerifyOwnerPasswordDummy(password)
		s.diag.authDenied.Add(1)
		s.renderLogin(w, http.StatusUnauthorized, username, "Invalid username or password.")
		return
	}

	acct, err := s.store.GetOwnerAccount(r.Context(), username)
	if err != nil {
		if errors.Is(err, sqlite.ErrNotFound) {
			sqlite.VerifyOwnerPasswordDummy(password)
			s.diag.authDenied.Add(1)
			s.renderLogin(w, http.StatusUnauthorized, username, "Invalid username or password.")
			return
		}
		if errors.Is(err, sqlite.ErrBusy) {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "service busy", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	if acct.PasswordHash == "" || !sqlite.VerifyOwnerPassword(acct.PasswordHash, password) {
		if acct.PasswordHash == "" {
			sqlite.VerifyOwnerPasswordDummy(password)
		}
		s.diag.authDenied.Add(1)
		s.renderLogin(w, http.StatusUnauthorized, username, "Invalid username or password.")
		return
	}

	if s.wa == nil {
		hasTOTP, err := s.store.HasConfirmedOwnerTOTP(r.Context(), acct.Username)
		if err != nil {
			http.Error(w, "service busy", http.StatusServiceUnavailable)
			return
		}
		if !hasTOTP {
			// Password alone never signs in and never enrolls TOTP;
			// first 2FA enrollment requires a one-time setup link from `ledge setup-owner`.
			s.diag.authDenied.Add(1)
			s.renderLogin(w, http.StatusForbidden, username, "Your authenticator app is not set up yet. Run `ledge setup-owner` on the server and open the one-time setup link.")
			return
		}
		stagedTok, err := s.createStagedOwnerSession(r.Context(), acct.WorkspaceID, acct.Username, sqlite.SessionStageTOTPLogin, stagedLoginTTL)
		if err != nil {
			if errors.Is(err, sqlite.ErrBusy) {
				w.Header().Set("Retry-After", "5")
				http.Error(w, "service busy", http.StatusServiceUnavailable)
				return
			}
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		s.setSessionCookieTTL(w, stagedTok, stagedLoginTTL)
		http.Redirect(w, r, "/login/totp", http.StatusSeeOther)
		return
	}

	keys, err := s.store.ListOwnerPasskeys(r.Context(), acct.Username)
	if err != nil {
		http.Error(w, "service busy", http.StatusServiceUnavailable)
		return
	}
	if len(keys) == 0 {
		// Password alone never signs in and never enrolls the first passkey;
		// first passkey enrollment requires a one-time setup link from `ledge setup-owner`.
		s.diag.authDenied.Add(1)
		s.renderLogin(w, http.StatusForbidden, username, "Your passkey is not set up yet. Run `ledge setup-owner` on the server and open the one-time setup link.")
		return
	}

	stagedTok, err := s.createStagedOwnerSession(r.Context(), acct.WorkspaceID, acct.Username, sqlite.SessionStagePasskeyLogin, stagedLoginTTL)
	if err != nil {
		if errors.Is(err, sqlite.ErrBusy) {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "service busy", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	s.setSessionCookieTTL(w, stagedTok, stagedLoginTTL)
	http.Redirect(w, r, "/login/passkey", http.StatusSeeOther)
}
