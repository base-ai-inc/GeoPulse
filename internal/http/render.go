package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"geopulse/internal/crypto"
	"geopulse/internal/store"
)

// PageData is passed to every full-page template.
type PageData struct {
	Title    string
	Active   string
	User     *store.Session
	CSRF     string
	Flash    string
	Error    string
	Version  string
	Location *locationView // top-bar location of the local agent (signed-in pages)
	Data     any
}

var pages = []string{
	"dashboard/index.html",
	"run/index.html",
	"targets/index.html",
	"targets/detail.html",
	"admin/index.html",
	"admin/login.html",
	"admin/vpn.html",
	"wall/index.html",
}

type renderer struct {
	pages    map[string]*template.Template
	partials *template.Template
}

func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

var funcs = template.FuncMap{
	"json": func(v any) (string, error) {
		b, err := json.Marshal(v)
		return string(b), err
	},
	"ts": func(v int64) string {
		if v == 0 {
			return "—"
		}
		return time.Unix(v, 0).Local().Format("2006-01-02 15:04")
	},
	"last4": crypto.Last4,
	// expiry describes a credential's expiry time (nil = never).
	"expiry": func(v *int64) string {
		if v == nil || *v <= 0 {
			return "never expires"
		}
		t := time.Unix(*v, 0)
		left := time.Until(t)
		switch {
		case left <= 0:
			return "expired " + t.Local().Format("2006-01-02 15:04")
		case left < 48*time.Hour:
			return "expires " + t.Local().Format("2006-01-02 15:04") + fmt.Sprintf(" (in %d h)", int(left.Hours()))
		}
		return "expires " + t.Local().Format("2006-01-02") + fmt.Sprintf(" (in %d days)", int(left.Hours()/24))
	},
	"expiresSoon": func(v *int64) bool { return v != nil && *v > 0 && time.Until(time.Unix(*v, 0)) < 7*24*time.Hour },
	"hasPrefix":   strings.HasPrefix,
	// dict builds a map for passing several values to a sub-template.
	"dict": func(kv ...any) (map[string]any, error) {
		if len(kv)%2 != 0 {
			return nil, fmt.Errorf("dict needs key/value pairs")
		}
		m := make(map[string]any, len(kv)/2)
		for i := 0; i < len(kv); i += 2 {
			k, ok := kv[i].(string)
			if !ok {
				return nil, fmt.Errorf("dict key %v is not a string", kv[i])
			}
			m[k] = kv[i+1]
		}
		return m, nil
	},
	"deref": func(v *int64) int64 {
		if v == nil {
			return 0
		}
		return *v
	},
	"hasItem": func(list, item string) bool {
		for _, x := range strings.Split(list, ",") {
			if strings.TrimSpace(x) == item {
				return true
			}
		}
		return false
	},
	// prettyJSON indents a stored details_json value for display.
	"prettyJSON": func(s string) string {
		var out bytes.Buffer
		if json.Indent(&out, []byte(s), "", "  ") != nil {
			return s
		}
		return out.String()
	},
	"yesno": func(b *bool) string {
		if b == nil {
			return "—"
		}
		if *b {
			return "yes"
		}
		return "no"
	},
	"bytes": func(n int64) string {
		switch {
		case n >= 1<<30:
			return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
		case n >= 1<<20:
			return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
		case n >= 1<<10:
			return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
		}
		return fmt.Sprintf("%d bytes", n)
	},
	"num": func(v any) string {
		switch n := v.(type) {
		case *int64:
			if n == nil {
				return "—"
			}
			return thousands(*n)
		case int64:
			return thousands(n)
		case int:
			return thousands(int64(n))
		}
		return "—"
	},
	"day": func(s string) string {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.Local().Format("2006-01-02 15:04")
		}
		if s == "" {
			return "—"
		}
		return s
	},
	"dash": func(s string) string {
		if s == "" {
			return "—"
		}
		return s
	},
	"statusLabel": func(s string) string {
		switch s {
		case "ok":
			return "OK"
		case "warn":
			return "Warning"
		case "fail":
			return "Failing"
		case "error":
			return "Check error"
		case "skipped":
			return "Skipped"
		case "":
			return "Not checked"
		}
		return s
	},
}

func newRenderer(fsys fs.FS) (*renderer, error) {
	r := &renderer{pages: map[string]*template.Template{}}
	for _, p := range pages {
		t, err := template.New("").Funcs(funcs).ParseFS(fsys,
			"templates/layout/*.html", "templates/partials/*.html", "templates/"+p)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", p, err)
		}
		r.pages[p] = t
	}
	pt, err := template.New("").Funcs(funcs).ParseFS(fsys, "templates/partials/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse partials: %w", err)
	}
	r.partials = pt
	return r, nil
}

// renderNamed renders a page that defines its own full document (no base layout).
func (r *renderer) renderNamed(w http.ResponseWriter, status int, page, name string, data PageData) error {
	t, ok := r.pages[page]
	if !ok {
		return fmt.Errorf("unknown page %q", page)
	}
	return execute(w, status, t, name, data)
}

func (r *renderer) render(w http.ResponseWriter, status int, page string, data PageData) error {
	t, ok := r.pages[page]
	if !ok {
		return fmt.Errorf("unknown page %q", page)
	}
	return execute(w, status, t, "base", data)
}

// partial renders one named template from templates/partials (HTMX fragments).
func (r *renderer) partial(w http.ResponseWriter, status int, name string, data any) error {
	return execute(w, status, r.partials, name, data)
}

func execute(w http.ResponseWriter, status int, t *template.Template, name string, data any) error {
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, err := buf.WriteTo(w)
	return err
}
