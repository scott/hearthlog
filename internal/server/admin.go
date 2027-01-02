package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/getledge/ledge/internal/alerts"
	"github.com/getledge/ledge/internal/model"
	"github.com/getledge/ledge/internal/storage/sqlite"
)

const (
	maxAdminRenderedSources = 256
	maxAdminRenderedTokens  = 200
)

type adminRailData struct {
	ActiveSection   string
	ActiveSources   int
	ActiveAPITokens int
	PasskeyCount    int
	IsOwner         bool
	HealthAlarm     bool
	HealthAlarmMsg  string
	UpdateAvailable bool
}

type sourceTokenView struct {
	TokenID   string
	Label     string
	CreatedAt string
	ExpiresAt string
	Status    string
	Draining  bool
	Revoked   bool
	Expired   bool
}

type adminSourceGroup struct {
	Source        sqlite.SourceRecord
	Tokens        []sourceTokenView
	ActiveTokens  int
	DrainingCount int
}

type apiTokenView struct {
	TokenID    string
	Name       string
	Scope      string
	CreatedAt  string
	LastUsedAt string
	ExpiresAt  string
	Status     string
	Revoked    bool
}

type adminView struct {
	ActiveNav               string
	AppVersion              string
	UpdateAvailable         bool
	Section                 string
	PageTitle               string
	Rail                    adminRailData
	Update                  updateView
	UpdateCheckErr          string
	UpdateApplying          bool
	CSRF                    string
	Role                    string
	WorkspaceID             string
	Subject                 string
	IsOperator              bool
	IsOwner                 bool
	Sources                 []sqlite.SourceRecord
	SourceGroups            []adminSourceGroup
	Tokens                  []sqlite.SourceToken
	APITokens               []apiTokenView
	TotalSources            int
	ActiveSources           int
	RevokedSources          int
	TotalTokens             int
	RenderedTokens          int
	ActiveTokens            int
	DrainingTokens          int
	ActiveAPITokens         int
	SourcesTruncated        bool
	TokensTruncated         bool
	Diag                    *sqlite.StoreDiagnostics
	DiskUsedPct             int
	ReaderUsedPct           int
	WALFramesPct            int
	WriterQueuePct          int
	IngestAccepted          int64
	IngestRejected          int64
	IngestDeduped           int64
	IngestRateLimited       int64
	StoragePressureRejected int64
	Notice                  string
	MintedToken             string
	MintedID                string
	MintedSrc               string
	MintedAPIToken          string
	MintedAPITokenID        string
	MintedAPITokenName      string
	MintedAPITokenScope     string
}

func (s *Server) requireOperator(w http.ResponseWriter, r *http.Request) (sqlite.Session, bool) {
	sess, err := s.readSession(r)
	if err != nil {
		s.writeSessionErr(w, r, err)
		return sqlite.Session{}, false
	}
	if sess.Role != sqlite.RoleOperator {
		s.diag.authDenied.Add(1)
		safeError(w, http.StatusForbidden, "forbidden", "Forbidden", false)
		return sqlite.Session{}, false
	}
	return sess, true
}

func (s *Server) adminIndexGET(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireOperator(w, r); !ok {
		return
	}
	http.Redirect(w, r, "/admin/sources", http.StatusSeeOther)
}

func (s *Server) adminSourcesGET(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireOperator(w, r)
	if !ok {
		return
	}
	s.renderAdminSources(w, r, sess, "", "", "", "", http.StatusOK)
}

func (s *Server) adminIngestGET(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireOperator(w, r)
	if !ok {
		return
	}
	s.renderAdminPage(w, r, sess, adminView{Section: "ingest"}, http.StatusOK)
}

func (s *Server) adminTokensGET(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireOperator(w, r)
	if !ok {
		return
	}
	s.renderAdminPage(w, r, sess, adminView{Section: "tokens"}, http.StatusOK)
}

func (s *Server) adminHealthGET(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireOperator(w, r)
	if !ok {
		return
	}
	s.renderAdminPage(w, r, sess, adminView{Section: "health"}, http.StatusOK)
}

