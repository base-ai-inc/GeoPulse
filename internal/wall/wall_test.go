package wall

import (
	"errors"
	"strings"
	"testing"
)

func TestToPanel(t *testing.T) {
	cases := []struct {
		in, kind, srcPrefix string
	}{
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", KindYouTube, "https://www.youtube.com/embed/dQw4w9WgXcQ?autoplay=1&mute=1"},
		{"youtu.be/dQw4w9WgXcQ?t=10", KindYouTube, "https://www.youtube.com/embed/dQw4w9WgXcQ?"},
		{"https://m.youtube.com/shorts/dQw4w9WgXcQ", KindYouTube, "https://www.youtube.com/embed/dQw4w9WgXcQ?"},
		{"https://www.youtube.com/live/dQw4w9WgXcQ?si=x", KindYouTube, "https://www.youtube.com/embed/dQw4w9WgXcQ?"},
		{"https://www.youtube.com/embed/dQw4w9WgXcQ", KindYouTube, "https://www.youtube.com/embed/dQw4w9WgXcQ?"},
		{"https://www.youtube.com/channel/UCaaaaaaaaaaaaaaaaaaaaaa/live", KindYouTubeLive, "https://www.youtube.com/embed/live_stream?channel=UCaaaaaaaaaaaaaaaaaaaaaa&"},
		{"https://www.youtube.com/embed/live_stream?channel=UCaaaaaaaaaaaaaaaaaaaaaa", KindYouTubeLive, "https://www.youtube.com/embed/live_stream?channel=UCaaaaaaaaaaaaaaaaaaaaaa&"},
		{"https://www.youtube.com/playlist?list=PL1234567890abcdef", KindYouTubePlaylist, "https://www.youtube.com/embed/videoseries?list=PL1234567890abcdef&"},
		{"https://www.youtube.com/@SkyNews/live", KindYouTubeHandle, "@SkyNews"},
		{"@SkyNews", KindYouTubeHandle, "@SkyNews"},
		{"https://www.twitch.tv/SomeStreamer", KindTwitch, "https://player.twitch.tv/?channel=somestreamer&parent=__HOST__&"},
		{"https://www.twitch.tv/videos/123456789", KindTwitch, "https://player.twitch.tv/?video=v123456789&parent=__HOST__&"},
		{"https://vimeo.com/76979871", KindVimeo, "https://player.vimeo.com/video/76979871?autoplay=1&muted=1"},
		{"https://vimeo.com/channels/staffpicks/76979871", KindVimeo, "https://player.vimeo.com/video/76979871?"},
		{"https://vimeo.com/event/12345", KindVimeo, "https://vimeo.com/event/12345/embed?"},
		{"https://example.com/markets?x=1", KindWeb, "https://example.com/markets?x=1"},
		{"example.com/ticker", KindWeb, "https://example.com/ticker"},
	}
	for _, c := range cases {
		p, err := ToPanel("t", c.in)
		if err != nil {
			t.Errorf("%s: %v", c.in, err)
			continue
		}
		if p.Kind != c.kind || !strings.HasPrefix(p.Src, c.srcPrefix) {
			t.Errorf("%s: got %s %s", c.in, p.Kind, p.Src)
		}
	}
}

func TestToPanelRejects(t *testing.T) {
	for _, in := range []string{
		"javascript:alert(1)",
		"http://example.com/",
		"data:text/html,hi",
		"https://user:pw@example.com/",
		"https://www.youtube.com/watch?v=short",
		"https://www.youtube.com/feed/trending",
		"https://www.twitch.tv/directory",
		"https://vimeo.com/abc",
		"file:///C:/x",
	} {
		if _, err := ToPanel("", in); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: expected ErrUnsupported, got %v", in, err)
		}
	}
	if _, err := ToPanel(strings.Repeat("x", MaxTitle+1), "https://example.com"); err == nil {
		t.Error("long title accepted")
	}
	p, err := ToPanel("Blank", "  ")
	if err != nil || p.Kind != "" || p.Src != "" {
		t.Errorf("blank panel: %+v %v", p, err)
	}
}

func TestSrcForHost(t *testing.T) {
	p := Panel{Src: "https://player.twitch.tv/?channel=x&parent=" + HostMarker}
	for host, want := range map[string]string{
		"localhost:8080":    "parent=localhost",
		"geoview.example":   "parent=geoview.example",
		"[::1]:8080":        "parent=%3A%3A1",
		"192.168.1.20:8080": "parent=192.168.1.20",
	} {
		if got := p.SrcFor(host); !strings.HasSuffix(got, want) {
			t.Errorf("%s: %s", host, got)
		}
	}
}

func TestNormalize(t *testing.T) {
	c := Config{Cols: 9, Rows: 0, Panels: make([]Panel, 7)}
	c.Normalize()
	if c.Cols != 2 || c.Rows != 2 || len(c.Panels) != 4 {
		t.Fatalf("%+v", c)
	}
	c = Config{Cols: 3, Rows: 2}
	c.Normalize()
	if len(c.Panels) != 6 {
		t.Fatalf("%d", len(c.Panels))
	}
}

func TestLoop(t *testing.T) {
	cases := []struct {
		link, want string
		can        bool
	}{
		{"https://youtu.be/dQw4w9WgXcQ", "&loop=1&playlist=dQw4w9WgXcQ", true},
		{"https://www.youtube.com/playlist?list=PLabcdefghij", "&loop=1", true},
		{"https://vimeo.com/123456", "&loop=1", true},
		{"https://www.youtube.com/channel/UCaaaaaaaaaaaaaaaaaaaaaa", "", false},
		{"https://twitch.tv/somechannel", "", false},
		{"https://example.com/chart", "", false},
	}
	for _, c := range cases {
		p, err := ToPanel("", c.link)
		if err != nil {
			t.Fatal(err)
		}
		if p.CanLoop() != c.can {
			t.Errorf("%s: CanLoop %v", c.link, p.CanLoop())
		}
		off := p.SrcFor("tv.local")
		p.Loop = true
		on := p.SrcFor("tv.local")
		if !strings.HasSuffix(on, c.want) || (c.want == "" && on != off) || strings.Contains(off, "loop=") {
			t.Errorf("%s: off %q on %q", c.link, off, on)
		}
	}
}
