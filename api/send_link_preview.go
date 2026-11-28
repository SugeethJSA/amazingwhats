package api

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"golang.org/x/net/html"
)

// SendLinkPreview is the metadata parsed from a web page for the composer's
// link-preview card. Every field is empty when the source page does not supply
// it: the preview never invents a title, description, image or site name.
type SendLinkPreview struct {
	URL         string `json:"url"`
	Title       string `json:"title"`
	Description string `json:"description"`
	ImageURL    string `json:"image_url"`
	SiteName    string `json:"site_name"`
}

const (
	linkPreviewTimeout      = 10 * time.Second
	maxLinkPreviewBytes     = 1 << 20 // 1 MiB is plenty for <head> metadata
	maxLinkPreviewField     = 500     // runes, not bytes
	maxLinkPreviewRedirects = 5
	linkPreviewUserAgent    = "Mozilla/5.0 (compatible; AmazingWA-LinkPreview/1.0)"
)

// linkPreviewFetchOptions is internal. allowPrivate is set ONLY by offline
// tests that fetch from an httptest.Server (which listens on loopback). The
// exported binding always uses the zero value, so production keeps the strict
// public-address guard.
type linkPreviewFetchOptions struct {
	allowPrivate bool
}

// FetchLinkPreview fetches rawURL and extracts its OpenGraph/Twitter/HTML
// metadata for the composer preview card. It is exported as a Wails binding
// on Api. Failures are returned as explicit errors; a page with no usable
// metadata returns a struct of honest empty fields rather than fake content.
func (a *Api) FetchLinkPreview(rawURL string) (SendLinkPreview, error) {
	return fetchLinkPreview(rawURL, linkPreviewFetchOptions{})
}

func fetchLinkPreview(rawURL string, opts linkPreviewFetchOptions) (SendLinkPreview, error) {
	parsed, err := parseLinkPreviewURL(rawURL)
	if err != nil {
		return SendLinkPreview{}, err
	}
	if !opts.allowPrivate {
		if err := rejectPrivateLinkPreviewURL(parsed); err != nil {
			return SendLinkPreview{}, err
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), linkPreviewTimeout)
	defer cancel()

	// Clone the sane defaults, then disable the env proxy on purpose: a proxy
	// would make the connection to the proxy public while letting the proxy
	// reach internal addresses on our behalf, defeating the SSRF guard below.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if opts.allowPrivate {
		transport.DialContext = (&net.Dialer{Timeout: linkPreviewTimeout}).DialContext
	} else {
		transport.DialContext = publicLinkPreviewDialContext
	}

	client := &http.Client{
		Timeout:   linkPreviewTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxLinkPreviewRedirects {
				return fmt.Errorf("too many redirects")
			}
			if opts.allowPrivate {
				return nil
			}
			return rejectPrivateLinkPreviewURL(req.URL)
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return SendLinkPreview{}, fmt.Errorf("invalid request for %q: %w", parsed.Host, err)
	}
	req.Header.Set("User-Agent", linkPreviewUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")

	resp, err := client.Do(req)
	if err != nil {
		return SendLinkPreview{}, fmt.Errorf("could not fetch %q: %w", parsed.Host, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= 300 {
		return SendLinkPreview{}, fmt.Errorf("fetch %q returned HTTP %d", parsed.Host, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxLinkPreviewBytes+1))
	if err != nil {
		return SendLinkPreview{}, fmt.Errorf("could not read %q: %w", parsed.Host, err)
	}
	if len(body) > maxLinkPreviewBytes {
		return SendLinkPreview{}, fmt.Errorf("response from %q exceeds %d bytes", parsed.Host, maxLinkPreviewBytes)
	}

	// The final URL (after any redirects) is the honest source of the card.
	pageURL := parsed.String()
	if resp.Request != nil && resp.Request.URL != nil {
		pageURL = resp.Request.URL.String()
	}
	meta := extractLinkPreviewMeta(body, pageURL, opts)
	return SendLinkPreview{
		URL:         pageURL,
		Title:       meta.title,
		Description: meta.description,
		ImageURL:    meta.image,
		SiteName:    meta.siteName,
	}, nil
}

// parseLinkPreviewURL only accepts explicit http(s) URLs with a host and no
// embedded credentials. No scheme is guessed: an error is better than a
// fabricated or surprising target.
func parseLinkPreviewURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported URL scheme %q (only http and https are allowed)", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("URL has no host")
	}
	if u.User != nil {
		return nil, fmt.Errorf("URL contains embedded credentials")
	}
	return u, nil
}

// rejectPrivateLinkPreviewURL is the URL-level half of the SSRF guard. Host
// names are fully resolved and re-checked in publicLinkPreviewDialContext.
func rejectPrivateLinkPreviewURL(u *url.URL) error {
	if u == nil {
		return fmt.Errorf("missing URL")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return fmt.Errorf("URL has no host")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return fmt.Errorf("host %q is not public", host)
	}
	if ip := net.ParseIP(host); ip != nil && !isPublicLinkPreviewIP(ip) {
		return fmt.Errorf("address %s is not public", ip)
	}
	return nil
}

// publicLinkPreviewDialContext resolves the host, refuses every non-public
// address, and dials a vetted IP directly so DNS rebinding cannot swap in a
// private address after the check.
func publicLinkPreviewDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve %q: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no addresses for %q", host)
	}
	var dialer net.Dialer
	var lastErr error
	for _, candidate := range ips {
		if !isPublicLinkPreviewIP(candidate.IP) {
			lastErr = fmt.Errorf("address %s for %q is not public", candidate.IP, host)
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no public address for %q", host)
	}
	return nil, lastErr
}

