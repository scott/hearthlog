package server

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/getledge/ledge/internal/storage/sqlite"
)

const (
	ceremonyCookie     = "ledge_ceremony"
	hostCeremonyCookie = "__Host-ledge_ceremony"

	stagedLoginTTL  = 5 * time.Minute
	stagedEnrollTTL = 10 * time.Minute
	freshSessionAge = 10 * time.Minute
)

var passkeyStepTmpl = template.Must(template.New("passkey-step").Parse(`<!DOCTYPE html>
<html lang="en"><head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="strict-origin">
<title>{{.Title}} — Ledge</title>
<link rel="icon" type="image/svg+xml" href="/assets/favicon.svg">
<link rel="icon" href="/favicon.ico" sizes="32x32">
<link rel="stylesheet" href="/assets/style.css">
<script src="/assets/theme.js"></script>
<script src="/assets/passkey.js" defer></script>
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
{{if .Enroll}}
<div class="login-form">
<label for="pk-name">Passkey name</label>
<input id="pk-name" type="text" data-passkey-name maxlength="60" value="My device">
<button type="button" class="btn-primary" data-passkey-register data-csrf="{{.CSRF}}" disabled>Create passkey</button>
</div>
{{else}}
<div class="login-form">
<button type="button" class="btn-primary" data-passkey-login data-csrf="{{.CSRF}}" disabled>Use passkey</button>
</div>
{{end}}
<p class="login-passkey-msg" data-passkey-msg role="status"></p>
<form method="POST" action="/logout">
<input type="hidden" name="csrf" value="{{.CSRF}}">
<button type="submit" class="btn-secondary btn-full">Start over</button>
</form>
</main>
</body></html>`))

var setupPasswordTmpl = template.Must(template.New("setup-password").Parse(`<!DOCTYPE html>
<html lang="en"><head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="strict-origin">
<title>Set up Ledge</title>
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
{{if .Invalid}}
<h2 class="login-step-title">Setup link not valid</h2>
<p class="login-error" role="alert">{{.Error}}</p>
{{else}}
<div class="step-pills" aria-hidden="true"><span class="step-bar step-on"></span><span class="step-bar"></span></div>
<h2 class="login-step-title">Set your owner password</h2>
<p class="login-sub">Step 1 of 2 for <strong>{{.Username}}</strong> (workspace <code>{{.WorkspaceID}}</code>). {{if .UseTOTP}}Next you will set up an authenticator app (TOTP).{{else}}Next you will add a passkey.{{end}}</p>
{{if .Error}}<p class="login-error" role="alert">{{.Error}}</p>{{end}}
<form class="login-form" method="POST" action="/setup/{{.Token}}">
<label for="setup-password">Password (at least 12 characters)</label>
<input id="setup-password" type="password" name="password" required minlength="12" maxlength="128" autocomplete="new-password">
<label for="setup-confirm">Confirm password</label>
<input id="setup-confirm" type="password" name="confirm" required minlength="12" maxlength="128" autocomplete="new-password">
<button type="submit" class="btn-primary">{{if .UseTOTP}}Continue to authenticator{{else}}Continue to passkey{{end}}</button>
</form>
{{end}}
</main>
</body></html>`))

type securityKeyView struct {
	ID          int64
	Name        string
	BackupState bool
	CreatedAt   string
	LastUsedAt  string
}

type securityView struct {
	ActiveNav       string
	AppVersion      string
	UpdateAvailable bool
	Rail            adminRailData
	CSRF            string
	Role            string
	WorkspaceID     string
	Subject         string
	IsOperator      bool
	IsOwner         bool
	UseTOTP         bool
	TOTPConfirmed   bool
	TOTPCreatedAt   string
	TOTPLastUsedAt  string
	Keys            []securityKeyView
	Fresh           bool
	MaxKeys         int
	Full            bool
	Only            bool
	Notice          string
	Error           string
}

