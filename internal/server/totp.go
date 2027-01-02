package server

import (
	"crypto/subtle"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"github.com/getledge/ledge/internal/storage/sqlite"
)

type totpStepData struct {
	Title         string
	Heading       string
	Subtitle      string
	Enroll        bool
	Username      string
	SecretGrouped string
	OTPAuthURI    string
	CSRF          string
	Error         string
}

var totpStepTmpl = template.Must(template.New("totp-step").Parse(`<!DOCTYPE html>
<html lang="en"><head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="strict-origin">
<title>{{.Title}} — Ledge</title>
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
<div class="step-pills" aria-hidden="true"><span class="step-bar step-on"></span><span class="step-bar step-on"></span></div>
<h2 class="login-step-title">{{.Heading}}</h2>
<p class="login-sub">{{.Subtitle}}</p>
{{if .Error}}<p class="login-error" role="alert">{{.Error}}</p>{{end}}
{{if .Enroll}}
<div class="totp-box">
<div class="totp-label">Authenticator setup key (Base32 · SHA1 · 6 digits · 30s)</div>
<code class="totp-secret">{{.SecretGrouped}}</code>
<div class="totp-meta">Account: <code>{{.Username}}</code> · Issuer: <code>Ledge</code></div>
<details class="totp-uri-details">
<summary>Show otpauth:// URI</summary>
<input type="text" class="mono-input totp-uri" readonly value="{{.OTPAuthURI}}" aria-label="otpauth URI">
</details>
</div>
<form class="login-form" method="POST" action="/setup/totp">
<input type="hidden" name="csrf" value="{{.CSRF}}">
<label for="totp-code">6-digit code from your authenticator app</label>
<input id="totp-code" type="text" name="code" class="mono-input" required inputmode="numeric" autocomplete="one-time-code" maxlength="12" placeholder="123456">
<button type="submit" class="btn-primary">Verify and finish setup</button>
</form>
{{else}}
<form class="login-form" method="POST" action="/login/totp">
<input type="hidden" name="csrf" value="{{.CSRF}}">
<label for="totp-code">6-digit authenticator code</label>
<input id="totp-code" type="text" name="code" class="mono-input" required inputmode="numeric" autocomplete="one-time-code" maxlength="12" placeholder="123456">
<button type="submit" class="btn-primary">Verify and sign in</button>
</form>
{{end}}
<form method="POST" action="/logout">
<input type="hidden" name="csrf" value="{{.CSRF}}">
<button type="submit" class="btn-secondary btn-full">Start over</button>
</form>
</main>
</body></html>`))

func (s *Server) renderTOTPStep(w http.ResponseWriter, status int, d totpStepData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = totpStepTmpl.Execute(w, d)
}

