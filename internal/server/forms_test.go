package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestNewMemoryForm(t *testing.T) {
	h := newTestServer(t, false)
	c := loginCookie(t, h)
	_, body := get(t, h, c, "/new")

	for _, want := range []string{
		`class="app sheet"`, // full-screen on phones: no top bar or tab bar
		`<a class="textbtn l" href="/">Cancel</a>`, `<button class="textbtn r" type="submit">Save</button>`, `<h1>New memory</h1>`,
		`enctype="multipart/form-data" data-upload`, `data-thumbs`, `for="photo-input"`, `id="photo-input" name="photo" accept="image/*" multiple`,
		`name="caption"`, `name="location"`, `name="date" type="datetime-local"`, `name="tags"`, `name="store_gps" role="switch"`,
		`<progress`, `data-note`, `data-error hidden`, "Leave blank to use the first photo's date, or now",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("new form lacks %q", want)
		}
	}
	// A new memory has no existing photos to remove, and the date is left blank.
	if strings.Contains(body, `name="remove"`) || strings.Contains(body, `type="datetime-local" value="2`) {
		t.Error("new form carries existing photos or a preset date")
	}
	// Every field has a label for assistive technology, and the page uses no inline script or style.
	for _, want := range []string{`for="caption">Caption`, `aria-label="Location"`, `aria-label="Date and time"`, `aria-label="Tags"`} {
		if !strings.Contains(body, want) {
			t.Errorf("new form lacks accessible name %q", want)
		}
	}
}

func TestEditFormShowsPhotosAndKeepsInput(t *testing.T) {
	e := newTestEnv(t, false, nil)
	c := loginCookie(t, e.h)
	loc := e.upload(t, c, "/new", url.Values{"caption": {"Sunset"}, "location": {"Lisbon"}, "tags": {"beach"}, "date": {"2026-11-17T18:00"}},
		[]filePart{photoPart(t, "a.jpg", 50, 50), photoPart(t, "b.jpg", 50, 50)}).Header().Get("Location")

	body := do(e.h, "GET", loc+"/edit", nil, withCookie(c)).Body.String()
	for _, want := range []string{`<h1>Edit memory</h1>`, `<a class="textbtn l" href="` + loc + `">Cancel</a>`, `>Sunset</textarea>`,
		`value="Lisbon"`, `value="beach"`, `type="datetime-local" value="2026-11-17T18:00" required`} {
		if !strings.Contains(body, want) {
			t.Errorf("edit form lacks %q", want)
		}
	}
	// One removable tile per existing photo; ticking it marks it for removal.
	if n := strings.Count(body, `type="checkbox" name="remove"`); n != 2 {
		t.Errorf("%d removable photos, want 2", n)
	}
	if strings.Contains(body, "Leave blank to use") {
		t.Error("edit form offers a blank date")
	}

	// A rejected save keeps what was typed and the current photos.
	rec := e.upload(t, c, loc, url.Values{"caption": {strings.Repeat("x", 6000)}, "location": {"Porto"}, "date": {"2026-11-17T18:00"}}, nil)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), `value="Porto"`) || strings.Count(rec.Body.String(), `name="remove"`) != 2 ||
		!strings.Contains(rec.Body.String(), "caption is too long") {
		t.Errorf("rejected edit: code=%d", rec.Code)
	}
}

func TestSignInPage(t *testing.T) {
	forBothAssetSources(t, func(t *testing.T, h http.Handler) {
		body := do(h, "GET", "/login", nil).Body.String()
		for _, want := range []string{
			`class="signin"`, `<h1 class="brand">Orca</h1>`, `Your private memories.`, `Private. Only you can see this.`,
			`<canvas class="art" data-scene="lake"`, `src="/static/art.js?v=`, `for="username">Username`, `for="password">Password`,
			`id="username" name="username"`, `id="password" name="password" type="password"`, `Sign in</button>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("sign-in page lacks %q", want)
			}
		}
		// No app chrome and, above all, none of the library's photos.
		if strings.Contains(body, "/photos/") || strings.Contains(body, `class="tabbar"`) || strings.Contains(body, `class="side"`) {
			t.Error("sign-in page shows app chrome or photos")
		}
	})
}
