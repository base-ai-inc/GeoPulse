package server

import (
	"net/http"
	"strings"

	"geopulse/internal/store"
)

// auditRows is how many entries the audit log shows.
const auditRows = 200

// auditLabels names the actions people filter by most; the rest show as-is.
var auditLabels = map[string]string{
	store.ActionLocationChanged: "VPN connections (moves and reconnects)",
	"login":                     "Sign-ins",
	"login_failed":              "Failed sign-ins",
}

type auditActionOption struct {
	Action, Label string
	Count         int64
}

// auditData fills the audit log, filtered by ?audit=<action>.
func (s *Server) auditData(r *http.Request, d *adminData) error {
	ctx := r.Context()
	acts, err := s.st.AuditActions(ctx)
	if err != nil {
		return err
	}
	want := strings.TrimSpace(r.URL.Query().Get("audit"))
	var all int64
	for _, a := range acts {
		all += a.Count
		label := auditLabels[a.Action]
		if label == "" {
			label = strings.ReplaceAll(a.Action, "_", " ")
		}
		d.AuditActions = append(d.AuditActions, auditActionOption{Action: a.Action, Label: label, Count: a.Count})
		if a.Action == want {
			d.AuditAction, d.AuditTotal = want, a.Count
		}
	}
	// VPN connections first: it's the filter this exists for.
	for i, o := range d.AuditActions {
		if o.Action == store.ActionLocationChanged && i > 0 {
			copy(d.AuditActions[1:i+1], d.AuditActions[:i])
			d.AuditActions[0] = o
		}
	}
	if d.AuditAction == "" {
		d.AuditTotal = all // unknown or empty filter: everything
	}
	if d.Audit, err = s.st.ListAudit(ctx, auditRows, d.AuditAction); err != nil {
		return err
	}
	d.AuditMore = d.AuditTotal > int64(len(d.Audit))
	return nil
}
