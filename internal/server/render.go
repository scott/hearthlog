package server

import (
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/getledge/ledge/internal/model"
	"github.com/getledge/ledge/internal/storage/sqlite"
)

//go:embed web/*
var embedFS embed.FS

var tmpl = template.Must(template.New("root").Funcs(template.FuncMap{
	"first": func(ss []string) string {
		if len(ss) == 0 {
			return ""
		}
		return ss[0]
	},
	"add": func(a, b int) int { return a + b },
	"formatUTC": func(s, layout string) string {
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return s
		}
		return t.UTC().Format(layout)
	},
	"srcLabel": func(sources []sourceInfo, id string) string {
		for _, s := range sources {
			if s.ID == id {
				return s.Service + " (" + s.Environment + ")"
			}
		}
		return id
	},
	"hasSource": func(selected []string, id string) bool {
		if len(selected) == 0 {
			return false
		}
		for _, s := range selected {
			if s == id {
				return true
			}
		}
		return false
	},
	"shortTrace": func(s string) string {
		if len(s) > 8 {
			return s[:8]
		}
		return s
	},
	"sevClass": func(n int) string {
		switch {
		case n >= 21:
			return "sev-fatal"
		case n >= 17:
			return "sev-error"
		case n >= 13:
			return "sev-warn"
		case n >= 9:
			return "sev-info"
		case n >= 5:
			return "sev-debug"
		default:
			return "sev-trace"
		}
	},
	"formatBytes": func(b int64) string {
		if b < 0 {
			b = 0
		}
		switch {
		case b >= 1<<30:
			return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30))
		case b >= 1<<20:
			return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20))
		case b >= 1<<10:
			return fmt.Sprintf("%.1f KiB", float64(b)/(1<<10))
		default:
			return fmt.Sprintf("%d B", b)
		}
	},
	"formatDurationSec": func(sec int64) string {
		if sec <= 0 {
			return "0s"
		}
		if sec < 60 {
			return fmt.Sprintf("%ds", sec)
		}
		if sec < 3600 {
			return fmt.Sprintf("%dm %ds", sec/60, sec%60)
		}
		if sec < 86400 {
			return fmt.Sprintf("%dh %dm", sec/3600, (sec%3600)/60)
		}
		return fmt.Sprintf("%dd %dh", sec/86400, (sec%86400)/3600)
	},
	"typeBadgeClass": func(t string) string {
		switch t {
		case "integer":
			return "tb-int"
		case "string":
			return "tb-str"
		case "boolean":
			return "tb-bool"
		case "real":
			return "tb-real"
		case "null":
			return "tb-null"
		default:
			return "tb-obj"
		}
	},
	"isRedactedVal": func(s string) bool {
		return strings.Contains(s, "[REDACTED]")
	},
}).ParseFS(embedFS, "web/*.html"))

type sourceInfo struct {
	ID          string
	Service     string
	Environment string
}

type savedInfo struct {
	Name   string
	Preset string
}

type view struct {
	ActiveNav         string
	AppVersion        string
	UpdateAvailable   bool
	CSRF              string
	Role              string
	WorkspaceID       string
	Subject           string
	IsOperator        bool
	IsOwner           bool
	Query             model.Query
	Rows              []model.Record
	NextCursor        string
	PageCursor        string
	Detail            *model.Record
	Attrs             []attrNode
	Surrounding       *sqlite.SurroundingResult
	Histogram         *histogramView
	CLICommand        string
	Status            string
	Code              string
	Generation        string
	Sequence          string
	Selection         string
	OriginID          string
	Sources           []sourceInfo
	SourcesOK         bool
	Saved             []savedInfo
	Preset            string
	QueryBar          string
	QueryBarHash      string
	TermFields        []string
	ExcludeTermFields []string
	PredFields        []predInput
	Window            string
	Focus             string
	NoEvents          bool
	SuppressResults   bool
	SyncFilters       bool
	Partial           bool
	LiveStatus        string
	LiveState         string
	LiveReceived      string
	LiveIngest        string
	LiveAsOf          string
	LiveEligible      bool
	LiveCaught        bool
	LiveIdle          bool
}

// beforeRender runs at the start of render when a test installs it.
var beforeRender atomic.Value

func (s *Server) renderInitialPage(w http.ResponseWriter, r *http.Request, v view) {
	if fn, ok := beforeRender.Load().(func()); ok && fn != nil {
		fn()
	}
	var bw boundedWriter
	err := tmpl.ExecuteTemplate(&bw, "page", v)
	if err != nil || bw.overflow {
		if bw.overflow && len(v.Rows) > 0 {
			v.Rows = nil
			v.NextCursor = ""
			v.Histogram = nil
			v.Status = copyTooBroad
			v.Code = "query_too_broad"
			bw = boundedWriter{}
			err = tmpl.ExecuteTemplate(&bw, "page", v)
		}
		if err != nil || bw.overflow {
			if bw.overflow {
				safeError(w, http.StatusUnprocessableEntity, "query_too_broad", "Result too large", false)
			} else {
				safeError(w, http.StatusInternalServerError, "internal", "Render failed", false)
			}
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Fragment-Kind", "page")
	w.Header().Set("X-Generation", v.Generation)
	w.Header().Set("X-Sequence", v.Sequence)
	w.Header().Set("X-Selection", v.Selection)
	w.Header().Set("X-Origin", v.OriginID)
	w.WriteHeader(http.StatusOK)
	w.Write(bw.Bytes())
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, kind string, v view, status int) {
	if fn, ok := beforeRender.Load().(func()); ok && fn != nil {
		fn()
	}
	name := "page"
	if r.Header.Get("HX-Request") == "true" {
		name = kind
	}

	var bw boundedWriter
	if err := tmpl.ExecuteTemplate(&bw, name, v); err != nil {
		if bw.overflow {
			safeError(w, http.StatusUnprocessableEntity, "query_too_broad", "Result too large", false)
		} else {
			safeError(w, http.StatusInternalServerError, "internal", "Render failed", false)
		}
		return
	}
	if bw.overflow {
		safeError(w, http.StatusUnprocessableEntity, "query_too_broad", "Result too large", false)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Fragment-Kind", name)
	w.Header().Set("X-Generation", v.Generation)
	w.Header().Set("X-Sequence", v.Sequence)
	w.Header().Set("X-Selection", v.Selection)
	w.Header().Set("X-Origin", v.OriginID)
	w.WriteHeader(status)
	w.Write(bw.Bytes())
}

func (s *Server) assets(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/assets/")
	if path == "" || strings.Contains(path, "..") {
		http.NotFound(w, r)
		return
	}

	mime := ""
	switch path {
	case "htmx.min.js", "app.js", "admin.js", "passkey.js", "theme.js":
		mime = "application/javascript"
	case "style.css":
		mime = "text/css"
	case "favicon.svg":
		mime = "image/svg+xml"
	case "favicon.ico":
		mime = "image/x-icon"
	case "HTMX-LICENSE.txt":
		mime = "text/plain"
	default:
		http.NotFound(w, r)
		return
	}

	s.serveWebAsset(w, r, path, mime)
}

func (s *Server) serveWebAsset(w http.ResponseWriter, r *http.Request, name, mime string) {
	data, err := embedFS.ReadFile("web/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", mime)
	w.Write(data)
}
