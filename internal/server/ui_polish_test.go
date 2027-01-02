package server

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/getledge/ledge/internal/model"
	"github.com/getledge/ledge/internal/storage/sqlite"
)

func TestRoleAwareHeaderNavLogoutAndEmptyState(t *testing.T) {
	store := openTempStore(t)
	idp := newMockIDP(t)
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })
	store.SetAuthClock(func() time.Time { return now })
	idp.clock = store.AuthNow

	ts, origin := startOIDCServer(t, store, idp, 50, 100)
	ctx := context.Background()
	for _, m := range []sqlite.Membership{
		{Issuer: idp.srv.URL, Subject: "sub_op_nav", WorkspaceID: "ws_demo_a", Role: sqlite.RoleOperator, Active: true},
		{Issuer: idp.srv.URL, Subject: "sub_rd_nav", WorkspaceID: "ws_demo_a", Role: sqlite.RoleReader, Active: true},
		{Issuer: idp.srv.URL, Subject: "sub_op_empty", WorkspaceID: "ws_empty_nav", Role: sqlite.RoleOperator, Active: true},
		{Issuer: idp.srv.URL, Subject: "sub_rd_empty", WorkspaceID: "ws_empty_nav", Role: sqlite.RoleReader, Active: true},
	} {
		if err := store.UpsertMembership(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveView(ctx, "ws_demo_a", sqlite.SavedView{
		Name: "ops_view", Preset: "15m", MinSeverity: 9, Sources: []string{"src_demo_api"},
	}); err != nil {
		t.Fatal(err)
	}

	// Operator on /investigate: sees Admin link, workspace & role badges, logout form, Save & Delete view controls.
	opClient, opCSRF, st := oidcSignIn(t, ts, origin, idp, "sub_op_nav", "RS256")
	if st != http.StatusOK {
		t.Fatalf("op login: %d", st)
	}
	resp, err := opClient.Get(origin + "/investigate")
	if err != nil {
		t.Fatal(err)
	}
	opBodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	opHTML := string(opBodyBytes)
	for _, want := range []string{
		`href="/investigate">Ledge</a>`,
		`href="/investigate">Investigate</a>`,
		`href="/admin/sources">Admin</a>`,
		`class="badge nav-ws"`,
		`ws_demo_a`,
		`class="badge nav-role"`,
		`operator`,
		`action="/logout"`,
		`id="btn-logout"`,
		`id="btn-save-view"`,
		`value="delete_view"`,
	} {
		if !strings.Contains(opHTML, want) {
			t.Fatalf("operator /investigate missing %q", want)
		}
	}

	// Operator on /admin/sources: sees consistent top nav bar with logout form.
	adminResp, err := opClient.Get(origin + "/admin/sources")
	if err != nil {
		t.Fatal(err)
	}
	adminBodyBytes, _ := io.ReadAll(adminResp.Body)
	adminResp.Body.Close()
	adminHTML := string(adminBodyBytes)
	for _, want := range []string{
		`href="/investigate">Ledge</a>`,
		`href="/investigate">Investigate</a>`,
		`href="/admin/sources">Admin</a>`,
		`ws_demo_a`,
		`operator`,
		`action="/logout"`,
		`id="btn-logout"`,
	} {
		if !strings.Contains(adminHTML, want) {
			t.Fatalf("operator /admin/sources missing %q", want)
		}
	}

	// Reader on /investigate: sees Investigate, workspace & reader badge, logout form; does NOT see Sources link, Save view, or Delete view.
	rdClient, _, st := oidcSignIn(t, ts, origin, idp, "sub_rd_nav", "RS256")
	if st != http.StatusOK {
		t.Fatalf("rd login: %d", st)
	}
	rdResp, err := rdClient.Get(origin + "/investigate")
	if err != nil {
		t.Fatal(err)
	}
	rdBodyBytes, _ := io.ReadAll(rdResp.Body)
	rdResp.Body.Close()
	rdHTML := string(rdBodyBytes)
	for _, want := range []string{
		`href="/investigate">Ledge</a>`,
		`href="/investigate">Investigate</a>`,
		`ws_demo_a`,
		`reader`,
		`action="/logout"`,
		`id="btn-logout"`,
		`Open ops_view`,
	} {
		if !strings.Contains(rdHTML, want) {
			t.Fatalf("reader /investigate missing %q", want)
		}
	}
	for _, forbid := range []string{
		`href="/admin/sources"`,
		`id="btn-save-view"`,
		`value="delete_view"`,
	} {
		if strings.Contains(rdHTML, forbid) {
			t.Fatalf("reader /investigate must not render %q", forbid)
		}
	}

	// Submitting the rendered logout form revokes the session and redirects to /login.
	logoutForm := extractFormByButtonID(t, rdHTML, "btn-logout")
	code, hdr, _ := postForm(t, rdClient, origin, "/logout", logoutForm, false)
	if code != http.StatusSeeOther || hdr.Get("Location") != "/login" {
		t.Fatalf("logout: status=%d location=%q", code, hdr.Get("Location"))
	}
	afterLogout, err := rdClient.Get(origin + "/investigate")
	if err != nil {
		t.Fatal(err)
	}
	afterLogout.Body.Close()
	if afterLogout.StatusCode != http.StatusUnauthorized {
		t.Fatalf("after logout GET /investigate = %d want 401", afterLogout.StatusCode)
	}

	// Empty-state workspace CTA: operator gets direct /admin/sources link; reader does not.
	opEmpty, _, st := oidcSignIn(t, ts, origin, idp, "sub_op_empty", "RS256")
	if st != http.StatusOK {
		t.Fatalf("op empty login: %d", st)
	}
	rEmptyOp, err := opEmpty.Get(origin + "/investigate")
	if err != nil {
		t.Fatal(err)
	}
	bEmptyOp, _ := io.ReadAll(rEmptyOp.Body)
	rEmptyOp.Body.Close()
	if !strings.Contains(string(bEmptyOp), "No sources yet") || !strings.Contains(string(bEmptyOp), `<a href="/admin/sources">Register source</a>`) {
		t.Fatalf("operator empty workspace missing /admin/sources CTA:\n%s", bEmptyOp)
	}

	rdEmpty, _, st := oidcSignIn(t, ts, origin, idp, "sub_rd_empty", "RS256")
	if st != http.StatusOK {
		t.Fatalf("rd empty login: %d", st)
	}
	rEmptyRd, err := rdEmpty.Get(origin + "/investigate")
	if err != nil {
		t.Fatal(err)
	}
	bEmptyRd, _ := io.ReadAll(rEmptyRd.Body)
	rEmptyRd.Body.Close()
	if !strings.Contains(string(bEmptyRd), "No sources yet") || strings.Contains(string(bEmptyRd), `href="/admin/sources"`) {
		t.Fatalf("reader empty workspace CTA unexpected:\n%s", bEmptyRd)
	}
	_ = opCSRF
}

func TestLiveRowOpenDetailsPOST(t *testing.T) {
	store, ts, readTok, _, _ := newTestApp(t)
	origin := "http://" + ts.Listener.Addr().String()
	now := time.Date(2026, 8, 2, 12, 0, 30, 0, time.UTC)
	store.SetClock(func() time.Time { return now })
	scope := model.Scope{WorkspaceID: "ws_demo_a", SourceID: "src_demo_api"}

	if _, err := store.Commit(context.Background(), scope, oneEvent(t, 91, now.Add(-5*time.Second), "synthetic live detail target", `{"region":"us_east"}`)); err != nil {
		t.Fatal(err)
	}

	client, csrf := login(t, ts, readTok)
	code, _, body := postForm(t, client, origin, "/investigate/live", liveVals(csrf, "livedetail01", "poll", "0", "0"), true)
	if code != http.StatusOK {
		t.Fatalf("live poll %d %s", code, body)
	}
	html := string(body)
	for _, want := range []string{
		`action="/investigate/detail"`,
		`hx-post="/investigate/detail"`,
		`hx-target="#detail-region"`,
		`id="live-event-1-open"`,
		`>Open details</button>`,
		`name="csrf" value="` + csrf + `"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("live-batch missing %q in:\n%s", want, html)
		}
	}

	// Submit extracted live-row detail form in both htmx and no-JS modes.
	formVals := extractFormByButtonID(t, html, "live-event-1-open")
	for _, hx := range []bool{true, false} {
		dCode, hdr, dBody := postForm(t, client, origin, "/investigate/detail", formVals, hx)
		if dCode != http.StatusOK {
			t.Fatalf("live detail hx=%v status=%d body=%s", hx, dCode, dBody)
		}
		if hx && hdr.Get("X-Fragment-Kind") != "detail" {
			t.Fatalf("hx fragment kind = %q want detail", hdr.Get("X-Fragment-Kind"))
		}
		if !strings.Contains(string(dBody), "Event details") || !strings.Contains(string(dBody), "synthetic live detail target") || !strings.Contains(string(dBody), "us_east") {
			t.Fatalf("live detail hx=%v missing event content:\n%s", hx, dBody)
		}
	}

	// Minimal POST with only csrf and id also resolves detail cleanly.
	minimal := url.Values{"csrf": {csrf}, "id": {"1"}}
	mCode, _, mBody := postForm(t, client, origin, "/investigate/detail", minimal, true)
	if mCode != http.StatusOK || !strings.Contains(string(mBody), "synthetic live detail target") {
		t.Fatalf("minimal detail post: status=%d body=%s", mCode, mBody)
	}
}

func TestOOBFiltersSyncOnDetailFilterAndTrace(t *testing.T) {
	store, ts, readTok, _, _ := newTestApp(t)
	origin := "http://" + ts.Listener.Addr().String()
	now := time.Date(2026, 8, 2, 12, 0, 30, 0, time.UTC)
	store.SetClock(func() time.Time { return now })
	scope := model.Scope{WorkspaceID: "ws_demo_a", SourceID: "src_demo_api"}

	if _, err := store.CommitNative(context.Background(), scope, oneEventWithTrace(t, 501, now.Add(-time.Minute), 17, "ERROR", "synthetic oob target", httpTraceA, httpSpanA1), 256); err != nil {
		t.Fatal(err)
	}

	client, csrf := login(t, ts, readTok)
	baseQ := model.Query{
		Sources:     []string{"src_demo_api"},
		From:        now.Add(-15 * time.Minute).Format(time.RFC3339Nano),
		To:          now.Add(time.Second).Format(time.RFC3339Nano),
		MinSeverity: 1,
		Limit:       200,
	}
	dvals := resultForm(csrf, baseQ)
	dvals.Set("id", "1")
	code, _, detBody := postForm(t, client, origin, "/investigate/detail", dvals, true)
	if code != http.StatusOK {
		t.Fatalf("detail %d %s", code, detBody)
	}
	detHTML := string(detBody)

	// 1. Filter-on-Value (attribute "step" = "demo") returns OOB #filters reflecting the applied predicate.
	fvForm := extractFormByButtonID(t, detHTML, "btn-filter")
	code, hdr, fvBody := postForm(t, client, origin, "/investigate/search", fvForm, true)
	if code != http.StatusOK || hdr.Get("X-Fragment-Kind") != "results" {
		t.Fatalf("filter-on-value: status=%d kind=%q body=%s", code, hdr.Get("X-Fragment-Kind"), fvBody)
	}
	fvText := string(fvBody)
	for _, want := range []string{
		`<form id="filters" hx-swap-oob="outerHTML"`,
		`Predicates: 1 active`,
		`id="pred-1" name="path" value="step"`,
		`<option value="eq" selected>eq</option>`,
		`<option value="string" selected>string</option>`,
		`name="pval" value="demo"`,
	} {
		if !strings.Contains(fvText, want) {
			t.Fatalf("filter-on-value OOB #filters missing %q in:\n%s", want, fvText)
		}
	}

	// 2. Filter-by-Trace returns OOB #filters reflecting trace_id.
	ftForm := extractFormByButtonID(t, detHTML, "btn-filter-trace")
	code, hdr, ftBody := postForm(t, client, origin, "/investigate/search", ftForm, true)
	if code != http.StatusOK || hdr.Get("X-Fragment-Kind") != "results" {
		t.Fatalf("filter-by-trace: status=%d kind=%q body=%s", code, hdr.Get("X-Fragment-Kind"), ftBody)
	}
	ftText := string(ftBody)
	for _, want := range []string{
		`<form id="filters" hx-swap-oob="outerHTML"`,
		`id="f-trace-id" name="trace_id" value="` + httpTraceA + `"`,
		`synthetic oob target`,
	} {
		if !strings.Contains(ftText, want) {
			t.Fatalf("filter-by-trace OOB #filters missing %q in:\n%s", want, ftText)
		}
	}
}

func TestSearchAndLiveNeqAndExistsPredicatesHTTP(t *testing.T) {
	store, ts, readTok, _, _ := newTestApp(t)
	origin := "http://" + ts.Listener.Addr().String()
	now := time.Date(2026, 8, 2, 12, 0, 30, 0, time.UTC)
	store.SetClock(func() time.Time { return now })
	scope := model.Scope{WorkspaceID: "ws_demo_a", SourceID: "src_demo_api"}

	if _, err := store.Commit(context.Background(), scope, oneEvent(t, 601, now.Add(-30*time.Second), "ev_prod", `{"env":"prod","attempt":1,"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Commit(context.Background(), scope, oneEvent(t, 602, now.Add(-20*time.Second), "ev_stage", `{"env":"staging","attempt":2,"ok":false,"extra":null}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Commit(context.Background(), scope, oneEvent(t, 603, now.Add(-10*time.Second), "ev_bare", `{"other":"v"}`)); err != nil {
		t.Fatal(err)
	}

	client, csrf := login(t, ts, readTok)

	// 1. neq string via /investigate/search
	vals := url.Values{
		"csrf":       {csrf},
		"source":     {"src_demo_api"},
		"from":       {now.Add(-time.Minute).Format(time.RFC3339Nano)},
		"to":         {now.Add(time.Minute).Format(time.RFC3339Nano)},
		"severity":   {"1"},
		"path":       {"env"},
		"op":         {"neq"},
		"ptype":      {"string"},
		"pval":       {"prod"},
		"generation": {"2"},
		"sequence":   {"2"},
	}
	code, _, body := postForm(t, client, origin, "/investigate/search", vals, false)
	if code != http.StatusOK {
		t.Fatalf("search neq %d %s", code, body)
	}
	sText := string(body)
	if !strings.Contains(sText, "ev_stage") || strings.Contains(sText, "ev_prod") || strings.Contains(sText, "ev_bare") {
		t.Fatalf("search neq unexpected rows:\n%s", sText)
	}
	if !strings.Contains(sText, `<option value="neq" selected>neq</option>`) {
		t.Fatalf("search neq did not preserve selected op in #filters")
	}

	// 2. exists via /investigate/search (including JSON null value)
	exVals := url.Values{
		"csrf":       {csrf},
		"source":     {"src_demo_api"},
		"from":       {now.Add(-time.Minute).Format(time.RFC3339Nano)},
		"to":         {now.Add(time.Minute).Format(time.RFC3339Nano)},
		"severity":   {"1"},
		"path":       {"extra"},
		"op":         {"exists"},
		"ptype":      {"string"},
		"pval":       {""},
		"generation": {"3"},
		"sequence":   {"3"},
	}
	code, _, exBody := postForm(t, client, origin, "/investigate/search", exVals, false)
	if code != http.StatusOK {
		t.Fatalf("search exists %d %s", code, exBody)
	}
	exText := string(exBody)
	if !strings.Contains(exText, "ev_stage") || strings.Contains(exText, "ev_prod") || strings.Contains(exText, "ev_bare") {
		t.Fatalf("search exists unexpected rows:\n%s", exText)
	}
	if !strings.Contains(exText, `<option value="exists" selected>exists</option>`) {
		t.Fatalf("search exists did not preserve selected op in #filters")
	}

	// 3. neq with null rejected (400)
	badNeq := url.Values{
		"csrf":       {csrf},
		"source":     {"src_demo_api"},
		"from":       {now.Add(-time.Minute).Format(time.RFC3339Nano)},
		"to":         {now.Add(time.Minute).Format(time.RFC3339Nano)},
		"severity":   {"1"},
		"path":       {"extra"},
		"op":         {"neq"},
		"ptype":      {"null"},
		"pval":       {""},
		"generation": {"4"},
		"sequence":   {"4"},
	}
	code, hdr, _ := postForm(t, client, origin, "/investigate/search", badNeq, true)
	if code != http.StatusBadRequest || hdr.Get("X-Notice") != "invalid_query" {
		t.Fatalf("neq null: status=%d notice=%q", code, hdr.Get("X-Notice"))
	}

	// 4. Live poll with neq and exists matches identically.
	lNeq := liveVals(csrf, "liveneq001", "poll", "0", "0")
	lNeq.Set("path", "env")
	lNeq.Set("op", "neq")
	lNeq.Set("ptype", "string")
	lNeq.Set("pval", "prod")
	code, _, lBody := postForm(t, client, origin, "/investigate/live", lNeq, true)
	if code != http.StatusOK || !strings.Contains(string(lBody), "ev_stage") || strings.Contains(string(lBody), "ev_prod") || strings.Contains(string(lBody), "ev_bare") {
		t.Fatalf("live neq: status=%d body=%s", code, lBody)
	}

	lEx := liveVals(csrf, "liveex0001", "poll", "0", "0")
	lEx.Set("path", "extra")
	lEx.Set("op", "exists")
	lEx.Set("ptype", "string")
	lEx.Set("pval", "")
	code, _, lExBody := postForm(t, client, origin, "/investigate/live", lEx, true)
	if code != http.StatusOK || !strings.Contains(string(lExBody), "ev_stage") || strings.Contains(string(lExBody), "ev_prod") || strings.Contains(string(lExBody), "ev_bare") {
		t.Fatalf("live exists: status=%d body=%s", code, lExBody)
	}
}

func TestFaviconAssetsAndLinks(t *testing.T) {
	_, ts, readTok, _, _ := newTestApp(t)
	origin := "http://" + ts.Listener.Addr().String()

	// Unauthenticated public asset checks.
	for _, tc := range []struct {
		path     string
		wantMIME string
		wantHas  string
	}{
		{"/assets/favicon.svg", "image/svg+xml", "<svg "},
		{"/favicon.svg", "image/svg+xml", "<svg "},
		{"/assets/favicon.ico", "image/x-icon", "\x00\x00\x01\x00"},
		{"/favicon.ico", "image/x-icon", "\x00\x00\x01\x00"},
	} {
		resp, err := ts.Client().Get(origin + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status=%d want 200", tc.path, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); ct != tc.wantMIME {
			t.Fatalf("GET %s: Content-Type=%q want %q", tc.path, ct, tc.wantMIME)
		}
		if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "img-src 'self'") {
			t.Fatalf("GET %s: missing strict CSP", tc.path)
		}
		if !strings.Contains(string(body), tc.wantHas) {
			t.Fatalf("GET %s: unexpected body prefix %x", tc.path, body[:min(len(body), 16)])
		}
	}

	// HTML pages include favicon links.
	client, _ := login(t, ts, readTok)
	for _, tc := range []struct {
		c    *http.Client
		path string
	}{
		{ts.Client(), "/login"},
		{client, "/investigate"},
		{client, "/errors"},
		{client, "/admin/sources"},
		{client, "/admin/ingest"},
		{client, "/admin/tokens"},
		{client, "/admin/health"},
	} {
		resp, err := tc.c.Get(origin + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status=%d want 200", tc.path, resp.StatusCode)
		}
		html := string(body)
		for _, want := range []string{
			`<link rel="icon" type="image/svg+xml" href="/assets/favicon.svg">`,
			`<link rel="icon" href="/favicon.ico" sizes="32x32">`,
		} {
			if !strings.Contains(html, want) {
				t.Fatalf("GET %s missing favicon link %q", tc.path, want)
			}
		}
	}
}

func TestInvestigate12hPresetAndTimePickerControls(t *testing.T) {
	store, ts, readTok, _, _ := newTestApp(t)
	origin := "http://" + ts.Listener.Addr().String()
	now := time.Date(2026, 8, 2, 18, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })
	scope := model.Scope{WorkspaceID: "ws_demo_a", SourceID: "src_demo_api"}

	if _, err := store.Commit(context.Background(), scope, oneEvent(t, 701, now.Add(-6*time.Hour), "inside_12h_window", `{}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Commit(context.Background(), scope, oneEvent(t, 702, now.Add(-13*time.Hour), "outside_12h_window", `{}`)); err != nil {
		t.Fatal(err)
	}

	client, csrf := login(t, ts, readTok)

	// 1. GET /investigate renders 12h option and CSP-safe calendar/time picker triggers for From and To.
	resp, err := client.Get(origin + "/investigate")
	if err != nil {
		t.Fatal(err)
	}
	pageBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /investigate = %d want 200", resp.StatusCode)
	}
	pageHTML := string(pageBytes)
	for _, want := range []string{
		`<option value="12h">12h</option>`,
		`id="f-from" class="mono-input" name="from"`,
		`id="btn-pick-from"`,
		`data-time-picker="f-from"`,
		`id="f-to" class="mono-input" name="to"`,
		`id="btn-pick-to"`,
		`data-time-picker="f-to"`,
	} {
		if !strings.Contains(pageHTML, want) {
			t.Fatalf("GET /investigate missing %q", want)
		}
	}
	for _, forbid := range []string{` style="`, ` style='`, `onclick=`} {
		if strings.Contains(pageHTML, forbid) {
			t.Fatalf("GET /investigate contains forbidden CSP attribute %q", forbid)
		}
	}

	// 2. POST /investigate/search with preset=12h evaluates a 12-hour window and preserves selection.
	vals := url.Values{
		"csrf":       {csrf},
		"preset":     {"12h"},
		"source":     {"src_demo_api"},
		"severity":   {"1"},
		"generation": {"2"},
		"sequence":   {"2"},
	}
	code, _, body := postForm(t, client, origin, "/investigate/search", vals, false)
	if code != http.StatusOK {
		t.Fatalf("search 12h: status=%d body=%s", code, body)
	}
	sHTML := string(body)
	if !strings.Contains(sHTML, "inside_12h_window") || strings.Contains(sHTML, "outside_12h_window") {
		t.Fatalf("search 12h unexpected rows:\n%s", sHTML)
	}
	if !strings.Contains(sHTML, `<option value="12h" selected>12h</option>`) {
		t.Fatalf("search 12h did not preserve selected 12h preset")
	}

	// 3. Saving and opening a saved view with preset=12h succeeds.
	saveVals := url.Values{
		"csrf":       {csrf},
		"preset":     {"12h"},
		"source":     {"src_demo_api"},
		"severity":   {"1"},
		"view":       {"half_day"},
		"intent":     {"save_view"},
		"generation": {"3"},
		"sequence":   {"3"},
	}
	code, _, saveBody := postForm(t, client, origin, "/investigate/search", saveVals, false)
	if code != http.StatusOK || !strings.Contains(string(saveBody), "View saved") {
		t.Fatalf("save 12h view: status=%d body=%s", code, saveBody)
	}
	openVals := url.Values{
		"csrf":       {csrf},
		"view":       {"half_day"},
		"intent":     {"open_view"},
		"generation": {"4"},
		"sequence":   {"4"},
	}
	code, _, openBody := postForm(t, client, origin, "/investigate/search", openVals, false)
	if code != http.StatusOK || !strings.Contains(string(openBody), "inside_12h_window") || strings.Contains(string(openBody), "outside_12h_window") {
		t.Fatalf("open 12h view: status=%d body=%s", code, openBody)
	}
}

func TestThemeAssetToggleAndLightCSS(t *testing.T) {
	_, ts, readTok, _, _ := newTestApp(t)
	origin := "http://" + ts.Listener.Addr().String()

	// 1. /assets/theme.js is served publicly with application/javascript and strict CSP.
	jsResp, err := ts.Client().Get(origin + "/assets/theme.js")
	if err != nil {
		t.Fatalf("GET /assets/theme.js: %v", err)
	}
	jsBody, _ := io.ReadAll(jsResp.Body)
	jsResp.Body.Close()
	if jsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /assets/theme.js: status=%d want 200", jsResp.StatusCode)
	}
	if ct := jsResp.Header.Get("Content-Type"); ct != "application/javascript" {
		t.Fatalf("GET /assets/theme.js: Content-Type=%q want application/javascript", ct)
	}
	if !strings.Contains(jsResp.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("GET /assets/theme.js: missing strict CSP")
	}
	for _, want := range []string{"ledge_theme", "data-theme", "data-theme-toggle"} {
		if !strings.Contains(string(jsBody), want) {
			t.Fatalf("theme.js missing %q", want)
		}
	}

	// 2. style.css defines light theme tokens and toggle styling cleanly.
	cssResp, err := ts.Client().Get(origin + "/assets/style.css")
	if err != nil {
		t.Fatalf("GET /assets/style.css: %v", err)
	}
	cssBytes, _ := io.ReadAll(cssResp.Body)
	cssResp.Body.Close()
	css := string(cssBytes)
	for _, want := range []string{
		`:root[data-theme="light"]{`,
		`color-scheme:light;`,
		`.theme-toggle{`,
		`:root[data-theme="light"] #btn-search-gap{color:var(--accent)}`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("style.css missing %q", want)
		}
	}

	// 3. Every UI page wires /assets/theme.js and the accessible toggle button without inline script/style.
	client, _ := login(t, ts, readTok)
	for _, tc := range []struct {
		c    *http.Client
		path string
	}{
		{ts.Client(), "/login"},
		{client, "/investigate"},
		{client, "/errors"},
		{client, "/alerts"},
		{client, "/admin/sources"},
		{client, "/admin/ingest"},
		{client, "/admin/tokens"},
		{client, "/admin/health"},
		{client, "/admin/theme"},
		{client, "/admin/updates"},
	} {
		resp, err := tc.c.Get(origin + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status=%d want 200", tc.path, resp.StatusCode)
		}
		html := string(body)
		for _, want := range []string{
			`<script src="/assets/theme.js"></script>`,
			`id="btn-theme-toggle"`,
			`data-theme-toggle`,
			`aria-pressed="false"`,
		} {
			if !strings.Contains(html, want) {
				t.Fatalf("GET %s missing %q", tc.path, want)
			}
		}
		for _, forbid := range []string{` style="`, ` style='`, `onclick=`, `<script>`} {
			if strings.Contains(html, forbid) {
				t.Fatalf("GET %s contains forbidden CSP pattern %q", tc.path, forbid)
			}
		}
	}
}