func (s *Server) adminThemeGET(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireOperator(w, r)
	if !ok {
		return
	}
	s.renderAdminPage(w, r, sess, adminView{Section: "theme"}, http.StatusOK)
}

func (s *Server) adminSourcesPOST(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireOperator(w, r)
	if !ok {
		return
	}
	if r.Header.Get("Origin") != s.origin {
		s.diag.authDenied.Add(1)
		safeError(w, http.StatusForbidden, "forbidden", "Forbidden", false)
		return
	}
	if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		safeError(w, http.StatusUnsupportedMediaType, "unsupported_media", "Unsupported media type", false)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		safeError(w, http.StatusBadRequest, "invalid_query", "Invalid form", false)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf")), []byte(sess.CSRF)) != 1 {
		s.diag.authDenied.Add(1)
		safeError(w, http.StatusForbidden, "forbidden", "Forbidden", false)
		return
	}

	action := r.PostFormValue("action")
	switch action {
	case "create_source":
		srcID := r.PostFormValue("source_id")
		service, ok1 := sqlite.SanitizeLabel(r.PostFormValue("service"))
		env, ok2 := sqlite.SanitizeLabel(r.PostFormValue("environment"))
		label := r.PostFormValue("label")
		if label != "" {
			var ok3 bool
			label, ok3 = sqlite.SanitizeLabel(label)
			if !ok3 {
				safeError(w, http.StatusBadRequest, "invalid_query", "Invalid label", false)
				return
			}
		}
		if !sqlite.IsValidIdentifier(srcID) || !ok1 || !ok2 {
			safeError(w, http.StatusBadRequest, "invalid_query", "Invalid source fields", false)
			return
		}
		tokPlain, tokID, err := mintSourceToken()
		if err != nil {
			safeError(w, http.StatusInternalServerError, "internal", "Internal error", false)
			return
		}
		err = s.store.CreateSourceWithToken(r.Context(), sess.WorkspaceID, srcID, service, env, tokID, sha256Hex(tokPlain), label)
		if err != nil {
			s.writeAdminStoreErr(w, err)
			return
		}
		s.renderAdminSources(w, r, sess, "Source created. Copy the token now; it will not be shown again.", tokPlain, tokID, srcID, http.StatusCreated)

	case "rotate_token":
		srcID := r.PostFormValue("source_id")
		if !sqlite.IsValidIdentifier(srcID) {
			safeError(w, http.StatusBadRequest, "invalid_query", "Invalid source id", false)
			return
		}
		label := r.PostFormValue("label")
		if label != "" {
			var ok3 bool
			label, ok3 = sqlite.SanitizeLabel(label)
			if !ok3 {
				safeError(w, http.StatusBadRequest, "invalid_query", "Invalid label", false)
				return
			}
		}
		var overlapExpiry *int64
		if rawOverlap := r.PostFormValue("overlap_minutes"); rawOverlap != "" {
			mins, err := strconv.Atoi(rawOverlap)
			if err != nil || mins < 0 || mins > 10080 {
				safeError(w, http.StatusBadRequest, "invalid_query", "Invalid overlap", false)
				return
			}
			exp := s.store.AuthNow().UTC().Add(time.Duration(mins) * time.Minute).UnixMicro()
			overlapExpiry = &exp
		}
		tokPlain, tokID, err := mintSourceToken()
		if err != nil {
			safeError(w, http.StatusInternalServerError, "internal", "Internal error", false)
			return
		}
		err = s.store.RotateSourceToken(r.Context(), sess.WorkspaceID, srcID, tokID, sha256Hex(tokPlain), label, overlapExpiry)
		if err != nil {
			s.writeAdminStoreErr(w, err)
			return
		}
		s.renderAdminSources(w, r, sess, "Token rotated. Copy the new token now; it will not be shown again.", tokPlain, tokID, srcID, http.StatusOK)

	case "revoke_token":
		tokID := r.PostFormValue("token_id")
		if !sqlite.IsValidIdentifier(tokID) {
			safeError(w, http.StatusBadRequest, "invalid_query", "Invalid token id", false)
			return
		}
		if err := s.store.RevokeSourceToken(r.Context(), sess.WorkspaceID, tokID); err != nil {
			s.writeAdminStoreErr(w, err)
			return
		}
		s.renderAdminSources(w, r, sess, "Token revoked.", "", "", "", http.StatusOK)

	case "revoke_source":
		srcID := r.PostFormValue("source_id")
		if !sqlite.IsValidIdentifier(srcID) {
			safeError(w, http.StatusBadRequest, "invalid_query", "Invalid source id", false)
			return
		}
		if err := s.store.RevokeSource(r.Context(), sess.WorkspaceID, srcID); err != nil {
			s.writeAdminStoreErr(w, err)
			return
		}
		s.renderAdminSources(w, r, sess, "Source revoked.", "", "", "", http.StatusOK)

	default:
		safeError(w, http.StatusBadRequest, "invalid_query", "Invalid action", false)
	}
}