func isPublicLinkPreviewIP(ip net.IP) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsPrivate() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		// 0/8, CGNAT 100.64/10, IETF 192.0.0/24, benchmarking 198.18/15,
		// documentation 198.51.100/24 and 203.0.113/24, plus multicast/reserved.
		if v4[0] == 0 || (v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127) ||
			(v4[0] == 192 && v4[1] == 0 && v4[2] == 0) ||
			(v4[0] == 198 && (v4[1] == 18 || v4[1] == 19)) ||
			(v4[0] == 198 && v4[1] == 51 && v4[2] == 100) ||
			(v4[0] == 203 && v4[1] == 0 && v4[2] == 113) {
			return false
		}
		return v4[0] < 224
	}
	if len(ip) == net.IPv6len {
		// Documentation 2001:db8::/32 and NAT64 64:ff9b::/96 (which can embed
		// a private IPv4 address) are not routable public destinations here.
		if ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x0d && ip[3] == 0xb8 {
			return false
		}
		if ip[0] == 0x00 && ip[1] == 0x00 && ip[2] == 0x00 && ip[3] == 0x00 &&
			ip[4] == 0x00 && ip[5] == 0x00 && ip[6] == 0x00 && ip[7] == 0x00 &&
			ip[8] == 0x00 && ip[9] == 0x00 && ip[10] == 0xff && ip[11] == 0xff {
			return false
		}
	}
	return true
}

const (
	metaRankHTMLTag   = 1
	metaRankTwitter   = 2
	metaRankOpenGraph = 3
)

type linkPreviewMeta struct {
	title, description, image, siteName             string
	titleRank, descriptionRank, imageRank, siteRank int
}

func (m *linkPreviewMeta) set(field, value string, rank int) {
	value = cleanLinkPreviewField(value)
	if value == "" {
		return
	}
	switch field {
	case "title":
		if rank <= m.titleRank {
			return
		}
		m.titleRank, m.title = rank, value
	case "description":
		if rank <= m.descriptionRank {
			return
		}
		m.descriptionRank, m.description = rank, value
	case "image":
		if rank <= m.imageRank {
			return
		}
		m.imageRank, m.image = rank, value
	case "siteName":
		if rank <= m.siteRank {
			return
		}
		m.siteRank, m.siteName = rank, value
	}
}

// extractLinkPreviewMeta parses OpenGraph/Twitter <meta> tags and <title>
// using a real HTML5 parser, so entity decoding and malformed markup are
// handled without regexes. OpenGraph wins over Twitter, which wins over the
// plain HTML title.
func extractLinkPreviewMeta(body []byte, pageURL string, opts linkPreviewFetchOptions) linkPreviewMeta {
	var meta linkPreviewMeta
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return meta
	}
	base, baseErr := url.Parse(pageURL)
	if baseErr != nil {
		base = nil
	}

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch strings.ToLower(n.Data) {
			case "meta":
				key := strings.ToLower(strings.TrimSpace(
					firstNonEmpty(htmlAttr(n, "property"), htmlAttr(n, "name")),
				))
				content := htmlAttr(n, "content")
				if content != "" {
					switch key {
					case "og:title":
						meta.set("title", content, metaRankOpenGraph)
					case "og:description":
						meta.set("description", content, metaRankOpenGraph)
					case "og:image", "og:image:url":
						meta.set("image", content, metaRankOpenGraph)
					case "og:site_name":
						meta.set("siteName", content, metaRankOpenGraph)
					case "twitter:title":
						meta.set("title", content, metaRankTwitter)
					case "twitter:description":
						meta.set("description", content, metaRankTwitter)
					case "twitter:image", "twitter:image:src":
						meta.set("image", content, metaRankTwitter)
					case "twitter:site":
						meta.set("siteName", content, metaRankTwitter)
					}
				}
			case "title":
				if meta.titleRank < metaRankHTMLTag {
					meta.set("title", textOfNode(n), metaRankHTMLTag)
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)

	// Resolve a relative image against the page URL, and never emit a
	// non-http(s) or non-public image URL (e.g. data: or file:).
	if meta.image != "" && base != nil {
		resolved, err := base.Parse(meta.image)
		if err != nil || (resolved.Scheme != "http" && resolved.Scheme != "https") || resolved.Hostname() == "" {
			meta.image = ""
		} else if !opts.allowPrivate && rejectPrivateLinkPreviewURL(resolved) != nil {
			meta.image = ""
		} else {
			meta.image = resolved.String()
		}
	}
	return meta
}

func htmlAttr(n *html.Node, name string) string {
	for _, attr := range n.Attr {
		if strings.EqualFold(attr.Key, name) {
			return attr.Val
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func textOfNode(n *html.Node) string {
	var out strings.Builder
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.TextNode {
			out.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(n)
	return out.String()
}

// cleanLinkPreviewField normalises untrusted metadata: drops invalid UTF-8
// and control characters, collapses whitespace and bounds the field by runes
// so one hostile page cannot flood the IPC payload.
func cleanLinkPreviewField(value string) string {
	value = strings.ToValidUTF8(value, "")
	value = strings.Map(func(r rune) rune {
		if r == 0 || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	value = strings.TrimSpace(strings.Join(strings.Fields(value), " "))
	runes := []rune(value)
	if len(runes) > maxLinkPreviewField {
		return string(runes[:maxLinkPreviewField])
	}
	return value
}
