package api

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	whatsmeow "github.com/polymorfa/hypermeow"
	"github.com/polymorfa/hypermeow/types"
)

// Minimal real signatures. downloadBusinessCoverImage validates magic bytes
// (not full decoding), so these fixtures exercise the exact allow-list logic.
var (
	coverPNGBytes  = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00}
	coverJPEGBytes = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x00}
	coverGIFBytes  = []byte("GIF89a\x00\x00")
	coverWEBPBytes = []byte{'R', 'I', 'F', 'F', 0, 0, 0, 0, 'W', 'E', 'B', 'P'}
)

func serveCoverBytes(t *testing.T, contentType string, body []byte) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// Non-image payloads must never produce a data URL. The binding maps the
// returned error to state "unavailable", never "ready".
func TestDownloadBusinessCoverImageRejectsNonImages(t *testing.T) {
	html := []byte("<html><body>not an image</body></html>")
	svg := []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>")

	tests := []struct {
		name        string
		contentType string
		body        []byte
	}{
		{"html with text/html", "text/html", html},
		{"html spoofed as jpeg", "image/jpeg", html},
		{"svg excluded", "image/svg+xml", svg},
		{"png header on jpeg bytes", "image/png", coverJPEGBytes},
		{"parameter bearing header", "image/png; charset=utf-8", coverPNGBytes},
		{"empty body", "image/png", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dataURL, mime, err := downloadBusinessCoverImage(serveCoverBytes(t, tt.contentType, tt.body))
			if err == nil {
				t.Fatalf("expected rejection, got ready dataURL=%q mime=%q", dataURL, mime)
			}
			if dataURL != "" || mime != "" {
				t.Fatalf("rejected payload leaked a data URL or MIME: %q %q", dataURL, mime)
			}
		})
	}
}

func TestDownloadBusinessCoverImageAcceptsKnownImages(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		body        []byte
		mime        string
	}{
		{"png", "image/png", coverPNGBytes, "image/png"},
		{"jpeg", "image/jpeg", coverJPEGBytes, "image/jpeg"},
		{"gif", "image/gif", coverGIFBytes, "image/gif"},
		{"webp", "image/webp", coverWEBPBytes, "image/webp"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dataURL, mime, err := downloadBusinessCoverImage(serveCoverBytes(t, tt.contentType, tt.body))
			if err != nil {
				t.Fatalf("unexpected rejection: %v", err)
			}
			if mime != tt.mime {
				t.Fatalf("mime = %q, want %q", mime, tt.mime)
			}
			if !strings.HasPrefix(dataURL, "data:"+tt.mime+";base64,") {
				t.Fatalf("dataURL = %q, want data:%s;base64 prefix", dataURL, tt.mime)
			}
		})
	}
}

// Unknown bytes must return "" rather than being assumed to be JPEG. This is
// the guard that keeps a non-image payload out of state "ready".
func TestCoverImageMIMEFromMagicFailsClosed(t *testing.T) {
	positive := []struct {
		name string
		body []byte
		mime string
	}{
		{"png", coverPNGBytes, "image/png"},
		{"jpeg", coverJPEGBytes, "image/jpeg"},
		{"gif", coverGIFBytes, "image/gif"},
		{"webp", coverWEBPBytes, "image/webp"},
	}
	for _, tt := range positive {
		if got := coverImageMIMEFromMagic(tt.body); got != tt.mime {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.mime)
		}
	}

	negative := []struct {
		name string
		body []byte
	}{
		{"text", []byte("<html>not an image</html>")},
		{"svg", []byte("<svg></svg>")},
		{"random", []byte{0x00, 0x01, 0x02, 0x03, 0x04, 0x05}},
		{"short", []byte{0xFF, 0xD8}},
		{"empty", nil},
	}
	for _, tt := range negative {
		if got := coverImageMIMEFromMagic(tt.body); got != "" {
			t.Errorf("%s: got %q, want empty (no JPEG default)", tt.name, got)
		}
	}
}

