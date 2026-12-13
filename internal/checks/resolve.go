package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"geopulse/internal/checker"
	"geopulse/internal/parse"
	"geopulse/internal/store"
)

const PlaylistMaxVideos = 200

// AddResult reports what happened to one pasted line.
type AddResult struct {
	Input             string            `json:"input"`
	Label             string            `json:"label"`
	Status            string            `json:"status"` // added | exists | choose | error
	Message           string            `json:"message"`
	TargetID          int64             `json:"target_id,omitempty"`
	PlaylistTargetIDs []int64           `json:"playlist_target_ids,omitempty"` // every video a playlist line expanded to
	Name              string            `json:"name,omitempty"`
	Choices           []checker.Channel `json:"choices,omitempty"`
}

// AddLines detects each line, resolves YouTube inputs through the API and
// saves targets. Channel names come back as Status "choose" with up to five
// search matches; ConfirmChannel saves the one picked.
func (s *Service) AddLines(ctx context.Context, text, tags string) ([]AddResult, error) {
	dets := parse.Lines(text)
	results := make([]AddResult, len(dets))

	var key string
	var keyErr error
	needKey := false
	for _, d := range dets {
		if d.OK() && d.Platform == parse.YouTube {
			needKey = true
		}
	}
	if needKey {
		key, keyErr = s.apiKey(ctx)
		if keyErr != nil && !errors.Is(keyErr, ErrNoKey) {
			return nil, keyErr
		}
	}

	// Videos are validated in one batch.
	var videoIdx []int
	for i, d := range dets {
		r := &results[i]
		r.Input, r.Label = d.Input, d.Label()
		switch {
		case !d.OK():
			r.Status, r.Message = "error", d.Error
		case d.Platform != parse.YouTube:
			s.addOther(ctx, d, tags, r)
		case keyErr != nil && (d.Kind == parse.KindVideo || d.Kind == parse.KindShort || d.Kind == parse.KindLive):
			// The ID is in the link, so a video can be monitored by the region
			// agents (reachability/render) without the API; the API check stays off.
			id, created, err := s.st.UpsertTarget(ctx, store.Target{
				Platform: parse.YouTube, Kind: "video", ExternalID: d.ID, URL: d.URL, DisplayName: "YouTube video " + d.ID, Tags: tags,
			})
			setSaved(r, id, created, "YouTube video "+d.ID, err)
			if err == nil {
				r.Message += " — no YouTube API key, so only reachability and render can run (add one in Admin → Credentials)"
			}
		case keyErr != nil:
			r.Status, r.Message = "error", keyErr.Error()
		case d.Kind == parse.KindVideo || d.Kind == parse.KindShort || d.Kind == parse.KindLive:
			videoIdx = append(videoIdx, i)
		case d.Kind == parse.KindPlaylist:
			s.addPlaylist(ctx, key, d, tags, r)
		default:
			s.addChannel(ctx, key, d, tags, r)
		}
	}
	if len(videoIdx) > 0 {
		s.addVideos(ctx, key, dets, videoIdx, tags, results)
	}
	return results, nil
}

func (s *Service) addOther(ctx context.Context, d parse.Detection, tags string, r *AddResult) {
	name := d.Label() + " " + d.ID
	id, created, err := s.st.UpsertTarget(ctx, store.Target{
		Platform: d.Platform, Kind: d.TargetKind(), ExternalID: d.ID, URL: d.URL, DisplayName: name, Tags: tags,
	})
	setSaved(r, id, created, name, err)
	switch {
	case err != nil:
	case d.Platform == parse.Facebook:
		if app, _ := s.MetaApp(ctx); app == nil {
			r.Message += " — add your Meta app in Admin → Credentials for the API check (reachability and render work now)"
		}
	case d.Platform == parse.Twitch:
		if app, _ := s.TwitchApp(ctx); app == nil {
			r.Message += " — add a Twitch app in Admin → Credentials for the API check (reachability and render work now)"
		}
	case d.Platform == parse.Instagram:
		if ok, why := APICheckable(d.Platform, d.TargetKind()); !ok {
			r.Message += " — " + why
		} else if app, _ := s.MetaApp(ctx); app == nil {
			r.Message += " — Instagram's API check uses your Meta app; add it in Admin → Credentials (reachability and render work now)"
		}
	default:
		if ok, why := APICheckable(d.Platform, d.TargetKind()); !ok {
			r.Message += " — " + why
		}
	}
}