func (s *Server) verifyTOTPFormPost(w http.ResponseWriter, r *http.Request, csrf string) bool {
	if r.Header.Get("Origin") != s.origin {
		s.diag.authDenied.Add(1)
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	ct := r.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	if subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf")), []byte(csrf)) != 1 {
		s.diag.authDenied.Add(1)
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

func (s *Server) setupTOTPGET(w http.ResponseWriter, r *http.Request) {
	if !s.hasOwnerAuth || s.wa != nil {
		http.NotFound(w, r)
		return
	}
	sess, err := s.readStagedOwnerSession(r, sqlite.SessionStageTOTPEnroll)
	if err != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	secret, err := s.store.EnsurePendingOwnerTOTP(r.Context(), sess.Subject)
	if err != nil {
		if errors.Is(err, sqlite.ErrBusy) {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "service busy", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	b32 := sqlite.FormatTOTPSecret(secret)
	s.renderTOTPStep(w, http.StatusOK, totpStepData{
		Title:         "Set up authenticator",
		Heading:       "Set up authenticator app",
		Subtitle:      "Step 2 of 2. Add this key to your authenticator app (passkeys require a DNS domain, so IP deployments use TOTP 2FA).",
		Enroll:        true,
		Username:      sess.Subject,
		SecretGrouped: sqlite.FormatTOTPSecretGrouped(b32),
		OTPAuthURI:    sqlite.BuildOTPAuthURI("Ledge", sess.Subject, b32),
		CSRF:          sess.CSRF,
	})
}

func (s *Server) setupTOTPPOST(w http.ResponseWriter, r *http.Request) {
	if !s.hasOwnerAuth || s.wa != nil {
		http.NotFound(w, r)
		return
	}
	sess, err := s.readStagedOwnerSession(r, sqlite.SessionStageTOTPEnroll)
	if err != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if !s.verifyTOTPFormPost(w, r, sess.CSRF) {
		return
	}

	renderEnrollErr := func(status int, msg string) {
		secret, serr := s.store.GetPendingOwnerTOTP(r.Context(), sess.Subject)
		if errors.Is(serr, sqlite.ErrNotFound) {
			// TOTP was already confirmed (e.g. concurrent double-submit); do not clobber it.
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if serr != nil {
			http.Error(w, "service busy", http.StatusServiceUnavailable)
			return
		}
		b32 := sqlite.FormatTOTPSecret(secret)
		s.renderTOTPStep(w, status, totpStepData{
			Title:         "Set up authenticator",
			Heading:       "Set up authenticator app",
			Subtitle:      "Step 2 of 2. Add this key to your authenticator app (passkeys require a DNS domain, so IP deployments use TOTP 2FA).",
			Enroll:        true,
			Username:      sess.Subject,
			SecretGrouped: sqlite.FormatTOTPSecretGrouped(b32),
			OTPAuthURI:    sqlite.BuildOTPAuthURI("Ledge", sess.Subject, b32),
			CSRF:          sess.CSRF,
			Error:         msg,
		})
	}

	now := s.store.AuthNow()
	if allowed, waitSec := s.ownerLoginLimiter.allow("totp:"+s.clientIPKeyForRequest(r), now); !allowed {
		s.diag.authDenied.Add(1)
		w.Header().Set("Retry-After", strconv.Itoa(waitSec))
		renderEnrollErr(http.StatusTooManyRequests, "Too many verification attempts. Please wait and try again.")
		return
	}

	code := r.PostFormValue("code")
	if err := s.store.ConfirmOwnerTOTP(r.Context(), sess.Subject, code); err != nil {
		if errors.Is(err, sqlite.ErrTOTPInvalid) {
			s.diag.authDenied.Add(1)
			renderEnrollErr(http.StatusUnauthorized, "Invalid 6-digit code. Check your device clock and try again.")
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

	tok, err := s.promoteOwnerSession(r.Context(), sess.SessionHash, sess.WorkspaceID, sess.Subject)
	if err != nil {
		if errors.Is(err, sqlite.ErrBusy) {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "service busy", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	s.setSessionCookieTTL(w, tok, ownerSessionTTL)
	http.Redirect(w, r, "/investigate", http.StatusSeeOther)
}

func (s *Server) loginTOTPGET(w http.ResponseWriter, r *http.Request) {
	if !s.hasOwnerAuth || s.wa != nil {
		http.NotFound(w, r)
		return
	}
	sess, err := s.readStagedOwnerSession(r, sqlite.SessionStageTOTPLogin)
	if err != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	s.renderTOTPStep(w, http.StatusOK, totpStepData{
		Title:    "Confirm with authenticator",
		Heading:  "Confirm with authenticator",
		Subtitle: "Step 2 of 2. Enter the 6-digit code from your authenticator app.",
		Enroll:   false,
		CSRF:     sess.CSRF,
	})
}

func (s *Server) loginTOTPPOST(w http.ResponseWriter, r *http.Request) {
	if !s.hasOwnerAuth || s.wa != nil {
		http.NotFound(w, r)
		return
	}
	sess, err := s.readStagedOwnerSession(r, sqlite.SessionStageTOTPLogin)
	if err != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if !s.verifyTOTPFormPost(w, r, sess.CSRF) {
		return
	}

	now := s.store.AuthNow()
	if allowed, waitSec := s.ownerLoginLimiter.allow("totp:"+s.clientIPKeyForRequest(r), now); !allowed {
		s.diag.authDenied.Add(1)
		w.Header().Set("Retry-After", strconv.Itoa(waitSec))
		s.renderTOTPStep(w, http.StatusTooManyRequests, totpStepData{
			Title:    "Confirm with authenticator",
			Heading:  "Confirm with authenticator",
			Subtitle: "Step 2 of 2. Enter the 6-digit code from your authenticator app.",
			Enroll:   false,
			CSRF:     sess.CSRF,
			Error:    "Too many verification attempts. Please wait and try again.",
		})
		return
	}

	code := r.PostFormValue("code")
	if err := s.store.VerifyAndConsumeOwnerTOTP(r.Context(), sess.Subject, code); err != nil {
		if errors.Is(err, sqlite.ErrTOTPInvalid) {
			s.diag.authDenied.Add(1)
			s.renderTOTPStep(w, http.StatusUnauthorized, totpStepData{
				Title:    "Confirm with authenticator",
				Heading:  "Confirm with authenticator",
				Subtitle: "Step 2 of 2. Enter the 6-digit code from your authenticator app.",
				Enroll:   false,
				CSRF:     sess.CSRF,
				Error:    "Invalid or already-used code. Wait for the next 6-digit code and try again.",
			})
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

	tok, err := s.promoteOwnerSession(r.Context(), sess.SessionHash, sess.WorkspaceID, sess.Subject)
	if err != nil {
		if errors.Is(err, sqlite.ErrBusy) {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "service busy", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	s.setSessionCookieTTL(w, tok, ownerSessionTTL)
	http.Redirect(w, r, "/investigate", http.StatusSeeOther)
}
