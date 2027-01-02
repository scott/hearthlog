package server

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/getledge/ledge/internal/storage/sqlite"
)

func TestAdminConsoleLeftRailRoutesAndRBAC(t *testing.T) {
	store := openTempStore(t)
	idp := newMockIDP(t)
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })
	store.SetAuthClock(func() time.Time { return now })
	idp.clock = store.AuthNow

	ts, origin := startOIDCServer(t, store, idp, 50, 100)
	ctx := context.Background()
	for _, m := range []sqlite.Membership{
		{Issuer: idp.srv.URL, Subject: "sub_op_admin", WorkspaceID: "ws_demo_a", Role: sqlite.RoleOperator, Active: true},
		{Issuer: idp.srv.URL, Subject: "sub_rd_admin", WorkspaceID: "ws_demo_a", Role: sqlite.RoleReader, Active: true},
	} {
		if err := store.UpsertMembership(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	opClient, _, st := oidcSignIn(t, ts, origin, idp, "sub_op_admin", "RS256")
	if st != http.StatusOK {
		t.Fatalf("op login: %d", st)
	}
	rdClient, _, st := oidcSignIn(t, ts, origin, idp, "sub_rd_admin", "RS256")
	if st != http.StatusOK {
		t.Fatalf("rd login: %d", st)
	}

	// /admin redirects operator to /admin/sources.
	noFollow := &http.Client{
		Transport: opClient.Transport,
		Jar:       opClient.Jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	redResp, err := noFollow.Get(origin + "/admin")
	if err != nil {
		t.Fatal(err)
	}
	redResp.Body.Close()
	if redResp.StatusCode != http.StatusSeeOther || redResp.Header.Get("Location") != "/admin/sources" {
		t.Fatalf("GET /admin: status=%d location=%q want 303 /admin/sources", redResp.StatusCode, redResp.Header.Get("Location"))
	}

	// All new Admin routes reject anon (401) and reader (403).
	adminPaths := []string{"/admin", "/admin/sources", "/admin/ingest", "/admin/tokens", "/admin/health", "/admin/theme", "/admin/updates", "/admin/updates/status"}
	for _, p := range adminPaths {
		rdResp, err := rdClient.Get(origin + p)
		if err != nil {
			t.Fatalf("reader GET %s: %v", p, err)
		}
		rdResp.Body.Close()
		if rdResp.StatusCode != http.StatusForbidden {
			t.Fatalf("reader GET %s: status=%d want 403", p, rdResp.StatusCode)
		}
		anonResp, err := ts.Client().Get(origin + p)
		if err != nil {
			t.Fatalf("anon GET %s: %v", p, err)
		}
		anonResp.Body.Close()
		if anonResp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anon GET %s: status=%d want 401", p, anonResp.StatusCode)
		}
	}

	// Operator visits each Admin section and gets strict CSP-safe HTML with left rail.
	inlineStyleRe := regexp.MustCompile(`\sstyle="`)
	inlineScriptRe := regexp.MustCompile(`<script(?:\s+[^>]*)?>[^<]+</script>`)
	sections := []struct {
		path      string
		wantTitle string
		wantBody  string
	}{
		{"/admin/sources", "Ledge - Admin · Sources", `href="/admin/sources" aria-current="page"`},
		{"/admin/ingest", "Ledge - Admin · Ingest Setup", `href="/admin/ingest" aria-current="page"`},
		{"/admin/tokens", "Ledge - Admin · API Tokens", `href="/admin/tokens" aria-current="page"`},
		{"/admin/health", "Ledge - Admin · SQLite Health", `href="/admin/health" aria-current="page"`},
		{"/admin/theme", "Ledge - Admin · Theme", `href="/admin/theme" aria-current="page"`},
		{"/admin/updates", "Ledge - Admin · Updates", `href="/admin/updates" aria-current="page"`},
	}
	for _, tc := range sections {
		resp, err := opClient.Get(origin + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status=%d want 200", tc.path, resp.StatusCode)
		}
		html := string(b)
		for _, want := range []string{
			tc.wantTitle,
			tc.wantBody,
			`class="admin-rail"`,
			`href="/admin/sources">Admin</a>`,
		} {
			if !strings.Contains(html, want) {
				t.Fatalf("GET %s missing %q", tc.path, want)
			}
		}
		// Non-owner OIDC operator must not see Passkeys link in rail.
		if strings.Contains(html, `href="/security"`) {
			t.Fatalf("GET %s must not expose /security rail link to non-owner OIDC operator", tc.path)
		}
		if inlineStyleRe.MatchString(html) {
			t.Fatalf("GET %s must not contain inline style attributes", tc.path)
		}
		if inlineScriptRe.MatchString(html) {
			t.Fatalf("GET %s must not contain inline scripts", tc.path)
		}
	}
}

func TestAdminSourcesCollapsedByDefaultAndNestedTokens(t *testing.T) {
	_, ts, readTok, _, _ := newTestApp(t)
	origin := "http://" + ts.Listener.Addr().String()
	client, csrf := login(t, ts, readTok)

	// Create two sources and rotate token with overlap on the first.
	for _, src := range []struct{ id, svc, env, lbl string }{
		{"src_demo_alpha", "demo-alpha", "staging", "primary-alpha"},
		{"src_demo_beta", "demo-beta", "staging", "primary-beta"},
	} {
		code, _, _ := postForm(t, client, origin, "/admin/sources", url.Values{
			"csrf":        {csrf},
			"action":      {"create_source"},
			"source_id":   {src.id},
			"service":     {src.svc},
			"environment": {src.env},
			"label":       {src.lbl},
		}, false)
		if code != http.StatusCreated {
			t.Fatalf("create %s: status=%d want 201", src.id, code)
		}
	}

	code, _, rotBody := postForm(t, client, origin, "/admin/sources", url.Values{
		"csrf":            {csrf},
		"action":          {"rotate_token"},
		"source_id":       {"src_demo_alpha"},
		"overlap_minutes": {"60"},
		"label":           {"rotated-alpha"},
	}, false)
	if code != http.StatusOK {
		t.Fatalf("rotate alpha: status=%d want 200", code)
	}
	if !strings.Contains(string(rotBody), `id="minted-token-value"`) {
		t.Fatalf("rotate response missing minted-token-value")
	}

	resp, err := client.Get(origin + "/admin/sources")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	html := string(b)

	// Sources must be rendered collapsed by default (no open attribute on .source-item).
	if strings.Contains(html, `<details class="source-item" open`) || strings.Contains(html, `data-source-status="active" open`) {
		t.Fatalf("sources must be collapsed by default")
	}
	for _, want := range []string{
		`<details class="source-item" data-source-status="active">`,
		`demo-alpha`,
		`src_demo_alpha`,
		`primary-alpha`,
		`rotated-alpha`,
		`rotating`,
		`draining`,
		`2 write tokens`,
		`demo-beta`,
		`src_demo_beta`,
		`1 write token`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("GET /admin/sources missing %q", want)
		}
	}
}