func deriveWebAuthn(origin string) (*webauthn.WebAuthn, error) {
	u, err := url.Parse(strings.TrimRight(origin, "/"))
	if err != nil || u.Host == "" {
		return nil, errors.New("invalid webauthn origin")
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) != nil {
		// WebAuthn RP IDs cannot be IP literals; localhost or DNS names only.
		return nil, nil
	}
	okScheme := u.Scheme == "https" || (u.Scheme == "http" && host == "localhost")
	if !okScheme {
		return nil, nil
	}
	normOrigin := u.Scheme + "://" + strings.ToLower(u.Host)
	return webauthn.New(&webauthn.Config{
		RPID:                  host,
		RPDisplayName:         "Ledge",
		RPOrigins:             []string{normOrigin},
		AttestationPreference: protocol.PreferNoAttestation,
		Timeouts: webauthn.TimeoutsConfig{
			Login:        webauthn.TimeoutConfig{Enforce: true, Timeout: sqlite.WebAuthnChallengeTT, TimeoutUVD: sqlite.WebAuthnChallengeTT},
			Registration: webauthn.TimeoutConfig{Enforce: true, Timeout: sqlite.WebAuthnChallengeTT, TimeoutUVD: sqlite.WebAuthnChallengeTT},
		},
	})
}

type waOwnerUser struct {
	acct  sqlite.OwnerAccount
	keys  []sqlite.OwnerPasskey
	creds []webauthn.Credential
}

func (w *waOwnerUser) WebAuthnID() []byte                         { return w.acct.WebAuthnHandle }
func (w *waOwnerUser) WebAuthnName() string                       { return w.acct.Username }
func (w *waOwnerUser) WebAuthnDisplayName() string                { return w.acct.Username }
func (w *waOwnerUser) WebAuthnCredentials() []webauthn.Credential { return w.creds }

func (w *waOwnerUser) findKey(credID []byte) *sqlite.OwnerPasskey {
	for i := range w.keys {
		if bytes.Equal(w.keys[i].CredID, credID) {
			return &w.keys[i]
		}
	}
	return nil
}

func (w *waOwnerUser) descriptors() []protocol.CredentialDescriptor {
	out := make([]protocol.CredentialDescriptor, 0, len(w.creds))
	for _, c := range w.creds {
		out = append(out, c.Descriptor())
	}
	return out
}

func (s *Server) loadWAOwnerUser(ctx context.Context, username string) (*waOwnerUser, error) {
	acct, err := s.store.GetOwnerAccount(ctx, username)
	if err != nil {
		return nil, err
	}
	keys, err := s.store.ListOwnerPasskeys(ctx, username)
	if err != nil {
		return nil, err
	}
	w := &waOwnerUser{acct: acct, keys: keys}
	for _, k := range keys {
		var tr []protocol.AuthenticatorTransport
		for _, t := range k.Transports {
			tr = append(tr, protocol.AuthenticatorTransport(t))
		}
		w.creds = append(w.creds, webauthn.Credential{
			ID:                k.CredID,
			PublicKey:         k.PublicKey,
			AttestationType:   k.AttestationType,
			AttestationFormat: k.AttestationFormat,
			Transport:         tr,
			Flags: webauthn.CredentialFlags{
				UserPresent:    true,
				UserVerified:   true,
				BackupEligible: k.BackupEligible,
				BackupState:    k.BackupState,
			},
			Authenticator: webauthn.Authenticator{
				AAGUID:    k.AAGUID,
				SignCount: k.SignCount,
			},
		})
	}
	return w, nil
}

func (s *Server) ceremonyCookieName() string {
	if s.isHTTPS {
		return hostCeremonyCookie
	}
	return ceremonyCookie
}

func (s *Server) readStagedOwnerSession(r *http.Request, wantStage string) (sqlite.Session, error) {
	if !s.hasOwnerAuth {
		return sqlite.Session{}, sqlite.ErrUnauthorized
	}
	c, err := uniqueCookie(r, s.sessionCookieName())
	if err != nil || len(c.Value) != 64 {
		return sqlite.Session{}, sqlite.ErrUnauthorized
	}
	if _, err := hex.DecodeString(c.Value); err != nil {
		return sqlite.Session{}, sqlite.ErrUnauthorized
	}
	sess, err := s.store.GetStagedSession(r.Context(), sha256Hex(c.Value), wantStage)
	if err != nil {
		return sqlite.Session{}, err
	}
	if sess.Issuer != "owner" {
		return sqlite.Session{}, sqlite.ErrUnauthorized
	}
	return sess, nil
}