func (s *Server) writeAdminStoreErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sqlite.ErrNotFound):
		safeError(w, http.StatusNotFound, "not_found", "Not found", false)
	case errors.Is(err, sqlite.ErrSourceExists):
		safeError(w, http.StatusConflict, "batch_conflict", "Source already exists", false)
	case errors.Is(err, sqlite.ErrSourceLimit):
		safeError(w, http.StatusConflict, "source_limit", "Source limit reached for workspace", false)
	case errors.Is(err, sqlite.ErrTokenLimit):
		safeError(w, http.StatusConflict, "token_limit", "Token limit reached for source", false)
	case errors.Is(err, sqlite.ErrAPITokenLimit):
		safeError(w, http.StatusConflict, "token_limit", "API token limit reached", false)
	case errors.Is(err, model.ErrValidation):
		safeError(w, http.StatusBadRequest, "invalid_query", "Invalid request", false)
	case errors.Is(err, sqlite.ErrBusy):
		w.Header().Set("Retry-After", "5")
		safeError(w, http.StatusServiceUnavailable, "busy", "Service busy", true)
	default:
		w.Header().Set("Retry-After", "5")
		safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
	}
}

func (s *Server) requireOperatorPostForm(w http.ResponseWriter, r *http.Request) (sqlite.Session, bool) {
	return s.requireOperatorPostFormLimit(w, r, 4096)
}

func (s *Server) requireOperatorPostFormLimit(w http.ResponseWriter, r *http.Request, maxBytes int64) (sqlite.Session, bool) {
	sess, ok := s.requireOperator(w, r)
	if !ok {
		return sqlite.Session{}, false
	}
	if r.Header.Get("Origin") != s.origin {
		s.diag.authDenied.Add(1)
		safeError(w, http.StatusForbidden, "forbidden", "Forbidden", false)
		return sqlite.Session{}, false
	}
	if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		safeError(w, http.StatusUnsupportedMediaType, "unsupported_media", "Unsupported media type", false)
		return sqlite.Session{}, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	if err := r.ParseForm(); err != nil {
		safeError(w, http.StatusBadRequest, "invalid_query", "Invalid form", false)
		return sqlite.Session{}, false
	}
	if subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf")), []byte(sess.CSRF)) != 1 {
		s.diag.authDenied.Add(1)
		safeError(w, http.StatusForbidden, "forbidden", "Forbidden", false)
		return sqlite.Session{}, false
	}
	return sess, true
}

