package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// linkPreviewTestOptions lets the parser core talk to an offline
// httptest.Server on loopback. The exported binding (and production) always
// uses the strict zero-value options.
func linkPreviewTestOptions() linkPreviewFetchOptions {
	return linkPreviewFetchOptions{allowPrivate: true}
}

func TestFetchLinkPreviewOpenGraph(t *testing.T) {
	page := `<!doctype html><html><head>` +
		`<title>HTML fallback</title>` +
		`<meta name="twitter:title" content="Twitter title">` +
		`<meta property="og:title" content="OG &amp; Title">` +
		`<meta property="og:description" content="  OG   description&#10;here  ">` +
		`<meta property="og:image" content="/img/poster.png">` +
		`<meta property="og:site_name" content="Example Site">` +
		`</head><body><p>body</p></body></html>`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	defer ts.Close()

	got, err := fetchLinkPreview(ts.URL, linkPreviewTestOptions())
	if err != nil {
		t.Fatalf("fetchLinkPreview: %v", err)
	}
	if got.URL != ts.URL {
		t.Errorf("URL = %q, want %q", got.URL, ts.URL)
	}
	// OpenGraph must win over both Twitter and the plain <title>.
	if got.Title != "OG & Title" {
		t.Errorf("Title = %q, want %q", got.Title, "OG & Title")
	}
	if got.Description != "OG description here" {
		t.Errorf("Description = %q, want %q", got.Description, "OG description here")
	}
	if got.ImageURL != ts.URL+"/img/poster.png" {
		t.Errorf("ImageURL = %q, want %q", got.ImageURL, ts.URL+"/img/poster.png")
	}
	if got.SiteName != "Example Site" {
		t.Errorf("SiteName = %q, want %q", got.SiteName, "Example Site")
	}
}

func TestFetchLinkPreviewTwitterFallback(t *testing.T) {
	page := `<html><head>` +
		`<title>Only HTML title</title>` +
		`<meta name="twitter:title" content="Twitter title">` +
		`<meta name="twitter:description" content="Twitter description">` +
		`<meta name="twitter:image" content="https://cdn.example.com/tw.png">` +
		`<meta name="twitter:site" content="@example">` +
		`</head><body></body></html>`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(page))
	}))
	defer ts.Close()

	got, err := fetchLinkPreview(ts.URL, linkPreviewTestOptions())
	if err != nil {
		t.Fatalf("fetchLinkPreview: %v", err)
	}
	if got.Title != "Twitter title" || got.Description != "Twitter description" ||
		got.ImageURL != "https://cdn.example.com/tw.png" || got.SiteName != "@example" {
		t.Fatalf("unexpected Twitter fallback: %+v", got)
	}
}