func (s *Server) createStagedOwnerSession(ctx context.Context, workspaceID, username, stage string, ttl time.Duration) (string, error) {
	raw, err := randHexString(32)
	if err != nil {
		return "", err
	}
	csrf, err := randHexString(32)
	if err != nil {
		return "", err
	}
	now := s.store.AuthNow().UTC()
	sess := sqlite.Session{
		SessionHash: sha256Hex(raw),
		WorkspaceID: workspaceID,
		Role:        sqlite.RoleOperator,
		Issuer:      "owner",
		Subject:     username,
		CSRF:        csrf,
		CreatedAt:   now.UnixMicro(),
		ExpiresAt:   now.Add(ttl).UnixMicro(),
	}
	if err := s.store.CreateStagedSession(ctx, sess, stage, false); err != nil {
		return "", err
	}
	return raw, nil
}

func (s *Server) promoteOwnerSession(ctx context.Context, oldHash, workspaceID, username string) (string, error) {
	raw, err := randHexString(32)
	if err != nil {
		return "", err
	}
	csrf, err := randHexString(32)
	if err != nil {
		return "", err
	}
	now := s.store.AuthNow().UTC()
	sess := sqlite.Session{
		SessionHash: sha256Hex(raw),
		WorkspaceID: workspaceID,
		Role:        sqlite.RoleOperator,
		Issuer:      "owner",
		Subject:     username,
		CSRF:        csrf,
		CreatedAt:   now.UnixMicro(),
		ExpiresAt:   now.Add(ownerSessionTTL).UnixMicro(),
	}
	if err := s.store.PromoteStagedSession(ctx, oldHash, sess); err != nil {
		return "", err
	}
	return raw, nil
}

func (s *Server) startPasskeyCeremony(w http.ResponseWriter, r *http.Request, purpose, sessionHash string, sd *webauthn.SessionData) error {
	tok, err := randHexString(32)
	if err != nil {
		return err
	}
	b, err := json.Marshal(sd)
	if err != nil {
		return err
	}
	if err := s.store.SaveWebAuthnChallenge(r.Context(), tok, purpose, sessionHash, string(b)); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     s.ceremonyCookieName(),
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.isHTTPS,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(sqlite.WebAuthnChallengeTT.Seconds()),
	})
	return nil
}

func (s *Server) takePasskeyCeremony(w http.ResponseWriter, r *http.Request, purpose, sessionHash string) (*webauthn.SessionData, error) {
	tok := ""
	if c, err := uniqueCookie(r, s.ceremonyCookieName()); err == nil {
		tok = c.Value
	}
	http.SetCookie(w, &http.Cookie{
		Name:     s.ceremonyCookieName(),
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.isHTTPS,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	data, err := s.store.TakeWebAuthnChallenge(r.Context(), tok, purpose, sessionHash)
	if err != nil {
		return nil, err
	}
	var sd webauthn.SessionData
	if err := json.Unmarshal([]byte(data), &sd); err != nil {
		return nil, sqlite.ErrChallenge
	}
	return &sd, nil
}

func writePasskeyJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	_ = enc.Encode(v)
}

func writePasskeyErr(w http.ResponseWriter, status int, msg string) {
	writePasskeyJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) verifyPasskeyPost(w http.ResponseWriter, r *http.Request, csrf string) bool {
	if r.Header.Get("Origin") != s.origin {
		s.diag.authDenied.Add(1)
		writePasskeyErr(w, http.StatusForbidden, "Forbidden")
		return false
	}
	ct := r.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		writePasskeyErr(w, http.StatusUnsupportedMediaType, "Unsupported media type")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32768)
	if err := r.ParseForm(); err != nil {
		writePasskeyErr(w, http.StatusBadRequest, "Invalid request")
		return false
	}
	if subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf")), []byte(csrf)) != 1 {
		s.diag.authDenied.Add(1)
		writePasskeyErr(w, http.StatusForbidden, "Forbidden")
		return false
	}
	return true
}