func setSaved(r *AddResult, id int64, created bool, name string, err error) {
	switch {
	case err != nil:
		r.Status, r.Message = "error", err.Error()
	case created:
		r.Status, r.Message, r.TargetID, r.Name = "added", "Added", id, name
	default:
		r.Status, r.Message, r.TargetID, r.Name = "exists", "Already monitored", id, name
	}
}

func (s *Service) addVideos(ctx context.Context, key string, dets []parse.Detection, idx []int, tags string, results []AddResult) {
	ids := make([]string, 0, len(idx))
	for _, i := range idx {
		ids = append(ids, dets[i].ID)
	}
	if err := s.ensureQuota(ctx, (len(ids)+49)/50); err != nil {
		for _, i := range idx {
			results[i].Status, results[i].Message = "error", err.Error()
		}
		return
	}
	vids, units, err := s.cli.Videos(ctx, key, ids)
	s.spend(ctx, units)
	byID := map[string]checker.Video{}
	for _, v := range vids {
		byID[v.ID] = v
	}
	for _, i := range idx {
		d, r := dets[i], &results[i]
		if err != nil {
			r.Status, r.Message = "error", err.Error()
			continue
		}
		v := byID[d.ID]
		name := v.Title
		if name == "" {
			name = "YouTube video " + d.ID
		}
		meta, _ := json.Marshal(map[string]any{"thumbnail": v.Thumbnail, "channel_id": v.ChannelID, "channel_title": v.ChannelTitle, "short": d.Kind == parse.KindShort})
		id, created, serr := s.st.UpsertTarget(ctx, store.Target{
			Platform: parse.YouTube, Kind: "video", ExternalID: d.ID, URL: d.URL, DisplayName: name, Tags: tags, MetaJSON: string(meta),
		})
		setSaved(r, id, created, name, serr)
		if serr == nil && !v.Found {
			r.Message += " — note: the API can't see this video right now (private, removed or wrong ID)"
		}
	}
}

func (s *Service) addPlaylist(ctx context.Context, key string, d parse.Detection, tags string, r *AddResult) {
	if err := s.ensureQuota(ctx, 2+PlaylistMaxVideos/50*2); err != nil {
		r.Status, r.Message = "error", err.Error()
		return
	}
	pl, ids, units, err := s.cli.Playlist(ctx, key, d.ID, PlaylistMaxVideos)
	s.spend(ctx, units)
	if err != nil {
		r.Status, r.Message = "error", err.Error()
		return
	}
	if pl == nil {
		r.Status, r.Message = "error", "Playlist not found (private, deleted or wrong ID)"
		return
	}
	if len(ids) == 0 {
		r.Status, r.Message = "error", "Playlist is empty"
		return
	}
	vids, units, err := s.cli.Videos(ctx, key, ids)
	s.spend(ctx, units)
	if err != nil {
		r.Status, r.Message = "error", err.Error()
		return
	}
	plTag := "playlist: " + strings.ReplaceAll(pl.Title, ",", " ")
	added, existing := 0, 0
	for _, v := range vids {
		name := v.Title
		if name == "" {
			name = "YouTube video " + v.ID
		}
		meta, _ := json.Marshal(map[string]any{"thumbnail": v.Thumbnail, "channel_id": v.ChannelID, "channel_title": v.ChannelTitle, "playlist_id": pl.ID})
		tid, created, err := s.st.UpsertTarget(ctx, store.Target{
			Platform: parse.YouTube, Kind: "video", ExternalID: v.ID, URL: "https://www.youtube.com/watch?v=" + v.ID,
			DisplayName: name, Tags: tags + "," + plTag, MetaJSON: string(meta),
		})
		if err != nil {
			r.Status, r.Message = "error", err.Error()
			return
		}
		r.PlaylistTargetIDs = append(r.PlaylistTargetIDs, tid)
		if created {
			added++
		} else {
			existing++
		}
	}
	r.Status, r.Name = "added", pl.Title
	r.Message = fmt.Sprintf("Playlist “%s”: %d videos added, %d already monitored (tagged “%s”)", pl.Title, added, existing, plTag)
	if pl.ItemCount != nil && *pl.ItemCount > PlaylistMaxVideos {
		r.Message += fmt.Sprintf(" — only the first %d of %d were expanded", PlaylistMaxVideos, *pl.ItemCount)
	}
}

