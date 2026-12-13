package parse

import "testing"

func TestDetect(t *testing.T) {
	cases := []struct {
		in, platform, kind, id string
	}{
		// YouTube channel names, handles, IDs
		{"Mammoth Club", YouTube, KindChannelSearch, "Mammoth Club"},
		{"MammothClub", YouTube, KindChannelSearch, "MammothClub"},
		{"@mammothclub", YouTube, KindHandle, "mammothclub"},
		{"youtube.com/@mammothclub", YouTube, KindHandle, "mammothclub"},
		{"https://www.youtube.com/@mammoth.club/videos", YouTube, KindHandle, "mammoth.club"},
		{"https://www.youtube.com/channel/UC1234567890abcdefghijkl", YouTube, KindChannelID, "UC1234567890abcdefghijkl"},
		{"UC1234567890abcdefghijkl", YouTube, KindChannelID, "UC1234567890abcdefghijkl"},
		{"youtube.com/user/MammothClub", YouTube, KindUsername, "MammothClub"},
		{"https://youtube.com/c/MammothClub", YouTube, KindCustomURL, "MammothClub"},
		{"https://www.youtube.com/MammothClub", YouTube, KindCustomURL, "MammothClub"},
		// YouTube videos
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", YouTube, KindVideo, "dQw4w9WgXcQ"},
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ&list=PL0123456789abcdef&t=42s", YouTube, KindVideo, "dQw4w9WgXcQ"},
		{"youtu.be/dQw4w9WgXcQ", YouTube, KindVideo, "dQw4w9WgXcQ"},
		{"https://youtu.be/dQw4w9WgXcQ?si=abc", YouTube, KindVideo, "dQw4w9WgXcQ"},
		{"https://m.youtube.com/watch?v=dQw4w9WgXcQ", YouTube, KindVideo, "dQw4w9WgXcQ"},
		{"https://music.youtube.com/watch?v=dQw4w9WgXcQ", YouTube, KindVideo, "dQw4w9WgXcQ"},
		{"youtube.com/shorts/dQw4w9WgXcQ", YouTube, KindShort, "dQw4w9WgXcQ"},
		{"https://www.youtube.com/live/dQw4w9WgXcQ?feature=share", YouTube, KindLive, "dQw4w9WgXcQ"},
		{"https://www.youtube.com/embed/dQw4w9WgXcQ", YouTube, KindVideo, "dQw4w9WgXcQ"},
		{"https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ", YouTube, KindVideo, "dQw4w9WgXcQ"},
		{"dQw4w9WgXcQ", YouTube, KindVideo, "dQw4w9WgXcQ"},
		// YouTube playlists
		{"https://www.youtube.com/playlist?list=PL0123456789abcdefABCDEF0123456789", YouTube, KindPlaylist, "PL0123456789abcdefABCDEF0123456789"},
		{"PL0123456789abcdefABCDEF0123456789", YouTube, KindPlaylist, "PL0123456789abcdefABCDEF0123456789"},
		// Facebook
		{"facebook.com/MammothClub", Facebook, KindPage, "MammothClub"},
		{"https://www.facebook.com/MammothClub/", Facebook, KindPage, "MammothClub"},
		{"https://m.facebook.com/MammothClub", Facebook, KindPage, "MammothClub"},
		{"https://www.facebook.com/profile.php?id=100064123456789", Facebook, KindPage, "100064123456789"},
		{"100064123456789", Facebook, KindPage, "100064123456789"},
		{"https://www.facebook.com/watch/?v=1234567890123", Facebook, KindVideo, "1234567890123"},
		{"https://www.facebook.com/watch?v=1234567890123", Facebook, KindVideo, "1234567890123"},
		{"https://www.facebook.com/MammothClub/videos/1234567890123/", Facebook, KindVideo, "1234567890123"},
		{"https://www.facebook.com/MammothClub/videos/some-title/1234567890123", Facebook, KindVideo, "1234567890123"},
		{"https://www.facebook.com/reel/1234567890123", Facebook, KindReel, "1234567890123"},
		{"https://fb.watch/abC1dEf2Gh/", Facebook, KindShortLink, "abC1dEf2Gh"},
		{"https://www.facebook.com/share/v/1AbCdEfGh/", Facebook, KindShortLink, "1AbCdEfGh"},
		// TikTok
		{"https://www.tiktok.com/@mammothclub/video/7234567890123456789", TikTok, KindVideo, "7234567890123456789"},
		{"https://www.tiktok.com/@mammothclub", TikTok, KindProfile, "mammothclub"},
		{"https://vm.tiktok.com/ZMabc123/", TikTok, KindShortLink, "ZMabc123"},
		// Vimeo
		{"https://vimeo.com/76979871", Vimeo, KindVideo, "76979871"},
		{"https://player.vimeo.com/video/76979871?h=abc", Vimeo, KindVideo, "76979871"},
		{"https://vimeo.com/channels/staffpicks/76979871", Vimeo, KindVideo, "76979871"},
		{"https://vimeo.com/showcase/1234567", Vimeo, KindPlaylist, "1234567"},
		// X
		{"https://x.com/mammothclub/status/1790000000000000000", X, KindPost, "1790000000000000000"},
		{"https://twitter.com/mammothclub/status/1790000000000000000?s=20", X, KindPost, "1790000000000000000"},
		{"https://x.com/mammothclub", X, KindProfile, "mammothclub"},
		// Instagram
		{"https://www.instagram.com/p/C1a2B3c4D5e/", Instagram, KindPost, "C1a2B3c4D5e"},
		{"https://www.instagram.com/reel/C1a2B3c4D5e/?igsh=x", Instagram, KindReel, "C1a2B3c4D5e"},
		{"https://www.instagram.com/mammothclub/", Instagram, KindProfile, "mammothclub"},
		// Twitch
		{"https://www.twitch.tv/videos/2012345678", Twitch, KindVideo, "2012345678"},
		{"https://clips.twitch.tv/FunnyClipSlug-abc123", Twitch, KindClip, "FunnyClipSlug-abc123"},
		{"https://www.twitch.tv/mammothclub/clip/FunnyClipSlug-abc123", Twitch, KindClip, "FunnyClipSlug-abc123"},
		{"https://www.twitch.tv/MammothClub", Twitch, KindChannel, "mammothclub"},
	}
	for _, c := range cases {
		d := Detect(c.in)
		if !d.OK() || d.Platform != c.platform || d.Kind != c.kind || d.ID != c.id {
			t.Errorf("Detect(%q) = %+v; want %s/%s/%s", c.in, d, c.platform, c.kind, c.id)
		}
		if d.OK() && d.Kind != KindChannelSearch && d.URL == "" {
			t.Errorf("Detect(%q): missing canonical URL", c.in)
		}
	}
}

func TestDetectErrors(t *testing.T) {
	for _, in := range []string{
		"https://example.com/video/1",
		"https://www.youtube.com/watch?v=short",
		"https://www.youtube.com/channel/notachannel",
		"12345",
		"javascript:alert(1)",
		"https://www.facebook.com/",
	} {
		if d := Detect(in); d.OK() {
			t.Errorf("Detect(%q) should fail, got %+v", in, d)
		}
	}
}

func TestLinesDedupesAndSkipsBlanks(t *testing.T) {
	got := Lines("  \n@a_handle\r\n@a_handle\n\nyoutu.be/dQw4w9WgXcQ\n")
	if len(got) != 2 {
		t.Fatalf("got %d detections: %+v", len(got), got)
	}
	if got[0].Label() != "YouTube · channel handle" || got[1].Label() != "YouTube · video" {
		t.Fatalf("labels: %q, %q", got[0].Label(), got[1].Label())
	}
}

func TestTargetKind(t *testing.T) {
	if Detect("youtube.com/shorts/dQw4w9WgXcQ").TargetKind() != "video" {
		t.Fatal("short should be stored as video")
	}
	if Detect("@abc_def").TargetKind() != "channel" {
		t.Fatal("handle should be stored as channel")
	}
}