func (s *Server) isFreshSession(sess sqlite.Session) bool {
	age := s.store.AuthNow().UTC().Sub(time.UnixMicro(sess.CreatedAt).UTC())
	return age >= 0 && age <= freshSessionAge
}

// ---- Step 2 of 2: Passkey sign-in ----

func (s *Server) loginPasskeyGET(w http.ResponseWriter, r *http.Request) {
	sess, err := s.readStagedOwnerSession(r, sqlite.SessionStagePasskeyLogin)
	if err != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = passkeyStepTmpl.Execute(w, struct {
		Title    string
		Heading  string
		Subtitle string
		Enroll   bool
		CSRF     string
	}{
		Title:    "Confirm with your passkey",
		Heading:  "Confirm with your passkey",
		Subtitle: "Step 2 of 2. Sign-in requires both your password and your passkey.",
		Enroll:   false,
		CSRF:     sess.CSRF,
	})
}

func (s *Server) loginPasskeyBeginPOST(w http.ResponseWriter, r *http.Request) {
	if !s.hasOwnerAuth || s.wa == nil {
		writePasskeyErr(w, http.StatusNotFound, "Passkeys are not available on this server address.")
		return
	}
	sess, err := s.readStagedOwnerSession(r, sqlite.SessionStagePasskeyLogin)
	if err != nil {
		writePasskeyErr(w, http.StatusUnauthorized, "Start again with your password.")
		return
	}
	if !s.verifyPasskeyPost(w, r, sess.CSRF) {
		return
	}
	if allowed, waitSec := s.ownerLoginLimiter.allow("passkey:"+s.clientIPKeyForRequest(r), s.store.AuthNow()); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(waitSec))
		writePasskeyErr(w, http.StatusTooManyRequests, "Too many attempts. Please wait and try again.")
		return
	}
	wu, err := s.loadWAOwnerUser(r.Context(), sess.Subject)
	if err != nil || len(wu.creds) == 0 {
		writePasskeyErr(w, http.StatusUnauthorized, "No passkey found for this account.")
		return
	}
	opts, sd, err := s.wa.BeginLogin(wu, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		writePasskeyErr(w, http.StatusInternalServerError, "Failed to start passkey verification.")
		return
	}
	if err := s.startPasskeyCeremony(w, r, sqlite.PurposePasskeyLogin, sess.SessionHash, sd); err != nil {
		writePasskeyErr(w, http.StatusServiceUnavailable, "Service busy. Try again.")
		return
	}
	writePasskeyJSON(w, http.StatusOK, opts)
}

