package monitor

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const (
	faviconTimeout = 5 * time.Second
	maxIconLinks   = 4
	maxIconBytes   = 256 << 10
	maxIconSide    = 512
	maxHTMLBytes   = 256 << 10
)

var (
	faviconSlots = make(chan struct{}, 32)
	faviconHTTP  = &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DialContext:            dialPublicHTTP,
			MaxResponseHeaderBytes: 32 << 10,
			MaxIdleConns:           32,
			IdleConnTimeout:        30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			req.Header.Del("Referer")
			if len(via) > 3 || !isFaviconURL(req.URL) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
)

func (s *Service) favicon(ctx context.Context, userID, id uint64) ([]byte, error) {
	target, err := s.Store.MonitorURL(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, faviconTimeout)
	defer cancel()
	select {
	case faviconSlots <- struct{}{}:
		defer func() { <-faviconSlots }()
	case <-ctx.Done():
		return nil, nil
	}
	return discoverFavicon(ctx, faviconHTTP, target), nil
}

func discoverFavicon(ctx context.Context, client *http.Client, target string) []byte {
	page, err := url.Parse(target)
	if err != nil || !isFaviconURL(page) {
		return nil
	}
	document, location := getFaviconResource(
		ctx,
		client,
		page,
		maxHTMLBytes,
	)
	if location != nil {
		page = location
	}
	links := faviconLinks(document, page)
	rootPNG := page.ResolveReference(&url.URL{Path: "/favicon.png"})
	rootICO := page.ResolveReference(&url.URL{Path: "/favicon.ico"})
	links = append(links, rootPNG, rootICO)
	seen := make(map[string]bool, len(links))
	var ico []byte
	for _, link := range links {
		if link == rootICO && ico != nil {
			break
		}
		href := link.String()
		if seen[href] || ctx.Err() != nil {
			continue
		}
		seen[href] = true
		// Read one extra byte to distinguish a complete icon from an oversized response.
		data, _ := getFaviconResource(
			ctx,
			client,
			link,
			maxIconBytes+1,
		)
		if len(data) > maxIconBytes {
			continue
		}
		switch http.DetectContentType(data) {
		case "image/png":
			if isPNGIcon(data) {
				return data
			}
		case "image/x-icon":
			if ico == nil {
				ico = data
			}
		}
	}
	return ico
}

func getFaviconResource(ctx context.Context, client *http.Client, target *url.URL, limit int64) ([]byte, *url.URL) {
	if !isFaviconURL(target) {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, nil
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, res.Request.URL
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit))
	if err != nil {
		return nil, res.Request.URL
	}
	return data, res.Request.URL
}

func faviconLinks(document []byte, page *url.URL) []*url.URL {
	tokenizer := html.NewTokenizer(bytes.NewReader(document))
	declaredPNG := make([]string, 0, maxIconLinks)
	otherIcons := make([]string, 0, maxIconLinks)
	touchIcons := make([]string, 0, maxIconLinks)
	base := page
scanHead:
	for {
		switch tokenizer.Next() {
		case html.ErrorToken:
			break scanHead
		case html.EndTagToken:
			name, _ := tokenizer.TagName()
			if string(name) == "head" {
				break scanHead
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			tag := tokenizer.Token()
			if tag.Data == "body" {
				break scanHead
			}
			if tag.Data != "base" && tag.Data != "link" {
				continue
			}
			var href, rel, mediaType string
			for _, attr := range tag.Attr {
				switch attr.Key {
				case "href":
					href = strings.TrimSpace(attr.Val)
				case "rel":
					rel = strings.ToLower(attr.Val)
				case "type":
					mediaType = strings.ToLower(strings.TrimSpace(attr.Val))
				}
			}
			if href == "" {
				continue
			}
			if tag.Data == "base" {
				if base == page {
					if resolved, err := page.Parse(href); err == nil && isFaviconURL(resolved) {
						base = resolved
					}
				}
				continue
			}
			relations := strings.Fields(rel)
			switch {
			case slices.Contains(relations, "icon"):
				switch mediaType {
				case "image/png":
					if len(declaredPNG) < maxIconLinks {
						declaredPNG = append(declaredPNG, href)
					}
				case "", "image/x-icon", "image/vnd.microsoft.icon":
					if len(otherIcons) < maxIconLinks {
						otherIcons = append(otherIcons, href)
					}
				}
			case rel == "apple-touch-icon" || rel == "apple-touch-icon-precomposed":
				if len(touchIcons) < maxIconLinks {
					touchIcons = append(touchIcons, href)
				}
			}
		}
	}
	links := make([]*url.URL, 0, maxIconLinks)
	for _, href := range slices.Concat(declaredPNG, otherIcons, touchIcons) {
		link, err := base.Parse(href)
		if err != nil || !isFaviconURL(link) {
			continue
		}
		link.Fragment = ""
		links = append(links, link)
		if len(links) == maxIconLinks {
			break
		}
	}
	return links
}

func isPNGIcon(data []byte) bool {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > maxIconSide || cfg.Height > maxIconSide {
		return false
	}
	_, err = png.Decode(bytes.NewReader(data))
	return err == nil
}

func isFaviconURL(u *url.URL) bool {
	if u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return false
	}
	switch u.Scheme {
	case "http":
		return u.Port() == "" || u.Port() == "80"
	case "https":
		return u.Port() == "" || u.Port() == "443"
	default:
		return false
	}
}

func dialPublicHTTP(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: time.Second}
	lastErr := errNonPublicAddress
	for _, ip := range ips {
		if !isPublicHTTPIP(ip) {
			continue
		}
		// Dial the checked address directly so the hostname is resolved only once per connection.
		var conn net.Conn
		conn, lastErr = dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if lastErr == nil {
			return conn, nil
		}
	}
	return nil, lastErr
}

var errNonPublicAddress = errors.New("target has no public address")

var (
	publicIPv6 = netip.MustParsePrefix("2000::/3")
	// IsGlobalUnicast still permits several IANA special-purpose networks.
	specialIPRanges = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001::/23"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2002::/16"),
		netip.MustParsePrefix("3fff::/20"),
	}
)

func isPublicHTTPIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && !publicIPv6.Contains(ip) {
		return false
	}
	for _, prefix := range specialIPRanges {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}