func TestAdminHealthAlarmSummary(t *testing.T) {
	if on, _ := healthAlarmSummary(nil); on {
		t.Fatal("nil diag should not report alarm")
	}
	if on, _ := healthAlarmSummary(&sqlite.StoreDiagnostics{}); on {
		t.Fatal("healthy diag should not report alarm")
	}
	on, msg := healthAlarmSummary(&sqlite.StoreDiagnostics{
		DiskGuardActive: true,
		RetentionAlarm:  true,
	})
	if !on || !strings.Contains(msg, "Disk Guard") || !strings.Contains(msg, "Retention") {
		t.Fatalf("unexpected alarm summary: on=%v msg=%q", on, msg)
	}
}

func TestAdminThemeSectionRendersModesAndCustomPresets(t *testing.T) {
	_, ts, readTok, _, _ := newTestApp(t)
	origin := "http://" + ts.Listener.Addr().String()
	client, _ := login(t, ts, readTok)

	resp, err := client.Get(origin + "/admin/theme")
	if err != nil {
		t.Fatalf("GET /admin/theme: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/theme: status=%d want 200", resp.StatusCode)
	}
	html := string(b)

	// Base appearance modes (dark / light / system) and custom IDE / agent tool presets.
	modes := []string{"dark", "light", "system"}
	customs := []string{
		"claude", "cursor", "tokyo-night", "catppuccin-mocha",
		"gruvbox-dark", "dracula", "nord",
		"github-light", "catppuccin-latte", "solarized-light",
	}
	for _, id := range append(modes, customs...) {
		want := `data-theme-select="` + id + `"`
		if !strings.Contains(html, want) {
			t.Fatalf("GET /admin/theme missing %q", want)
		}
	}
	for _, want := range []string{
		`data-theme-active-label`,
		`data-theme-system-label`,
		`IDE &amp; Agent Coding Themes`,
		`Live Log Palette Preview`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("GET /admin/theme missing %q", want)
		}
	}
	if strings.Contains(html, ` style="`) || strings.Contains(html, ` style='`) {
		t.Fatalf("GET /admin/theme must not contain inline style attributes")
	}

	// Verify style.css defines every custom theme selector and swatch class.
	cssBytes, err := embedFS.ReadFile("web/style.css")
	if err != nil {
		t.Fatalf("read style.css: %v", err)
	}
	css := string(cssBytes)
	for _, id := range customs {
		if !strings.Contains(css, `:root[data-theme="`+id+`"]{`) {
			t.Fatalf("style.css missing custom theme definition for %q", id)
		}
		if !strings.Contains(css, `.swatch-`+id+`{`) {
			t.Fatalf("style.css missing swatch definition for %q", id)
		}
	}
}
