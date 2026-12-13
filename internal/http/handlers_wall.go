package server

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"geopulse/internal/auth"
	"geopulse/internal/checks"
	"geopulse/internal/wall"
)

// wallCSP is the normal policy plus https iframes, for the wall page only.
var wallCSP = strings.Replace(csp, "default-src 'self'; ", "default-src 'self'; frame-src https:; ", 1)

type wallPanelView struct {
	wall.Panel
	Num int
	Src string // with the host filled in
}

type wallView struct {
	Cols, Rows int
	Panels     []wallPanelView
	Configured int
}

// wallPage is the full-screen multi-view.
func (s *Server) wallPage(w http.ResponseWriter, r *http.Request) {
	c, err := wall.Load(r.Context(), s.st, s.box)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v := wallView{Cols: c.Cols, Rows: c.Rows}
	for i, p := range c.Panels {
		pv := wallPanelView{Panel: p, Num: i + 1}
		if p.Src != "" {
			pv.Src = p.SrcFor(r.Host)
			v.Configured++
		}
		v.Panels = append(v.Panels, pv)
	}
	w.Header().Set("Content-Security-Policy", wallCSP)
	if err := s.views.renderNamed(w, http.StatusOK, "wall/index.html", "wall", s.page(r, "Wall", "wall", v)); err != nil {
		s.log.Error("render wall", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

// adminSaveWall stores the grid size and the panel links.
func (s *Server) adminSaveWall(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cols, _ := strconv.Atoi(r.PostFormValue("cols"))
	rows, _ := strconv.Atoi(r.PostFormValue("rows"))
	if cols < 1 || cols > wall.MaxCols || rows < 1 || rows > wall.MaxRows {
		s.renderAdmin(w, r, http.StatusBadRequest, fmt.Sprintf("Columns and rows must each be 1–%d.", wall.MaxCols))
		return
	}
	titles, urls, loops := r.PostForm["title"], r.PostForm["url"], r.PostForm["loop"]
	c := wall.Config{Cols: cols, Rows: rows}
	n := c.Count()
	var problems []string
	for i := 0; i < n; i++ {
		var title, link string
		if i < len(titles) {
			title = titles[i]
		}
		if i < len(urls) {
			link = urls[i]
		}
		p, err := wall.ToPanel(title, link)
		if err == nil && p.Kind == wall.KindYouTubeHandle {
			err = s.resolveHandle(r, &p)
		}
		p.Loop = i < len(loops) && loops[i] == "1" && p.CanLoop()
		if err != nil {
			problems = append(problems, fmt.Sprintf("Panel %d: %s.", i+1, strings.TrimPrefix(err.Error(), wall.ErrUnsupported.Error()+": ")))
		}
		c.Panels = append(c.Panels, p)
	}
	if len(problems) > 0 {
		// Show the form again with what was typed, nothing saved.
		s.renderAdminWith(w, r, http.StatusBadRequest, "Wall not saved. "+strings.Join(problems, " "), func(d *adminData) { d.Wall = c })
		return
	}
	if err := wall.Save(ctx, s.st, s.box, c); err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(ctx, auth.FromContext(ctx).UserID, "wall_saved", map[string]any{"cols": cols, "rows": rows})
	http.Redirect(w, r, "/admin?ok=wall_saved#wall", http.StatusSeeOther)
}

// resolveHandle turns a YouTube @handle into the channel's live-stream embed.
func (s *Server) resolveHandle(r *http.Request, p *wall.Panel) error {
	handle := p.Src
	ch, err := s.yt.ResolveHandle(r.Context(), handle)
	switch {
	case errors.Is(err, checks.ErrNoKey):
		return fmt.Errorf("%s needs a YouTube API key (Admin → Credentials) to look up the channel — or paste the channel's /channel/UC… link or the live video's link instead", handle)
	case err != nil:
		return fmt.Errorf("couldn't look up %s: %v", handle, err)
	case ch == nil:
		return fmt.Errorf("no YouTube channel is called %s", handle)
	}
	p.Kind, p.Src = wall.KindYouTubeLive, wall.YouTubeLiveSrc(ch.ID)
	if p.Title == "" {
		p.Title = ch.Title
	}
	return nil
}