func (s *Server) loginPasskeyFinishPOST(w http.ResponseWriter, r *http.Request) {
	if !s.hasOwnerAuth || s.wa == nil {
		writePasskeyErr(w, http.StatusNotFound, "Passkeys are not available on this server address.")
		return
	}
	sess, err := s.readStagedOwnerSession(r, sqlite.SessionStagePasskeyLogin)
	if err != nil {
		writePasskeyErr(w, http.StatusUnauthorized, "Start again with your password.")
		return
	}
	if !s.verifyPasskeyPost(w, r, sess.CSRF) {
		return
	}
	sd, err := s.takePasskeyCeremony(w, r, sqlite.PurposePasskeyLogin, sess.SessionHash)
	if err != nil {
		s.diag.authDenied.Add(1)
		writePasskeyErr(w, http.StatusUnauthorized, "This passkey request expired or was already used; try again.")
		return
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes([]byte(r.PostFormValue("credential")))
	var cred *webauthn.Credential
	var wu *waOwnerUser
	if err == nil {
		wu, err = s.loadWAOwnerUser(r.Context(), sess.Subject)
		if err == nil {
			cred, err = s.wa.ValidateLogin(wu, *sd, parsed)
		}
	}
	if err != nil || cred == nil || !cred.Flags.UserVerified || wu.findKey(cred.ID) == nil {
		s.diag.authDenied.Add(1)
		writePasskeyErr(w, http.StatusUnauthorized, "That passkey did not verify. Try again, or start over with your password.")
		return
	}
	k := wu.findKey(cred.ID)
	_ = s.store.RecordOwnerPasskeyUse(r.Context(), k.ID, cred.Authenticator.SignCount, cred.Flags.BackupState)

	tok, err := s.promoteOwnerSession(r.Context(), sess.SessionHash, sess.WorkspaceID, sess.Subject)
	if err != nil {
		writePasskeyErr(w, http.StatusServiceUnavailable, "Could not complete sign-in. Try again.")
		return
	}
	s.setSessionCookieTTL(w, tok, ownerSessionTTL)
	writePasskeyJSON(w, http.StatusOK, map[string]string{"next": "/investigate"})
}

// ---- One-time setup link: password, then first passkey ----

func (s *Server) setupLinkGET(w http.ResponseWriter, r *http.Request) {
	if !s.hasOwnerAuth {
		http.NotFound(w, r)
		return
	}
	tok := strings.TrimPrefix(r.URL.Path, "/setup/")
	acct, err := s.store.ValidateOwnerSetupLink(r.Context(), tok)
	if err != nil {
		s.renderSetupPassword(w, http.StatusNotFound, "", "", "", "This setup link is invalid, expired, or already used. Run `ledge setup-owner` on the server for a new link.", true)
		return
	}
	s.renderSetupPassword(w, http.StatusOK, tok, acct.Username, acct.WorkspaceID, "", false)
}

func (s *Server) setupLinkPOST(w http.ResponseWriter, r *http.Request) {
	if !s.hasOwnerAuth {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Origin") != s.origin {
		s.diag.authDenied.Add(1)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	tok := strings.TrimPrefix(r.URL.Path, "/setup/")
	acct, err := s.store.ValidateOwnerSetupLink(r.Context(), tok)
	if err != nil {
		s.renderSetupPassword(w, http.StatusNotFound, "", "", "", "This setup link is invalid, expired, or already used. Run `ledge setup-owner` on the server for a new link.", true)
		return
	}
	pw := r.PostFormValue("password")
	confirm := r.PostFormValue("confirm")
	if pw != confirm {
		s.renderSetupPassword(w, http.StatusBadRequest, tok, acct.Username, acct.WorkspaceID, "Passwords do not match.", false)
		return
	}
	hash, err := sqlite.HashOwnerPassword(pw)
	if err != nil {
		s.renderSetupPassword(w, http.StatusBadRequest, tok, acct.Username, acct.WorkspaceID, fmt.Sprintf("Password must be between %d and %d characters.", sqlite.MinOwnerPassLen, sqlite.MaxOwnerPassLen), false)
		return
	}

	updated, err := s.store.ConsumeOwnerSetupLink(r.Context(), tok, hash)
	if err != nil {
		s.renderSetupPassword(w, http.StatusNotFound, "", "", "", "This setup link is invalid, expired, or already used.", true)
		return
	}

	stage := sqlite.SessionStagePasskeyEnroll
	nextPath := "/setup/passkey"
	if s.wa == nil {
		stage = sqlite.SessionStageTOTPEnroll
		nextPath = "/setup/totp"
	}
	stagedTok, err := s.createStagedOwnerSession(r.Context(), updated.WorkspaceID, updated.Username, stage, stagedEnrollTTL)
	if err != nil {
		http.Error(w, "service busy", http.StatusServiceUnavailable)
		return
	}
	s.setSessionCookieTTL(w, stagedTok, stagedEnrollTTL)
	http.Redirect(w, r, nextPath, http.StatusSeeOther)
}

func (s *Server) renderSetupPassword(w http.ResponseWriter, status int, tok, username, workspaceID, errMsg string, invalid bool) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = setupPasswordTmpl.Execute(w, struct {
		Token       string
		Username    string
		WorkspaceID string
		UseTOTP     bool
		Error       string
		Invalid     bool
	}{
		Token:       tok,
		Username:    username,
		WorkspaceID: workspaceID,
		UseTOTP:     s.wa == nil,
		Error:       errMsg,
		Invalid:     invalid,
	})
}

func (s *Server) setupPasskeyGET(w http.ResponseWriter, r *http.Request) {
	sess, err := s.readStagedOwnerSession(r, sqlite.SessionStagePasskeyEnroll)
	if err != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = passkeyStepTmpl.Execute(w, struct {
		Title    string
		Heading  string
		Subtitle string
		Enroll   bool
		CSRF     string
	}{
		Title:    "Add your passkey",
		Heading:  "Add your passkey",
		Subtitle: "Step 2 of 2. Every sign-in requires your password and this passkey.",
		Enroll:   true,
		CSRF:     sess.CSRF,
	})
}

// ---- Passkey registration (first enrollment or adding backup passkey from /security) ----

var errPasskeyNotFresh = errors.New("passkey management requires fresh session")

func (s *Server) registerPasskeySession(r *http.Request) (sess sqlite.Session, isEnroll bool, err error) {
	if enrollSess, err := s.readStagedOwnerSession(r, sqlite.SessionStagePasskeyEnroll); err == nil {
		return enrollSess, true, nil
	}
	fullSess, err := s.readSession(r)
	if err != nil {
		return sqlite.Session{}, false, err
	}
	if fullSess.Issuer != "owner" || !s.isFreshSession(fullSess) {
		return sqlite.Session{}, false, errPasskeyNotFresh
	}
	return fullSess, false, nil
}

func (s *Server) writeRegisterPasskeySessionErr(w http.ResponseWriter, err error) {
	if errors.Is(err, sqlite.ErrUnauthorized) {
		s.diag.authDenied.Add(1)
		s.setNoticeCookie(w, noticeSessionExpired)
		writePasskeyJSON(w, http.StatusUnauthorized, map[string]string{
			"error":    "Your session expired. Please sign in again.",
			"redirect": "/login",
		})
		return
	}
	if errors.Is(err, errPasskeyNotFresh) {
		writePasskeyErr(w, http.StatusForbidden, "Sign out and sign in again, then add the passkey within 10 minutes.")
		return
	}
	w.Header().Set("Retry-After", "5")
	writePasskeyErr(w, http.StatusServiceUnavailable, "Service busy. Try again.")
}

func (s *Server) passkeyRegisterBeginPOST(w http.ResponseWriter, r *http.Request) {
	if !s.hasOwnerAuth || s.wa == nil {
		writePasskeyErr(w, http.StatusNotFound, "Passkeys are not available on this server address.")
		return
	}
	sess, _, err := s.registerPasskeySession(r)
	if err != nil {
		s.writeRegisterPasskeySessionErr(w, err)
		return
	}
	if !s.verifyPasskeyPost(w, r, sess.CSRF) {
		return
	}
	wu, err := s.loadWAOwnerUser(r.Context(), sess.Subject)
	if err != nil {
		writePasskeyErr(w, http.StatusInternalServerError, "Could not load account.")
		return
	}
	if len(wu.keys) >= sqlite.MaxOwnerPasskeys {
		writePasskeyErr(w, http.StatusBadRequest, fmt.Sprintf("You already have %d passkeys; remove one first.", sqlite.MaxOwnerPasskeys))
		return
	}
	opts, sd, err := s.wa.BeginRegistration(wu,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{UserVerification: protocol.VerificationRequired}),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementPreferred),
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
		webauthn.WithExclusions(wu.descriptors()),
	)
	if err != nil {
		writePasskeyErr(w, http.StatusInternalServerError, "Failed to start passkey registration.")
		return
	}
	if err := s.startPasskeyCeremony(w, r, sqlite.PurposePasskeyRegister, sess.SessionHash, sd); err != nil {
		writePasskeyErr(w, http.StatusServiceUnavailable, "Service busy. Try again.")
		return
	}
	writePasskeyJSON(w, http.StatusOK, opts)
}