func TestFetchLinkPreviewMissingMetadata(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><p>no metadata here</p></body></html>`))
	}))
	defer ts.Close()

	got, err := fetchLinkPreview(ts.URL, linkPreviewTestOptions())
	if err != nil {
		t.Fatalf("fetchLinkPreview: %v", err)
	}
	if got.URL != ts.URL {
		t.Errorf("URL = %q, want %q", got.URL, ts.URL)
	}
	if got.Title != "" || got.Description != "" || got.ImageURL != "" || got.SiteName != "" {
		t.Fatalf("expected honest empty fields, got %+v", got)
	}
}

func TestFetchLinkPreviewRejectsNonHTTPSchemes(t *testing.T) {
	a := &Api{}
	for _, raw := range []string{
		"file:///etc/passwd",
		"ftp://example.com/file",
		"javascript:alert(1)",
		"example.com",
		"",
		"   ",
	} {
		if _, err := a.FetchLinkPreview(raw); err == nil {
			t.Errorf("FetchLinkPreview(%q) succeeded, want an explicit error", raw)
		}
	}
}

func TestFetchLinkPreviewRejectsOversizedBody(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxLinkPreviewBytes+1)))
	}))
	defer ts.Close()

	_, err := fetchLinkPreview(ts.URL, linkPreviewTestOptions())
	if err == nil {
		t.Fatal("expected an error for an oversized body")
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestFetchLinkPreviewMalformedHTML(t *testing.T) {
	// Truncated markup plus invalid UTF-8: the parser must recover without
	// panicking and must not fabricate fields that were never declared.
	page := `<html><head><meta property="og:title" content="Recovered title">` +
		`<body><div><p>never closed` + string([]byte{0xff, 0xfe}) + `</html>`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(page))
	}))
	defer ts.Close()

	got, err := fetchLinkPreview(ts.URL, linkPreviewTestOptions())
	if err != nil {
		t.Fatalf("fetchLinkPreview: %v", err)
	}
	if got.Title != "Recovered title" {
		t.Errorf("Title = %q, want %q", got.Title, "Recovered title")
	}
	if !utf8.ValidString(got.Title) {
		t.Errorf("Title is not valid UTF-8: %q", got.Title)
	}
	if got.Description != "" || got.ImageURL != "" || got.SiteName != "" {
		t.Fatalf("fabricated fields from malformed HTML: %+v", got)
	}

	// Entirely non-HTML bytes yield an empty card, not an invented one.
	binTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte{0x00, 0xff, 0xfe, 0x80, 0x01})
	}))
	defer binTS.Close()
	bin, err := fetchLinkPreview(binTS.URL, linkPreviewTestOptions())
	if err != nil {
		t.Fatalf("fetchLinkPreview(binary): %v", err)
	}
	if bin.Title != "" || bin.Description != "" || bin.ImageURL != "" || bin.SiteName != "" {
		t.Fatalf("expected empty fields for binary body, got %+v", bin)
	}
}

func TestFetchLinkPreviewRejectsPrivateAddresses(t *testing.T) {
	a := &Api{}
	for _, raw := range []string{
		"http://127.0.0.1:9/",
		"http://10.1.2.3/",
		"http://172.16.0.1/",
		"http://192.168.1.1/",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]/",
		"http://localhost:8080/",
		"http://metadata.google.internal/",
	} {
		if _, err := a.FetchLinkPreview(raw); err == nil {
			t.Errorf("FetchLinkPreview(%q) succeeded, want SSRF rejection", raw)
		}
	}

	// Even a live loopback server must be refused by the exported binding.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><head><title>Should not be fetched</title></head></html>`))
	}))
	defer ts.Close()
	if _, err := a.FetchLinkPreview(ts.URL); err == nil {
		t.Fatal("FetchLinkPreview accepted a loopback httptest.Server URL")
	}
}

func TestFetchLinkPreviewTruncatesLongFields(t *testing.T) {
	page := `<html><head><meta property="og:title" content="` +
		strings.Repeat("a", maxLinkPreviewField+200) + `"></head></html>`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(page))
	}))
	defer ts.Close()

	got, err := fetchLinkPreview(ts.URL, linkPreviewTestOptions())
	if err != nil {
		t.Fatalf("fetchLinkPreview: %v", err)
	}
	if n := len([]rune(got.Title)); n != maxLinkPreviewField {
		t.Errorf("title length = %d runes, want %d", n, maxLinkPreviewField)
	}
}

func TestFetchLinkPreviewRejectsUnsafeImageURLs(t *testing.T) {
	page := `<html><head>` +
		`<meta property="og:image" content="data:image/png;base64,AAAA">` +
		`<meta property="og:site_name" content="Example">` +
		`</head><body></body></html>`
	meta := extractLinkPreviewMeta([]byte(page), "https://example.com/page", linkPreviewFetchOptions{})
	if meta.image != "" {
		t.Errorf("accepted a data: image URL: %q", meta.image)
	}
	if meta.siteName != "Example" {
		t.Errorf("siteName = %q, want Example", meta.siteName)
	}

	privatePage := `<html><head><meta property="og:image" content="http://127.0.0.1/secret.png"></head></html>`
	meta = extractLinkPreviewMeta([]byte(privatePage), "https://example.com/page", linkPreviewFetchOptions{})
	if meta.image != "" {
		t.Errorf("accepted a private image URL: %q", meta.image)
	}
}
