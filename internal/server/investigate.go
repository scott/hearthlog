package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/getledge/ledge/internal/model"
	"github.com/getledge/ledge/internal/storage/sqlite"
)

const (
	copyReady        = "Ready to investigate"
	copyTooBroad     = "Query too broad. Narrow the time window, then run Search."
	copyExpired      = "Results expired. Rerun query."
	copyTimeout      = "Query timed out. Narrow the time window, then run Search."
	copyRowExpired   = "Row expired. Rerun query. This row is past the retention window."
	copyNotFound     = "Event not found"
	copyInvalid      = "Query is invalid"
	copyUnsupported  = "Attribute path not supported"
	copyNoEvents     = "No events in this window"
	copyNoMatches    = "No matching events"
	copyResults      = "Results"
	copyDetail       = "Event details"
	copySaved        = "View saved"
	copyDeleted      = "View deleted"
	copySaveRelative = "Saved views keep a relative range. Choose 5m, 15m, 1h, 12h, or 24h."
	copyViewLimit    = "Too many saved views. Delete one, then save again."
	copyBusy         = "Service busy. Wait, then run Search again."
	copySearching    = "Searching..."
)

var relativePresets = map[string]time.Duration{
	"5m":  5 * time.Minute,
	"15m": 15 * time.Minute,
	"1h":  time.Hour,
	"12h": 12 * time.Hour,
	"24h": 24 * time.Hour,
}