func (s *Server) adminAPITokenCreatePOST(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireOperatorPostForm(w, r)
	if !ok {
		return
	}
	name, okName := sqlite.SanitizeLabel(r.PostFormValue("name"))
	scope := strings.TrimSpace(r.PostFormValue("scope"))
	if !okName || (scope != sqlite.APIScopeRead && scope != sqlite.APIScopeOperatorRead) {
		safeError(w, http.StatusBadRequest, "invalid_query", "Invalid API token parameters", false)
		return
	}
	var ttl time.Duration
	if rawDays := strings.TrimSpace(r.PostFormValue("expiry_days")); rawDays != "" {
		days, err := strconv.Atoi(rawDays)
		if err != nil || days < 1 || days > 3650 {
			safeError(w, http.StatusBadRequest, "invalid_query", "Invalid expiry days", false)
			return
		}
		ttl = time.Duration(days) * 24 * time.Hour
	}
	tok, plaintext, err := s.store.CreateAPIToken(r.Context(), sess.WorkspaceID, name, scope, sess.Subject, ttl)
	if err != nil {
		s.writeAdminStoreErr(w, err)
		return
	}
	s.renderAdminSourcesWithAPIToken(w, r, sess,
		"API token created. Copy the token now; it will not be shown again.",
		plaintext, tok.TokenID, tok.Name, tok.Scope, http.StatusCreated)
}

func (s *Server) adminAPITokenRevokePOST(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireOperatorPostForm(w, r)
	if !ok {
		return
	}
	tokID := r.PostFormValue("token_id")
	if !sqlite.IsValidIdentifier(tokID) {
		safeError(w, http.StatusBadRequest, "invalid_query", "Invalid token id", false)
		return
	}
	if err := s.store.RevokeAPIToken(r.Context(), sess.WorkspaceID, tokID); err != nil {
		s.writeAdminStoreErr(w, err)
		return
	}
	s.renderAdminPage(w, r, sess, adminView{
		Section: "tokens",
		Notice:  "API token revoked.",
	}, http.StatusOK)
}

func formatMicroTime(micro int64) string {
	return time.UnixMicro(micro).UTC().Format("2006-01-02 15:04:05 UTC")
}

func formatMicroDate(micro int64) string {
	return time.UnixMicro(micro).UTC().Format("2006-01-02")
}

func formatRemainingMicro(expMicro, nowMicro int64) string {
	sec := (expMicro - nowMicro) / 1_000_000
	if sec <= 0 {
		return "expired"
	}
	if sec < 60 {
		return fmt.Sprintf("in %ds", sec)
	}
	if sec < 3600 {
		return fmt.Sprintf("in %dm", sec/60)
	}
	if sec < 86400 {
		return fmt.Sprintf("in %dh %dm", sec/3600, (sec%3600)/60)
	}
	return fmt.Sprintf("in %dd", sec/86400)
}