func TestCoverImageMIMEMatchesRejectsSVGEvenWithMatchingBytes(t *testing.T) {
	// No magic byte sequence produces image/svg+xml; the declared type alone
	// must never make an inline SVG a "ready" cover.
	if coverImageMIMEMatches("image/svg+xml", "image/png") {
		t.Fatal("image/svg+xml must never be accepted")
	}
	if !coverImageMIMEMatches("image/jpg", "image/jpeg") {
		t.Fatal("image/jpg should be accepted as the sniffed JPEG type")
	}
}

// businessCoverFake implements only the narrow businessCoverClient seam: no
// whatsmeow client, network or database. It records the params passed to the
// picture query so tests can prove no ExistingID suppression is used.
type businessCoverFake struct {
	profile    *types.BusinessProfile
	profileErr error
	pic        *types.ProfilePictureInfo
	picErr     error

	profileCalls  int
	picCalls      int
	gotProfileJID types.JID
	gotPicJID     types.JID
	gotParams     *whatsmeow.GetProfilePictureParams
}

func (f *businessCoverFake) GetBusinessProfile(_ context.Context, jid types.JID) (*types.BusinessProfile, error) {
	f.profileCalls++
	f.gotProfileJID = jid
	if f.profileErr != nil {
		return nil, f.profileErr
	}
	return f.profile, nil
}

func (f *businessCoverFake) GetProfilePictureInfo(_ context.Context, jid types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
	f.picCalls++
	f.gotPicJID = jid
	f.gotParams = params
	if f.picErr != nil {
		return nil, f.picErr
	}
	return f.pic, nil
}

var coverSelfJID = types.JID{User: "123456789012345", Server: types.DefaultUserServer}

func resolveCoverWithFake(f *businessCoverFake) BusinessCoverPhotoResult {
	return resolveBusinessCoverPhoto(context.Background(), f, coverSelfJID, coverSelfJID)
}

// The resolver must ask for a fresh picture: passing ExistingID would make
// HyperMeow skip the server query and return nil for an unchanged cover.
func assertNoExistingID(t *testing.T, f *businessCoverFake) {
	t.Helper()
	if f.picCalls == 0 {
		t.Fatal("GetProfilePictureInfo was not called")
	}
	if f.gotParams != nil && f.gotParams.ExistingID != "" {
		t.Fatalf("ExistingID = %q, want no suppression", f.gotParams.ExistingID)
	}
}

func TestResolveBusinessCoverPhotoMatchingIDIsReady(t *testing.T) {
	t.Parallel()
	const coverID = "cover-id-matching"
	picURL := serveCoverBytes(t, "image/png", coverPNGBytes)
	fake := &businessCoverFake{
		profile: &types.BusinessProfile{CoverPhotoID: coverID},
		pic:     &types.ProfilePictureInfo{ID: coverID, URL: picURL, Type: "image"},
	}

	got := resolveCoverWithFake(fake)

	if got.State != "ready" {
		t.Fatalf("State = %q, want ready", got.State)
	}
	wantURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(coverPNGBytes)
	if got.DataURL != wantURL {
		t.Fatalf("DataURL = %q, want real bytes %q", got.DataURL, wantURL)
	}
	if got.MIMEType != "image/png" {
		t.Fatalf("MIMEType = %q, want image/png", got.MIMEType)
	}
	assertNoExistingID(t, fake)
}

func TestResolveBusinessCoverPhotoDifferentIDIsUnavailable(t *testing.T) {
	t.Parallel()
	picURL := serveCoverBytes(t, "image/png", coverPNGBytes)
	fake := &businessCoverFake{
		profile: &types.BusinessProfile{CoverPhotoID: "cover-id"},
		pic:     &types.ProfilePictureInfo{ID: "avatar-id", URL: picURL},
	}

	got := resolveCoverWithFake(fake)

	if got.State != "unavailable" {
		t.Fatalf("State = %q, want unavailable (avatar must not be a cover)", got.State)
	}
	if got.DataURL != "" || got.MIMEType != "" {
		t.Fatalf("avatar leaked into result: dataURL=%q mime=%q", got.DataURL, got.MIMEType)
	}
	assertNoExistingID(t, fake)
}

