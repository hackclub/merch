package httpapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hackclub/merch/internal/swag"
)

const shareShell = `<html><head>
<!-- share -->
<meta property="og:title" content="Default card" />
<!-- /share -->
</head><body>app shell</body></html>`

func get(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("GET %s = %d", url, resp.StatusCode)
	}
	return string(b)
}

// A product link pasted into Slack or iMessage unfurls with that product's
// name, description and photo, though the app itself renders in the browser.
func TestProductPagesHaveShareTags(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.Static = fstest.MapFS{"index.html": {Data: []byte(shareShell)}}
	})
	ctx := context.Background()
	mag, err := h.store.CreateItem(ctx, swag.Item{SKU: "Pri/Mag", Name: `Mini-Magazine "2025"`, Visible: true, MaxPerRequest: 5,
		Description: "A pocket zine about Hack Club.\n\nTwelve pages.", Images: []string{"https://cdn.example/mag.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := h.store.CreateItem(ctx, swag.Item{SKU: "Pri/Secret", Name: "Secret", Visible: false, MaxPerRequest: 1})
	if err != nil {
		t.Fatal(err)
	}

	b := get(t, fmt.Sprintf("%s/items/%d-mini-magazine", h.srv.URL, mag.ID))
	for _, want := range []string{
		`<meta property="og:title" content="Mini-Magazine &#34;2025&#34; · Hack Club Merch" />`,
		`<meta property="og:description" content="A pocket zine about Hack Club. Twelve pages." />`,
		`<meta property="og:image" content="https://cdn.example/mag.jpg" />`,
		`<meta name="twitter:card" content="summary_large_image" />`,
		fmt.Sprintf(`<meta property="og:url" content="http://app.test/items/%d-mini-magazine" />`, mag.ID),
		"app shell",
	} {
		if !strings.Contains(b, want) {
			t.Errorf("product page missing %s in:\n%s", want, b)
		}
	}
	if strings.Contains(b, `content="Default card" />`) {
		t.Errorf("default share tags should be replaced:\n%s", b)
	}

	// An item with no description gets a plain one, without the old slogan.
	pin, err := h.store.CreateItem(ctx, swag.Item{SKU: "Swa/Pin", Name: "Enamel pin", Visible: true, MaxPerRequest: 1})
	if err != nil {
		t.Fatal(err)
	}
	b = get(t, fmt.Sprintf("%s/items/%d-enamel-pin", h.srv.URL, pin.ID))
	if want := `<meta property="og:description" content="Free Enamel pin from Hack Club for your club, hackathon or booth." />`; !strings.Contains(b, want) {
		t.Errorf("item without description missing %s in:\n%s", want, b)
	}

	// Hidden items, unknown ids and other pages keep the site's own card.
	for _, p := range []string{fmt.Sprintf("/items/%d-secret", hidden.ID), "/items/999999-nope", "/items/x", "/", "/requests"} {
		if b := get(t, h.srv.URL+p); !strings.Contains(b, `content="Default card" />`) {
			t.Errorf("%s should keep the default card:\n%s", p, b)
		}
	}
}

// The site's own card (every page but a product's) shows the Mini-Magazine
// cover under a content-hashed name, without the old "mailed to you" slogan.
func TestDefaultShareTags(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "app.html"))
	if err != nil {
		t.Fatal(err)
	}
	block := shareBlock.FindString(string(b))
	if block == "" {
		t.Fatal("app.html missing <!-- share --> block")
	}

	ogRe := regexp.MustCompile(`<meta property="og:image" content="https://merch\.hackclub\.com/(og-[0-9a-f]+\.jpg)" />`)
	m := ogRe.FindStringSubmatch(block)
	if m == nil {
		t.Fatalf("og:image should point to a content-hashed og-<hash>.jpg, got:\n%s", block)
	}
	imgName := m[1]
	if _, err := os.Stat(filepath.Join("..", "..", "web", "static", imgName)); err != nil {
		t.Errorf("referenced share image web/static/%s missing: %v", imgName, err)
	}

	const wantDesc = "Free Hack Club stickers, posters, magazines and shirts for your club, hackathon or booth."
	for _, want := range []string{
		fmt.Sprintf(`<meta name="description" content="%s" />`, wantDesc),
		fmt.Sprintf(`<meta property="og:description" content="%s" />`, wantDesc),
		fmt.Sprintf(`<meta name="twitter:description" content="%s" />`, wantDesc),
		`<meta property="og:image:type" content="image/jpeg" />`,
		`<meta property="og:image:width" content="1200" />`,
		`<meta property="og:image:height" content="630" />`,
		fmt.Sprintf(`<meta name="twitter:image" content="https://merch.hackclub.com/%s" />`, imgName),
		`We are teenagers around the world who make cool things`,
	} {
		if !strings.Contains(block, want) {
			t.Errorf("share block missing %q in:\n%s", want, block)
		}
	}

	for _, unwanted := range []string{"og.gif", "og.jpg", "Free swag, mailed to you", "Free Hack Club swag, mailed to you"} {
		if strings.Contains(block, unwanted) {
			t.Errorf("share block should not contain %q:\n%s", unwanted, block)
		}
	}
}