const busyPage = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="strict-origin">
<title>Ledge</title>
<link rel="icon" type="image/svg+xml" href="/assets/favicon.svg">
<link rel="icon" href="/favicon.ico" sizes="32x32">
<link rel="stylesheet" href="/assets/style.css">
<script src="/assets/theme.js"></script>
</head>
<body>
<main id="investigation" tabindex="-1">
<p id="status" aria-live="polite" tabindex="-1" data-code="busy">Service busy. Wait, then run Search again.</p>
<p><a href="/investigate">Back to investigate</a></p>
</main>
</body>
</html>
`

func (s *Server) now() time.Time {
	return s.store.Now().UTC().Truncate(time.Microsecond)
}

func scopeFor(sess sqlite.Session) model.Scope {
	return model.Scope{WorkspaceID: sess.WorkspaceID}
}

func (s *Server) investigateGET(w http.ResponseWriter, r *http.Request) {
	sess, err := s.readSession(r)
	if err != nil {
		s.writeSessionErr(w, r, err)
		return
	}
	v := s.initialView(r, sess)
	s.renderInitialPage(w, r, v)
}

func (s *Server) searchPOST(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.form(w, r)
	if !ok {
		return
	}
	f, err := parseUI(r)
	if err != nil {
		s.fail(w, r, sess, f, http.StatusBadRequest, "invalid_query", copyInvalid)
		return
	}
	switch {
	case f.Intent == "clear":
		v := s.initialView(r, sess)
		s.renderInitialPage(w, r, v)
		return
	case f.Intent == "add_term":
		if len(f.Terms) < model.MaxTerms {
			f.Terms = append(f.Terms, "")
		}
		s.renderFiltersForm(w, r, sess, f, copyReady)
		return
	case strings.HasPrefix(f.Intent, "remove_term:"):
		if i, ok := intentIndex(f.Intent); ok {
			f.Terms = dropIndex(f.Terms, i)
		}
		f.Q = ""
		f.QHash = ""
		s.renderFiltersForm(w, r, sess, f, copyReady)
		return
	case f.Intent == "add_exclude_term":
		if len(f.ExcludeTerms) < model.MaxTerms {
			f.ExcludeTerms = append(f.ExcludeTerms, "")
		}
		s.renderFiltersForm(w, r, sess, f, copyReady)
		return
	case strings.HasPrefix(f.Intent, "remove_exclude_term:"):
		if i, ok := intentIndex(f.Intent); ok {
			f.ExcludeTerms = dropIndex(f.ExcludeTerms, i)
		}
		f.Q = ""
		f.QHash = ""
		s.renderFiltersForm(w, r, sess, f, copyReady)
		return
	case f.Intent == "add_pred":
		if len(f.Preds) < model.MaxPredicates {
			f.Preds = append(f.Preds, predInput{Op: "eq", Type: "string"})
		}
		s.renderFiltersForm(w, r, sess, f, copyReady)
		return
	case strings.HasPrefix(f.Intent, "remove_pred:"):
		if i, ok := intentIndex(f.Intent); ok {
			f.Preds = dropPred(f.Preds, i)
		}
		f.Q = ""
		f.QHash = ""
		s.renderFiltersForm(w, r, sess, f, copyReady)
		return
	case f.Intent == "delete_view":
		s.deleteView(w, r, sess, f)
		return
	case f.Intent == "save_view":
		s.saveView(w, r, sess, f)
		return
	case f.Intent == "open_view":
		s.openView(w, r, sess, f)
		return
	default:
		s.runSearch(w, r, sess, f)
	}
}

func (s *Server) detailPOST(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.form(w, r)
	if !ok {
		return
	}
	f, err := parseUI(r)
	if err != nil || f.ID == "" {
		s.fail(w, r, sess, f, http.StatusBadRequest, "invalid_query", copyInvalid)
		return
	}
	if f.Preset == "" && f.From == "" && f.To == "" && f.Cursor == "" {
		f.Preset = "15m"
	}
	q, err := s.queryFor(r, sess, f)
	if err != nil {
		s.writeQueryError(w, r, sess, f, err)
		return
	}
	rec, err := s.store.Detail(r.Context(), scopeFor(sess), f.ID)
	if err != nil {
		if errors.Is(err, sqlite.ErrRowExpired) {
			s.fail(w, r, sess, f, http.StatusNotFound, "row_expired", copyRowExpired)
			return
		}
		if errors.Is(err, sqlite.ErrNotFound) {
			s.fail(w, r, sess, f, http.StatusNotFound, "not_found", copyNotFound)
			return
		}
		if errors.Is(err, sqlite.ErrQueryTimeout) {
			s.fail(w, r, sess, f, http.StatusGatewayTimeout, "query_timeout", copyTimeout)
			return
		}
		safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
		return
	}
	v := s.viewFromQuery(r, sess, f, q)
	v.Detail = &rec
	v.Attrs = walkAttrs(rec.Attributes)
	v.PageCursor = f.Cursor
	v.Status = copyDetail
	v.Code = "detail"
	v.Focus = "detail"
	v.Selection = f.ID
	v.OriginID = f.ID
	v.SuppressResults = false
	s.render(w, r, "detail", v, http.StatusOK)
}

func (s *Server) runSearch(w http.ResponseWriter, r *http.Request, sess sqlite.Session, f uiForm) {
	q, err := s.queryFor(r, sess, f)
	if err != nil {
		s.writeQueryError(w, r, sess, f, err)
		return
	}
	var tailCur sqlite.LiveCursor
	var tailAsOf int64
	var hasTail bool
	if f.Cursor == "" && (f.Preset != "custom" || f.Origin != "") {
		tailAsOf = s.now().UTC().UnixMicro()
		if cur, _, terr := s.store.LiveTail(r.Context(), scopeFor(sess)); terr == nil {
			tailCur = cur
			hasTail = true
		}
	}
	page, err := s.store.ReadPage(r.Context(), scopeFor(sess), q)
	if err != nil {
		if errors.Is(err, sqlite.ErrCursorExpired) {
			// The cursor carried the filters. Put them back so Search can rerun.
			f.From = q.From
			f.To = q.To
			f.Sources = append([]string(nil), q.Sources...)
			f.Severity = strconv.Itoa(q.MinSeverity)
			f.Severities = intStrings(q.Severities)
			f.TraceID = q.TraceID
			f.Terms = append([]string(nil), q.Terms...)
			f.ExcludeTerms = append([]string(nil), q.ExcludeTerms...)
			f.Preds = inputsFromPreds(q.Predicates)
			f.Preset = "custom"
			f.Cursor = ""
			f.Q = ""
			f.QHash = ""
		}
		s.writeQueryError(w, r, sess, f, err)
		return
	}
	v := s.viewFromQuery(r, sess, f, q)
	v.Rows = page.Rows
	v.NextCursor = page.Next
	v.PageCursor = f.Cursor
	v.CLICommand = buildCLICommand(q)
	if hasTail {
		v.LiveReceived = strconv.FormatInt(tailCur.ReceivedAt, 10)
		v.LiveIngest = strconv.FormatInt(tailCur.IngestID, 10)
		v.LiveAsOf = strconv.FormatInt(tailAsOf, 10)
		v.LiveEligible = f.Preset != "custom"
	}
	if hist, herr := s.store.Histogram(r.Context(), scopeFor(sess), q, defaultHistogramCount); herr == nil {
		v.Histogram = buildHistogramView(hist)
	} else if errors.Is(herr, sqlite.ErrTooBroad) || errors.Is(herr, sqlite.ErrQueryTimeout) {
		v.Histogram = &histogramView{Omitted: true}
	}
	v.Status = copyResults
	v.Code = "results"
	if f.Intent != "auto_search" {
		v.Focus = "results"
	}
	v.OriginID = f.Origin
	v.SyncFilters = f.Intent == "filter" || f.QHash != queryBarHash(f.Q)
	if len(page.Rows) == 0 {
		has, herr := s.store.HasRetainedLogs(r.Context(), sess.WorkspaceID)
		if herr != nil {
			safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
			return
		}
		if !has {
			v.NoEvents = true
			v.Status = copyNoEvents
		} else {
			v.Status = copyNoMatches
		}
	}
	s.render(w, r, "results", v, http.StatusOK)
}

func (s *Server) queryFor(r *http.Request, sess sqlite.Session, f uiForm) (model.Query, error) {
	if f.cursorOnly() {
		return s.store.FiltersFromCursor(r.Context(), scopeFor(sess), f.Cursor)
	}
	return s.queryFromForm(f)
}

func (s *Server) queryFromForm(f uiForm) (model.Query, error) {
	from, to := f.From, f.To
	if d, ok := relativePresets[f.Preset]; ok && f.Cursor == "" {
		// A fresh relative search evaluates the window at this request.
		// Detail, back, and filter-on-value send preset=custom with the frozen window.
		now := s.now()
		from = now.Add(-d).Format(time.RFC3339Nano)
		to = now.Add(time.Second).Format(time.RFC3339Nano)
	} else if f.Preset != "" && f.Preset != "custom" {
		return model.Query{}, errForm
	}

	qEdited := f.QHash != queryBarHash(f.Q)
	if qEdited && f.QHash != "" {
		// User edited an already-synced query bar; treat it as authoritative
		// for filter clauses while preserving the active time range.
		base := model.Query{
			From:        from,
			To:          to,
			MinSeverity: 1,
			Limit:       200,
			Cursor:      f.Cursor,
		}
		var err error
		if strings.TrimSpace(f.Q) != "" {
			base, err = model.MergeQueryBar(base, f.Q)
			if err != nil {
				return model.Query{}, err
			}
		}
		if err := model.ValidateQuery(base); err != nil {
			return model.Query{}, err
		}
		return base, nil
	}

	sev := 1
	if f.Severity != "" {
		n, err := strconv.Atoi(f.Severity)
		if err != nil {
			return model.Query{}, errForm
		}
		sev = n
	}
	sevs, err := f.searchSeverities()
	if err != nil {
		return model.Query{}, err
	}
	preds, err := f.searchPreds()
	if err != nil {
		return model.Query{}, err
	}
	q := model.Query{
		Sources:      append([]string(nil), f.Sources...),
		From:         from,
		To:           to,
		MinSeverity:  sev,
		Severities:   sevs,
		TraceID:      f.TraceID,
		Terms:        f.searchTerms(),
		ExcludeTerms: f.searchExcludeTerms(),
		Predicates:   preds,
		Limit:        200,
		Cursor:       f.Cursor,
	}
	if qEdited && strings.TrimSpace(f.Q) != "" {
		q, err = model.MergeQueryBar(q, f.Q)
		if err != nil {
			return model.Query{}, err
		}
	}
	if err := model.ValidateQuery(q); err != nil {
		return model.Query{}, err
	}
	return q, nil
}

func (s *Server) writeQueryError(w http.ResponseWriter, r *http.Request, sess sqlite.Session, f uiForm, err error) {
	switch {
	case errors.Is(err, model.ErrUnsupportedPath):
		s.fail(w, r, sess, f, http.StatusBadRequest, "unsupported_path", copyUnsupported)
	case errors.Is(err, sqlite.ErrTooBroad):
		s.fail(w, r, sess, f, http.StatusUnprocessableEntity, "query_too_broad", copyTooBroad)
	case errors.Is(err, sqlite.ErrQueryTimeout):
		s.fail(w, r, sess, f, http.StatusGatewayTimeout, "query_timeout", copyTimeout)
	case errors.Is(err, sqlite.ErrCursorExpired):
		f.Cursor = ""
		s.fail(w, r, sess, f, http.StatusGone, "cursor_expired", copyExpired)
	case errors.Is(err, sqlite.ErrCursorScope):
		s.diag.authDenied.Add(1)
		safeError(w, http.StatusForbidden, "forbidden", "Forbidden", false)
	case errors.Is(err, sqlite.ErrCursorInvalid), errors.Is(err, model.ErrValidation), errors.Is(err, errForm):
		f.Cursor = ""
		s.fail(w, r, sess, f, http.StatusBadRequest, "invalid_query", copyInvalid)
	default:
		safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
	}
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, sess sqlite.Session, f uiForm, status int, code, msg string) {
	w.Header().Set("X-Notice", code)
	v := s.viewFromForm(r, sess, f)
	v.Status = msg
	v.Code = code
	v.Focus = "status"
	v.SuppressResults = true
	v.NextCursor = ""
	v.PageCursor = ""
	v.Query.Cursor = ""
	if r.Header.Get("HX-Request") == "true" {
		writeStatusFragment(w, v, status)
		return
	}
	s.render(w, r, "page", v, status)
}

func writeStatusFragment(w http.ResponseWriter, v view, status int) {
	w.Header().Set("X-Notice", v.Code)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = tmpl.ExecuteTemplate(w, "status", v)
}

func (s *Server) renderEditor(w http.ResponseWriter, r *http.Request, sess sqlite.Session, f uiForm, status string) {
	v := s.viewFromForm(r, sess, f)
	v.Status = status
	v.Focus = "source"
	v.SuppressResults = true
	s.render(w, r, "page", v, http.StatusOK)
}

func (s *Server) renderFiltersForm(w http.ResponseWriter, r *http.Request, sess sqlite.Session, f uiForm, status string) {
	v := s.viewFromForm(r, sess, f)
	v.Status = status
	v.Focus = "source"
	v.SuppressResults = true
	s.render(w, r, "filters-form", v, http.StatusOK)
}

func (s *Server) saveView(w http.ResponseWriter, r *http.Request, sess sqlite.Session, f uiForm) {
	if sess.Role != sqlite.RoleOperator {
		s.diag.authDenied.Add(1)
		safeError(w, http.StatusForbidden, "forbidden", "Forbidden", false)
		return
	}
	if _, ok := relativePresets[f.Preset]; !ok {
		s.renderEditor(w, r, sess, f, copySaveRelative)
		return
	}
	if !viewNameRe.MatchString(f.ViewName) {
		s.fail(w, r, sess, f, http.StatusBadRequest, "invalid_query", copyInvalid)
		return
	}
	q, err := s.queryFromForm(f)
	if err != nil {
		s.writeQueryError(w, r, sess, f, err)
		return
	}
	err = s.store.SaveView(r.Context(), sess.WorkspaceID, sqlite.SavedView{
		Name:         f.ViewName,
		Preset:       f.Preset,
		MinSeverity:  q.MinSeverity,
		Severities:   q.Severities,
		TraceID:      q.TraceID,
		Sources:      q.Sources,
		Terms:        q.Terms,
		ExcludeTerms: q.ExcludeTerms,
		Predicates:   q.Predicates,
	})
	if err != nil {
		if errors.Is(err, sqlite.ErrViewLimit) {
			s.renderEditor(w, r, sess, f, copyViewLimit)
			return
		}
		if errors.Is(err, sqlite.ErrBusy) {
			w.Header().Set("Retry-After", "5")
			safeError(w, http.StatusServiceUnavailable, "busy", "Service busy", true)
			return
		}
		safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
		return
	}
	s.renderEditor(w, r, sess, f, copySaved)
}

func (s *Server) deleteView(w http.ResponseWriter, r *http.Request, sess sqlite.Session, f uiForm) {
	if sess.Role != sqlite.RoleOperator {
		s.diag.authDenied.Add(1)
		safeError(w, http.StatusForbidden, "forbidden", "Forbidden", false)
		return
	}
	if !viewNameRe.MatchString(f.ViewName) {
		s.fail(w, r, sess, f, http.StatusBadRequest, "invalid_query", copyInvalid)
		return
	}
	if err := s.store.DeleteView(r.Context(), sess.WorkspaceID, f.ViewName); err != nil {
		if errors.Is(err, sqlite.ErrBusy) {
			w.Header().Set("Retry-After", "5")
			safeError(w, http.StatusServiceUnavailable, "busy", "Service busy", true)
			return
		}
		safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
		return
	}
	f.ViewName = ""
	s.renderEditor(w, r, sess, f, copyDeleted)
}

func (s *Server) openView(w http.ResponseWriter, r *http.Request, sess sqlite.Session, f uiForm) {
	if !viewNameRe.MatchString(f.ViewName) {
		s.fail(w, r, sess, f, http.StatusBadRequest, "invalid_query", copyInvalid)
		return
	}
	views, err := s.store.ListViews(r.Context(), sess.WorkspaceID)
	if err != nil {
		safeError(w, http.StatusServiceUnavailable, "storage_unavailable", "Storage unavailable", true)
		return
	}
	var found *sqlite.SavedView
	for i := range views {
		if views[i].Name == f.ViewName {
			found = &views[i]
			break
		}
	}
	if found == nil {
		s.fail(w, r, sess, f, http.StatusBadRequest, "invalid_query", copyInvalid)
		return
	}
	f.Preset = found.Preset
	f.Sources = append([]string(nil), found.Sources...)
	f.Terms = append([]string(nil), found.Terms...)
	f.ExcludeTerms = append([]string(nil), found.ExcludeTerms...)
	f.Preds = inputsFromPreds(found.Predicates)
	f.Severity = strconv.Itoa(found.MinSeverity)
	f.Severities = intStrings(found.Severities)
	f.TraceID = found.TraceID
	f.Cursor = ""
	f.From = ""
	f.To = ""
	f.Q = ""
	f.QHash = ""
	s.runSearch(w, r, sess, f)
}

func (s *Server) initialView(r *http.Request, sess sqlite.Session) view {
	v := s.blankView(r, sess)
	v.SuppressResults = false
	v.LiveEligible = true
	tailAsOf := s.now().UTC().UnixMicro()
	if cur, _, terr := s.store.LiveTail(r.Context(), scopeFor(sess)); terr == nil {
		v.LiveReceived = strconv.FormatInt(cur.ReceivedAt, 10)
		v.LiveIngest = strconv.FormatInt(cur.IngestID, 10)
		v.LiveAsOf = strconv.FormatInt(tailAsOf, 10)
	}
	if len(v.Sources) == 0 {
		v.NoEvents = true
		v.Status = "No sources yet"
		return v
	}
	page, err := s.store.ReadPage(r.Context(), scopeFor(sess), v.Query)
	if err != nil {
		switch {
		case errors.Is(err, sqlite.ErrTooBroad):
			v.Status = copyTooBroad
			v.Code = "query_too_broad"
		case errors.Is(err, sqlite.ErrQueryTimeout):
			v.Status = copyTimeout
			v.Code = "query_timeout"
		default:
			v.Status = copyReady
		}
		return v
	}
	v.Rows = page.Rows
	v.NextCursor = page.Next
	v.CLICommand = buildCLICommand(v.Query)
	if hist, herr := s.store.Histogram(r.Context(), scopeFor(sess), v.Query, defaultHistogramCount); herr == nil {
		v.Histogram = buildHistogramView(hist)
	} else if errors.Is(herr, sqlite.ErrTooBroad) || errors.Is(herr, sqlite.ErrQueryTimeout) {
		v.Histogram = &histogramView{Omitted: true}
	}
	v.Status = copyResults
	v.Code = "results"
	if len(page.Rows) == 0 {
		if has, herr := s.store.HasRetainedLogs(r.Context(), sess.WorkspaceID); herr == nil && !has {
			v.NoEvents = true
			v.Status = copyNoEvents
		} else {
			v.Status = copyNoMatches
		}
	}
	return v
}

func (s *Server) blankView(r *http.Request, sess sqlite.Session) view {
	now := s.now()
	var defaultSources []string
	if srcs, err := s.store.ListSources(r.Context(), sess.WorkspaceID); err == nil && len(srcs) > 0 {
		chosen := srcs[0].ID
		for _, src := range srcs {
			if src.ID == demoSource {
				chosen = src.ID
				break
			}
		}
		defaultSources = []string{chosen}
	}
	f := uiForm{
		Preset:       "15m",
		Severity:     "1",
		Sources:      defaultSources,
		Terms:        []string{""},
		ExcludeTerms: []string{""},
		Preds:        []predInput{{Op: "eq", Type: "string"}},
	}
	q := model.Query{
		Sources:     defaultSources,
		From:        now.Add(-15 * time.Minute).Format(time.RFC3339Nano),
		To:          now.Add(time.Second).Format(time.RFC3339Nano),
		MinSeverity: 1,
		Limit:       200,
	}
	v := s.viewFromQuery(r, sess, f, q)
	v.QueryBar = ""
	v.QueryBarHash = ""
	v.Status = copyReady
	v.Focus = "source"
	v.SuppressResults = true
	return v
}

func (s *Server) viewFromForm(r *http.Request, sess sqlite.Session, f uiForm) view {
	sev := 1
	if n, err := strconv.Atoi(f.Severity); err == nil {
		sev = n
	}
	sevs, _ := f.searchSeverities()
	preset := f.Preset
	if preset == "" {
		preset = "custom"
	}
	from, to := f.From, f.To
	if d, ok := relativePresets[preset]; ok && from == "" && to == "" {
		now := s.now()
		from = now.Add(-d).Format(time.RFC3339Nano)
		to = now.Add(time.Second).Format(time.RFC3339Nano)
	}
	preds, _ := f.searchPreds()
	q := model.Query{
		Sources:      append([]string(nil), f.Sources...),
		From:         from,
		To:           to,
		MinSeverity:  sev,
		Severities:   sevs,
		TraceID:      f.TraceID,
		Terms:        f.searchTerms(),
		ExcludeTerms: f.searchExcludeTerms(),
		Predicates:   preds,
		Limit:        200,
	}
	v := s.viewFromQuery(r, sess, f, q)
	v.TermFields = append([]string(nil), f.Terms...)
	v.ExcludeTermFields = append([]string(nil), f.ExcludeTerms...)
	v.PredFields = append([]predInput(nil), f.Preds...)
	if f.Q != "" {
		v.QueryBar = f.Q
		v.QueryBarHash = f.QHash
	}
	s.ensureSlots(&v)
	return v
}

func (s *Server) viewFromQuery(r *http.Request, sess sqlite.Session, f uiForm, q model.Query) view {
	preset := f.Preset
	if preset == "" {
		preset = "custom"
	}
	isOp := sess.Role == sqlite.RoleOperator
	v := view{
		ActiveNav:       "investigate",
		AppVersion:      s.appVersion(),
		UpdateAvailable: s.hasAvailableUpdate(r.Context(), isOp),
		CSRF:            sess.CSRF,
		Role:            sess.Role,
		WorkspaceID:     sess.WorkspaceID,
		Subject:         sess.Subject,
		IsOperator:      isOp,
		IsOwner:         sess.Issuer == "owner",
		Query:           q,
		Preset:          preset,
		Generation:      f.Generation,
		Sequence:        f.Sequence,
		Status:          copyReady,
	}
	if v.Generation == "" {
		v.Generation = "1"
	}
	if v.Sequence == "" {
		v.Sequence = "1"
	}
	if q.From != "" && q.To != "" {
		v.Window = formatUTC(q.From) + " to " + formatUTC(q.To) + " UTC"
	}
	v.TermFields = append([]string(nil), q.Terms...)
	v.ExcludeTermFields = append([]string(nil), q.ExcludeTerms...)
	v.PredFields = inputsFromPreds(q.Predicates)
	if len(q.Terms) > 0 || len(q.ExcludeTerms) > 0 || len(q.Predicates) > 0 || len(q.Severities) > 0 || q.MinSeverity > 1 || q.TraceID != "" || strings.TrimSpace(f.Q) != "" {
		v.QueryBar = model.FormatQueryBar(q)
		v.QueryBarHash = queryBarHash(v.QueryBar)
	}
	s.ensureSlots(&v)
	s.attachCatalog(r, sess.WorkspaceID, &v)
	return v
}

func (s *Server) ensureSlots(v *view) {
	if len(v.TermFields) == 0 {
		v.TermFields = []string{""}
	}
	if len(v.ExcludeTermFields) == 0 {
		v.ExcludeTermFields = []string{""}
	}
	if len(v.PredFields) == 0 {
		v.PredFields = []predInput{{Op: "eq", Type: "string"}}
	}
}

func intStrings(in []int) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, n := range in {
		out[i] = strconv.Itoa(n)
	}
	return out
}

func (s *Server) attachSources(r *http.Request, workspaceID string, v *view) {
	sources, err := s.store.ListSources(r.Context(), workspaceID)
	if err == nil {
		v.SourcesOK = true
		for _, src := range sources {
			v.Sources = append(v.Sources, sourceInfo{ID: src.ID, Service: src.Service, Environment: src.Environment})
		}
	}
}

func (s *Server) attachCatalog(r *http.Request, workspaceID string, v *view) {
	s.attachSources(r, workspaceID, v)
	views, err := s.store.ListViews(r.Context(), workspaceID)
	if err == nil {
		for _, sv := range views {
			v.Saved = append(v.Saved, savedInfo{Name: sv.Name, Preset: sv.Preset})
		}
	}
}

func formatUTC(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.UTC().Format("2006-01-02 15:04:05")
}

func intentIndex(intent string) (int, bool) {
	i := strings.LastIndex(intent, ":")
	if i < 0 || i+1 >= len(intent) {
		return 0, false
	}
	n, err := strconv.Atoi(intent[i+1:])
	if err != nil || n < 0 || n > 7 {
		return 0, false
	}
	return n, true
}

func dropIndex(in []string, i int) []string {
	if i < 0 || i >= len(in) {
		return in
	}
	out := append([]string(nil), in[:i]...)
	return append(out, in[i+1:]...)
}

func dropPred(in []predInput, i int) []predInput {
	if i < 0 || i >= len(in) {
		return in
	}
	out := append([]predInput(nil), in[:i]...)
	return append(out, in[i+1:]...)
}