func TestResolveBusinessCoverPhotoNilPictureIsUnavailable(t *testing.T) {
	t.Parallel()
	fake := &businessCoverFake{
		profile: &types.BusinessProfile{CoverPhotoID: "cover-id"},
		pic:     nil,
	}

	got := resolveCoverWithFake(fake)

	if got.State != "unavailable" {
		t.Fatalf("State = %q, want unavailable", got.State)
	}
	if got.DataURL != "" {
		t.Fatalf("DataURL = %q, want empty", got.DataURL)
	}
	assertNoExistingID(t, fake)
}

func TestResolveBusinessCoverPhotoFetchErrorIsUnavailable(t *testing.T) {
	t.Parallel()
	fake := &businessCoverFake{
		profile: &types.BusinessProfile{CoverPhotoID: "cover-id"},
		picErr:  errors.New("offline picture fetch failure"),
	}

	got := resolveCoverWithFake(fake)

	if got.State != "unavailable" {
		t.Fatalf("State = %q, want unavailable", got.State)
	}
	if got.DataURL != "" {
		t.Fatalf("DataURL = %q, want empty", got.DataURL)
	}
	assertNoExistingID(t, fake)

	t.Run("profile fetch error", func(t *testing.T) {
		profileFake := &businessCoverFake{profileErr: errors.New("offline profile fetch failure")}
		got := resolveCoverWithFake(profileFake)
		if got.State != "unavailable" {
			t.Fatalf("State = %q, want unavailable", got.State)
		}
		if profileFake.picCalls != 0 {
			t.Fatalf("picture queried %d times after profile failure, want 0", profileFake.picCalls)
		}
	})
}

func TestResolveBusinessCoverPhotoEmptyCoverIDIsNotSet(t *testing.T) {
	t.Parallel()
	fake := &businessCoverFake{
		profile: &types.BusinessProfile{CoverPhotoID: "   \t "},
		pic:     &types.ProfilePictureInfo{ID: "avatar-id", URL: "http://example.invalid/avatar"},
	}

	got := resolveCoverWithFake(fake)

	if got.State != "not_set" {
		t.Fatalf("State = %q, want not_set", got.State)
	}
	if got.DataURL != "" {
		t.Fatalf("DataURL = %q, want empty", got.DataURL)
	}
	if fake.picCalls != 0 {
		t.Fatalf("picture queried %d times for empty cover ID, want 0", fake.picCalls)
	}
}

func TestResolveBusinessCoverPhotoDoesNotSuppressWithExistingID(t *testing.T) {
	t.Parallel()
	const coverID = "cover-id-fresh-query"
	picURL := serveCoverBytes(t, "image/png", coverPNGBytes)
	fake := &businessCoverFake{
		profile: &types.BusinessProfile{CoverPhotoID: coverID},
		pic:     &types.ProfilePictureInfo{ID: coverID, URL: picURL},
	}

	got := resolveCoverWithFake(fake)

	if got.State != "ready" {
		t.Fatalf("State = %q, want ready after a fresh query", got.State)
	}
	if fake.picCalls != 1 {
		t.Fatalf("picture query calls = %d, want 1", fake.picCalls)
	}
	if fake.gotParams != nil {
		t.Fatalf("picture query params = %+v, want nil (no ExistingID suppression)", fake.gotParams)
	}
	if fake.gotPicJID != coverSelfJID {
		t.Fatalf("queried JID = %v, want %v", fake.gotPicJID, coverSelfJID)
	}
	assertNoExistingID(t, fake)
}
