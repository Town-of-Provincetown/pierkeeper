package webui

import (
	"strings"
	"testing"
)

// The environment banner is a VALUE, not a branch on the environment's name: production
// leaves it empty. It is injected by the server so it paints before the React bundle loads —
// a reviewer must never see a staging page without it, least of all while it is still
// loading.
func TestInjectBanner(t *testing.T) {
	page := []byte(`<body><div id="root"></div></body>`)

	t.Run("empty banner injects nothing (production)", func(t *testing.T) {
		for _, empty := range []string{"", "   "} {
			if got := string(injectBanner(page, empty)); got != string(page) {
				t.Fatalf("banner %q changed the page: %s", empty, got)
			}
		}
	})

	t.Run("a banner renders above the app", func(t *testing.T) {
		out := string(injectBanner(page, "staging"))
		if !strings.Contains(out, ">STAGING<") {
			t.Fatalf("banner text missing or not upper-cased: %s", out)
		}
		// The first element in <body>, before #root, so it is on screen from the first paint.
		if !strings.Contains(out, "<body>"+`<style>`) {
			t.Fatalf("banner must be the first thing in <body>: %s", out)
		}
		if strings.Index(out, "STAGING") > strings.Index(out, `id="root"`) {
			t.Fatalf("banner must precede the app root: %s", out)
		}
		// A normal block (not fixed), so it pushes the app down instead of covering it, and
		// it tells the app layout its height.
		if strings.Contains(out, "position:fixed") {
			t.Errorf("banner must not be fixed: %s", out)
		}
		for _, want := range []string{"--env-banner-h:22px", "height:22px", "#dc2626"} {
			if !strings.Contains(out, want) {
				t.Errorf("banner missing %q: %s", want, out)
			}
		}
	})

	t.Run("banner text is escaped", func(t *testing.T) {
		out := string(injectBanner(page, `<script>alert(1)</script>`))
		if strings.Contains(out, "<script>") {
			t.Fatalf("banner text must be escaped: %s", out)
		}
	})
}

// Only a pull request preview links to the sign-in page from the banner.
func TestPreviewBannerSwitchesUser(t *testing.T) {
	page := []byte(`<body><div id="root"></div></body>`)
	for banner, want := range map[string]bool{
		"Preview · pierkeeper-pr-12":      true,
		"Staging — Test data":             false,
		"Development — Test data":         false,
		"Provincetown Preview · anything": false,
	} {
		if got := strings.Contains(string(injectBanner(page, banner)), `<a href="/login"`); got != want {
			t.Errorf("%q: link = %v, want %v", banner, got, want)
		}
	}
}

func TestHostedLabels(t *testing.T) {
	for label, color := range map[string]string{"Development — Test data": "#b45309", "Staging — Test data": "#1d4ed8"} {
		page := string(injectBanner([]byte("<head><title>Town</title></head><body></body>"), label))
		for _, want := range []string{color, "<title>[", "data:image/svg+xml", `name="site"`} {
			if !strings.Contains(page, want) {
				t.Errorf("missing %s", want)
			}
		}
	}
}