func (s *Server) passkeyRegisterFinishPOST(w http.ResponseWriter, r *http.Request) {
	if !s.hasOwnerAuth || s.wa == nil {
		writePasskeyErr(w, http.StatusNotFound, "Passkeys are not available on this server address.")
		return
	}
	sess, isEnroll, err := s.registerPasskeySession(r)
	if err != nil {
		s.writeRegisterPasskeySessionErr(w, err)
		return
	}
	if !s.verifyPasskeyPost(w, r, sess.CSRF) {
		return
	}
	sd, err := s.takePasskeyCeremony(w, r, sqlite.PurposePasskeyRegister, sess.SessionHash)
	if err != nil {
		writePasskeyErr(w, http.StatusBadRequest, "This passkey request expired or was already used; try again.")
		return
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes([]byte(r.PostFormValue("credential")))
	if err != nil {
		writePasskeyErr(w, http.StatusBadRequest, "The browser sent a passkey Ledge could not read.")
		return
	}
	wu, err := s.loadWAOwnerUser(r.Context(), sess.Subject)
	if err != nil {
		writePasskeyErr(w, http.StatusInternalServerError, "Could not load account.")
		return
	}
	cred, err := s.wa.CreateCredential(wu, *sd, parsed)
	if err != nil || !cred.Flags.UserVerified {
		writePasskeyErr(w, http.StatusBadRequest, "That passkey could not be verified. Try again.")
		return
	}
	pk := sqlite.OwnerPasskey{
		Username:          sess.Subject,
		CredID:            cred.ID,
		PublicKey:         cred.PublicKey,
		SignCount:         cred.Authenticator.SignCount,
		AAGUID:            cred.Authenticator.AAGUID,
		AttestationType:   cred.AttestationType,
		AttestationFormat: cred.AttestationFormat,
		BackupEligible:    cred.Flags.BackupEligible,
		BackupState:       cred.Flags.BackupState,
		Name:              r.PostFormValue("name"),
	}
	for _, t := range cred.Transport {
		pk.Transports = append(pk.Transports, string(t))
	}
	if _, err := s.store.AddOwnerPasskey(r.Context(), pk); err != nil {
		if errors.Is(err, sqlite.ErrPasskeyLimit) {
			writePasskeyErr(w, http.StatusBadRequest, "Maximum number of passkeys reached.")
			return
		}
		writePasskeyErr(w, http.StatusServiceUnavailable, "Could not save passkey. Try again.")
		return
	}
	if isEnroll {
		tok, err := s.promoteOwnerSession(r.Context(), sess.SessionHash, sess.WorkspaceID, sess.Subject)
		if err != nil {
			writePasskeyErr(w, http.StatusServiceUnavailable, "Could not complete setup. Try again.")
			return
		}
		s.setSessionCookieTTL(w, tok, ownerSessionTTL)
		writePasskeyJSON(w, http.StatusOK, map[string]string{"next": "/investigate"})
		return
	}
	writePasskeyJSON(w, http.StatusOK, map[string]string{"next": "/security"})
}

// ---- Security & Passkeys management page ----

func (s *Server) securityGET(w http.ResponseWriter, r *http.Request) {
	sess, err := s.readSession(r)
	if err != nil {
		s.writeSessionErr(w, r, err)
		return
	}
	if sess.Issuer != "owner" {
		safeError(w, http.StatusNotFound, "not_found", "Not found", false)
		return
	}
	s.renderSecurityPage(w, r, sess, http.StatusOK, "", "")
}

func (s *Server) securityPasskeyRemovePOST(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireOperatorPostForm(w, r)
	if !ok {
		return
	}
	if sess.Issuer != "owner" {
		safeError(w, http.StatusNotFound, "not_found", "Not found", false)
		return
	}
	if !s.isFreshSession(sess) {
		s.renderSecurityPage(w, r, sess, http.StatusForbidden, "", "Sign out and sign in again, then remove the passkey within 10 minutes.")
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("id")), 10, 64)
	if err != nil || id <= 0 {
		s.renderSecurityPage(w, r, sess, http.StatusBadRequest, "", "Invalid passkey ID.")
		return
	}
	switch err := s.store.RemoveOwnerPasskey(r.Context(), sess.Subject, id); {
	case errors.Is(err, sqlite.ErrNotFound):
		s.renderSecurityPage(w, r, sess, http.StatusNotFound, "", "Passkey not found.")
	case errors.Is(err, sqlite.ErrLastPasskey):
		s.renderSecurityPage(w, r, sess, http.StatusConflict, "", "This is your only passkey. Add another before removing it.")
	case err != nil:
		safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
	default:
		s.renderSecurityPage(w, r, sess, http.StatusOK, "Passkey removed.", "")
	}
}