func clampPct(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func healthAlarmSummary(sd *sqlite.StoreDiagnostics) (bool, string) {
	if sd == nil {
		return false, ""
	}
	var parts []string
	if sd.DiskGuardActive {
		parts = append(parts, "Disk Guard active (new writes paused)")
	}
	if sd.WALHardCapActive {
		parts = append(parts, "WAL hard cap active")
	}
	if sd.RetentionAlarm {
		parts = append(parts, "Retention cleanup lagging")
	}
	if len(parts) == 0 {
		return false, ""
	}
	return true, strings.Join(parts, " · ")
}

func buildAPITokenViews(tokens []sqlite.APIToken, nowMicro int64) ([]apiTokenView, int) {
	out := make([]apiTokenView, 0, len(tokens))
	active := 0
	for _, tok := range tokens {
		av := apiTokenView{
			TokenID:    tok.TokenID,
			Name:       tok.Name,
			Scope:      tok.Scope,
			CreatedAt:  formatMicroTime(tok.CreatedAt),
			LastUsedAt: "never",
			ExpiresAt:  "never",
			Status:     "active",
		}
		if tok.LastUsedAt != nil {
			av.LastUsedAt = formatMicroTime(*tok.LastUsedAt)
		}
		if tok.ExpiresAt != nil {
			av.ExpiresAt = formatMicroTime(*tok.ExpiresAt)
		}
		switch {
		case tok.RevokedAt != nil:
			av.Status = "revoked"
			av.Revoked = true
		case tok.ExpiresAt != nil && *tok.ExpiresAt <= nowMicro:
			av.Status = "expired"
		default:
			active++
		}
		out = append(out, av)
	}
	return out, active
}

func buildSourceGroups(sources []sqlite.SourceRecord, tokens []sqlite.SourceToken, nowMicro int64) ([]adminSourceGroup, int) {
	groups := make([]adminSourceGroup, len(sources))
	byID := make(map[string]int, len(sources))
	for i, src := range sources {
		groups[i] = adminSourceGroup{Source: src}
		byID[src.ID] = i
	}
	drainingTotal := 0
	for _, tok := range tokens {
		idx, ok := byID[tok.SourceID]
		if !ok {
			continue
		}
		tv := sourceTokenView{
			TokenID:   tok.TokenID,
			Label:     tok.Label,
			CreatedAt: formatMicroDate(tok.CreatedAt),
			Status:    "active",
		}
		switch {
		case tok.RevokedAt != nil:
			tv.Status = "revoked"
			tv.Revoked = true
		case tok.ExpiresAt != nil && *tok.ExpiresAt <= nowMicro:
			tv.Status = "expired"
			tv.Expired = true
		case tok.ExpiresAt != nil:
			tv.Status = "draining"
			tv.Draining = true
			tv.ExpiresAt = formatRemainingMicro(*tok.ExpiresAt, nowMicro)
			groups[idx].ActiveTokens++
			groups[idx].DrainingCount++
			drainingTotal++
		default:
			groups[idx].ActiveTokens++
		}
		groups[idx].Tokens = append(groups[idx].Tokens, tv)
	}
	return groups, drainingTotal
}

func (s *Server) renderAdminSources(w http.ResponseWriter, r *http.Request, sess sqlite.Session, notice, minted, mintedID, mintedSrc string, status int) {
	s.renderAdminPage(w, r, sess, adminView{
		Section:     "sources",
		Notice:      notice,
		MintedToken: minted,
		MintedID:    mintedID,
		MintedSrc:   mintedSrc,
	}, status)
}

func (s *Server) renderAdminSourcesWithAPIToken(w http.ResponseWriter, r *http.Request, sess sqlite.Session, notice, minted, mintedID, mintedName, mintedScope string, status int) {
	s.renderAdminPage(w, r, sess, adminView{
		Section:             "tokens",
		Notice:              notice,
		MintedAPIToken:      minted,
		MintedAPITokenID:    mintedID,
		MintedAPITokenName:  mintedName,
		MintedAPITokenScope: mintedScope,
	}, status)
}

func adminPageTitle(section string) string {
	switch section {
	case "ingest":
		return "Ledge - Admin · Ingest Setup"
	case "tokens":
		return "Ledge - Admin · API Tokens"
	case "health":
		return "Ledge - Admin · SQLite Health"
	case "theme":
		return "Ledge - Admin · Theme"
	case "updates":
		return "Ledge - Admin · Updates"
	default:
		return "Ledge - Admin · Sources"
	}
}

func (s *Server) renderAdminPage(w http.ResponseWriter, r *http.Request, sess sqlite.Session, v adminView, status int) {
	if v.Section == "" {
		v.Section = "sources"
	}
	sources, err := s.store.ListWorkspaceSources(r.Context(), sess.WorkspaceID)
	if err != nil {
		safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
		return
	}
	tokens, err := s.store.ListSourceTokens(r.Context(), sess.WorkspaceID)
	if err != nil {
		safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
		return
	}
	apiTokens, err := s.store.ListAPITokens(r.Context(), sess.WorkspaceID)
	if err != nil {
		safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
		return
	}
	nowMicro := s.store.AuthNow().UTC().UnixMicro()
	totalSources := len(sources)
	activeSources := 0
	revokedSources := 0
	for _, src := range sources {
		if src.RevokedAt != nil {
			revokedSources++
		} else {
			activeSources++
		}
	}
	sourcesTruncated := false
	if len(sources) > maxAdminRenderedSources {
		sources = sources[:maxAdminRenderedSources]
		sourcesTruncated = true
	}
	totalTokens := len(tokens)
	activeTokens := 0
	for _, tok := range tokens {
		if tok.RevokedAt == nil && (tok.ExpiresAt == nil || *tok.ExpiresAt > nowMicro) {
			activeTokens++
		}
	}
	tokensTruncated := false
	if len(tokens) > maxAdminRenderedTokens {
		tokens = tokens[:maxAdminRenderedTokens]
		tokensTruncated = true
	}
	apiViews, activeAPITokens := buildAPITokenViews(apiTokens, nowMicro)
	sourceGroups, drainingTokens := buildSourceGroups(sources, tokens, nowMicro)

	var passkeyCount int
	if sess.Issuer == "owner" {
		if keys, kerr := s.store.ListOwnerPasskeys(r.Context(), sess.Subject); kerr == nil {
			passkeyCount = len(keys)
		}
	}

	uv := s.loadUpdateView(r.Context())
	if v.UpdateCheckErr != "" {
		uv.CheckError = v.UpdateCheckErr
	}
	if v.UpdateApplying {
		uv.Updating = true
	}

	v.ActiveNav = "admin"
	v.AppVersion = s.appVersion()
	v.UpdateAvailable = uv.Ready
	v.Update = uv
	v.PageTitle = adminPageTitle(v.Section)
	v.CSRF = sess.CSRF
	v.Role = sess.Role
	v.WorkspaceID = sess.WorkspaceID
	v.Subject = sess.Subject
	v.IsOperator = sess.Role == sqlite.RoleOperator
	v.IsOwner = sess.Issuer == "owner"
	v.Sources = sources
	v.SourceGroups = sourceGroups
	v.Tokens = tokens
	v.TotalSources = totalSources
	v.ActiveSources = activeSources
	v.RevokedSources = revokedSources
	v.TotalTokens = totalTokens
	v.RenderedTokens = len(tokens)
	v.ActiveTokens = activeTokens
	v.DrainingTokens = drainingTokens
	v.ActiveAPITokens = activeAPITokens
	v.SourcesTruncated = sourcesTruncated
	v.TokensTruncated = tokensTruncated
	v.APITokens = apiViews
	if sd, derr := s.store.Diagnostics(r.Context()); derr == nil {
		sdCopy := sd
		v.Diag = &sdCopy
		if sd.TotalDiskBytes > 0 {
			v.DiskUsedPct = clampPct(100 - int(math.Round(sd.FreeDiskPercent)))
		}
		if sd.ReadersOpen > 0 {
			v.ReaderUsedPct = clampPct(sd.ReadersInUse * 100 / sd.ReadersOpen)
		}
		if sd.WALLogFrames > 0 {
			v.WALFramesPct = clampPct(int(sd.WALCheckpointedFrames * 100 / sd.WALLogFrames))
		} else {
			v.WALFramesPct = 100
		}
		v.WriterQueuePct = clampPct(sd.WriterQueuedJobs * 100 / 64)
	}
	alarmOn, alarmMsg := healthAlarmSummary(v.Diag)
	v.Rail = adminRailData{
		ActiveSection:   v.Section,
		ActiveSources:   activeSources,
		ActiveAPITokens: activeAPITokens,
		PasskeyCount:    passkeyCount,
		IsOwner:         v.IsOwner,
		HealthAlarm:     alarmOn,
		HealthAlarmMsg:  alarmMsg,
		UpdateAvailable: uv.Ready,
	}
	wd := s.wsDiag(sess.WorkspaceID)
	v.IngestAccepted = wd.ingestAccepted.Load()
	v.IngestRejected = wd.ingestRejected.Load()
	v.IngestDeduped = wd.ingestDeduped.Load()
	v.IngestRateLimited = wd.ingestRateLimited.Load()
	v.StoragePressureRejected = wd.storagePressureRejected.Load()
	var bw boundedWriter
	if err := tmpl.ExecuteTemplate(&bw, "admin-sources", v); err != nil || bw.overflow {
		// Preserve the one-time minted token banner if list rendering ever overflows.
		if v.MintedToken != "" || v.MintedAPIToken != "" {
			v.Sources = nil
			v.SourceGroups = nil
			v.Tokens = nil
			v.APITokens = nil
			v.SourcesTruncated = totalSources > 0
			v.TokensTruncated = totalTokens > 0
			bw = boundedWriter{}
			if err2 := tmpl.ExecuteTemplate(&bw, "admin-sources", v); err2 == nil && !bw.overflow {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(status)
				_, _ = w.Write(bw.Bytes())
				return
			}
		}
		safeError(w, http.StatusInternalServerError, "internal", "Render failed", false)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(bw.Bytes())
}

func (s *Server) diagnosticsPayload(ctx context.Context, workspaceID string) (map[string]any, error) {
	sd, err := s.store.Diagnostics(ctx)
	if err != nil {
		return nil, err
	}
	wd := s.wsDiag(workspaceID)
	var alertStats alerts.Counters
	if s.alerts != nil {
		alertStats = s.alerts.WorkspaceStats(workspaceID)
	}
	return map[string]any{
		"workspace_id":              workspaceID,
		"ingest_accepted":           wd.ingestAccepted.Load(),
		"ingest_rejected":           wd.ingestRejected.Load(),
		"ingest_deduped":            wd.ingestDeduped.Load(),
		"ingest_rate_limited":       wd.ingestRateLimited.Load(),
		"storage_pressure_rejected": wd.storagePressureRejected.Load(),
		"auth_denied":               s.diag.authDenied.Load(),
		"alerts_sent":               alertStats.AlertsSent,
		"alerts_failed":             alertStats.AlertsFailed,
		"alerts_dropped":            alertStats.AlertsDropped,
		"store":                     sd,
	}, nil
}

func (s *Server) adminDiagnosticsGET(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireOperator(w, r)
	if !ok {
		return
	}
	payload, err := s.diagnosticsPayload(r.Context(), sess.WorkspaceID)
	if err != nil {
		safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) logoutPOST(w http.ResponseWriter, r *http.Request) {
	sess, err := s.readSession(r)
	if err != nil {
		// Allow "Start over" on staged passkey/TOTP login/enrollment screens.
		if stSess, err2 := s.readStagedOwnerSession(r, sqlite.SessionStagePasskeyLogin); err2 == nil {
			sess, err = stSess, nil
		} else if stSess, err3 := s.readStagedOwnerSession(r, sqlite.SessionStagePasskeyEnroll); err3 == nil {
			sess, err = stSess, nil
		} else if stSess, err4 := s.readStagedOwnerSession(r, sqlite.SessionStageTOTPLogin); err4 == nil {
			sess, err = stSess, nil
		} else if stSess, err5 := s.readStagedOwnerSession(r, sqlite.SessionStageTOTPEnroll); err5 == nil {
			sess, err = stSess, nil
		}
	}
	if err != nil {
		s.writeSessionErr(w, r, err)
		return
	}
	if r.Header.Get("Origin") != s.origin {
		s.diag.authDenied.Add(1)
		safeError(w, http.StatusForbidden, "forbidden", "Forbidden", false)
		return
	}
	if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		safeError(w, http.StatusUnsupportedMediaType, "unsupported_media", "Unsupported media type", false)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		safeError(w, http.StatusBadRequest, "invalid_query", "Invalid form", false)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf")), []byte(sess.CSRF)) != 1 {
		s.diag.authDenied.Add(1)
		safeError(w, http.StatusForbidden, "forbidden", "Forbidden", false)
		return
	}
	if err := s.store.RevokeSession(r.Context(), sess.WorkspaceID, sess.SessionHash); err != nil {
		w.Header().Set("Retry-After", "5")
		safeError(w, http.StatusServiceUnavailable, "busy", "Service busy", true)
		return
	}
	s.live.dropSession(sess.WorkspaceID, sess.SessionHash)
	s.clearSessionCookie(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func mintSourceToken() (plaintext, tokenID string, err error) {
	plaintext, err = randHexString(32)
	if err != nil {
		return "", "", err
	}
	suffix, err := randHexString(8)
	if err != nil {
		return "", "", err
	}
	return plaintext, "tok_" + suffix, nil
}