func (s *Service) addChannel(ctx context.Context, key string, d parse.Detection, tags string, r *AddResult) {
	var by string
	switch d.Kind {
	case parse.KindChannelID:
		by = "channel_id"
	case parse.KindHandle, parse.KindCustomURL:
		by = "handle" // most custom URLs now resolve as handles
	case parse.KindUsername:
		by = "username"
	}
	if by != "" {
		if err := s.ensureQuota(ctx, 1); err != nil {
			r.Status, r.Message = "error", err.Error()
			return
		}
		ch, units, err := s.cli.ResolveChannel(ctx, key, by, d.ID)
		s.spend(ctx, units)
		if err != nil {
			r.Status, r.Message = "error", err.Error()
			return
		}
		if ch != nil {
			s.saveChannel(ctx, ch, tags, r)
			return
		}
		if d.Kind != parse.KindCustomURL {
			r.Status, r.Message = "error", "Channel not found"
			return
		}
	}
	// Free-text name (or an unresolvable custom URL): search and let the user pick.
	if err := s.ensureQuota(ctx, 101); err != nil {
		r.Status, r.Message = "error", err.Error()
		return
	}
	choices, units, err := s.cli.SearchChannels(ctx, key, d.ID)
	s.spend(ctx, units)
	if err != nil {
		r.Status, r.Message = "error", err.Error()
		return
	}
	if len(choices) == 0 {
		r.Status, r.Message = "error", "No channels match this name"
		return
	}
	r.Status, r.Choices = "choose", choices
	r.Message = "Pick the right channel (this search used 101 quota units)"
}

// ConfirmChannel saves the channel chosen from a name search.
func (s *Service) ConfirmChannel(ctx context.Context, channelID, tags string) (AddResult, error) {
	r := AddResult{Input: channelID, Label: "YouTube · channel"}
	key, err := s.apiKey(ctx)
	if err != nil {
		return r, err
	}
	if err := s.ensureQuota(ctx, 1); err != nil {
		return r, err
	}
	ch, units, err := s.cli.ResolveChannel(ctx, key, "channel_id", channelID)
	s.spend(ctx, units)
	if err != nil {
		return r, err
	}
	if ch == nil {
		r.Status, r.Message = "error", "Channel not found"
		return r, nil
	}
	s.saveChannel(ctx, ch, tags, &r)
	return r, nil
}

func (s *Service) saveChannel(ctx context.Context, ch *checker.Channel, tags string, r *AddResult) {
	url := "https://www.youtube.com/channel/" + ch.ID
	if ch.Handle != "" && strings.HasPrefix(ch.Handle, "@") {
		url = "https://www.youtube.com/" + ch.Handle
	}
	meta, _ := json.Marshal(map[string]any{"thumbnail": ch.Thumbnail, "handle": ch.Handle})
	id, created, err := s.st.UpsertTarget(ctx, store.Target{
		Platform: parse.YouTube, Kind: "channel", ExternalID: ch.ID, URL: url, DisplayName: ch.Title, Tags: tags, MetaJSON: string(meta),
	})
	setSaved(r, id, created, ch.Title, err)
}

// ResolveHandle looks up a YouTube @handle (1 quota unit). nil means not found.
func (s *Service) ResolveHandle(ctx context.Context, handle string) (*checker.Channel, error) {
	key, err := s.apiKey(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.ensureQuota(ctx, 1); err != nil {
		return nil, err
	}
	ch, units, err := s.cli.ResolveChannel(ctx, key, "handle", handle)
	s.spend(ctx, units)
	return ch, err
}