func (s *Server) renderSecurityPage(w http.ResponseWriter, r *http.Request, sess sqlite.Session, status int, notice, errMsg string) {
	keys, err := s.store.ListOwnerPasskeys(r.Context(), sess.Subject)
	if err != nil {
		safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
		return
	}
	kv := make([]securityKeyView, 0, len(keys))
	for _, k := range keys {
		used := "never"
		if k.LastUsedAt != nil {
			used = formatMicroTime(*k.LastUsedAt)
		}
		kv = append(kv, securityKeyView{
			ID:          k.ID,
			Name:        k.Name,
			BackupState: k.BackupState,
			CreatedAt:   formatMicroTime(k.CreatedAt),
			LastUsedAt:  used,
		})
	}
	activeSources := 0
	if srcs, serr := s.store.ListWorkspaceSources(r.Context(), sess.WorkspaceID); serr == nil {
		for _, src := range srcs {
			if src.RevokedAt == nil {
				activeSources++
			}
		}
	}
	activeAPITokens := 0
	if atoks, aerr := s.store.ListAPITokens(r.Context(), sess.WorkspaceID); aerr == nil {
		_, activeAPITokens = buildAPITokenViews(atoks, s.store.AuthNow().UTC().UnixMicro())
	}
	var alarmOn bool
	var alarmMsg string
	if sd, derr := s.store.Diagnostics(r.Context()); derr == nil {
		sdCopy := sd
		alarmOn, alarmMsg = healthAlarmSummary(&sdCopy)
	}
	var totpConfirmed bool
	totpCreated := "not enrolled"
	totpLastUsed := "never"
	if s.wa == nil {
		if tst, terr := s.store.GetOwnerTOTPStatus(r.Context(), sess.Subject); terr == nil && tst.Confirmed {
			totpConfirmed = true
			totpCreated = formatMicroTime(tst.CreatedAt)
			if tst.LastUsedAt != nil {
				totpLastUsed = formatMicroTime(*tst.LastUsedAt)
			}
		}
	}
	isOp := sess.Role == sqlite.RoleOperator
	updateAvail := s.hasAvailableUpdate(r.Context(), isOp)
	v := securityView{
		ActiveNav:       "admin",
		AppVersion:      s.appVersion(),
		UpdateAvailable: updateAvail,
		Rail: adminRailData{
			ActiveSection:   "passkeys",
			ActiveSources:   activeSources,
			ActiveAPITokens: activeAPITokens,
			PasskeyCount:    len(kv),
			IsOwner:         sess.Issuer == "owner",
			HealthAlarm:     alarmOn,
			HealthAlarmMsg:  alarmMsg,
			UpdateAvailable: updateAvail,
		},
		CSRF:           sess.CSRF,
		Role:           sess.Role,
		WorkspaceID:    sess.WorkspaceID,
		Subject:        sess.Subject,
		IsOperator:     isOp,
		IsOwner:        sess.Issuer == "owner",
		UseTOTP:        s.wa == nil,
		TOTPConfirmed:  totpConfirmed,
		TOTPCreatedAt:  totpCreated,
		TOTPLastUsedAt: totpLastUsed,
		Keys:           kv,
		Fresh:          s.isFreshSession(sess),
		MaxKeys:        sqlite.MaxOwnerPasskeys,
		Full:           len(kv) >= sqlite.MaxOwnerPasskeys,
		Only:           len(kv) <= 1,
		Notice:         notice,
		Error:          errMsg,
	}
	var bw boundedWriter
	if err := tmpl.ExecuteTemplate(&bw, "security-page", v); err != nil || bw.overflow {
		safeError(w, http.StatusInternalServerError, "internal", "Render failed", false)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(bw.Bytes())
}
