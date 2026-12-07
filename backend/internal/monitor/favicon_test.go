package monitor

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

type faviconTransport func(*http.Request) (*http.Response, error)

// RoundTrip builds a fixture response for a favicon discovery request.
func (transport faviconTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestDiscoverFavicon(t *testing.T) {
	var icon bytes.Buffer
	if err := png.Encode(&icon, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		document string
		location string
		wantPNG  bool
	}{
		{
			name: "prefer declared PNG and resolve relative paths",
			document: `<head><link rel="icon" href="ignored.ico">
				<link rel="shortcut icon" type="image/png" href="site.png"><base href="/assets/"></head>`,
			location: "/assets/site.png",
			wantPNG:  true,
		},
		{
			name:     "recognize a PNG without a declared type",
			document: `<head><link rel="icon" href="icon"></head>`,
			location: "/pages/icon",
			wantPNG:  true,
		},
		{
			name:     "try the conventional PNG when a declared file is invalid",
			document: `<head><link rel="icon" href="/broken.png"></head>`,
			location: "/favicon.png",
			wantPNG:  true,
		},
		{
			name:     "invalid image data leaves the default icon",
			document: `<head><link rel="icon" href="/broken.png"></head>`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: faviconTransport(func(req *http.Request) (*http.Response, error) {
				body := "not a PNG"
				switch req.URL.Path {
				case "/pages/site":
					body = tc.document
				case tc.location:
					body = icon.String()
				case "/pages/ignored.ico":
					t.Error("a declared PNG should be tried before an untyped icon")
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    req,
				}, nil
			})}
			got := discoverFavicon(t.Context(), client, "https://example.com/pages/site")
			if tc.wantPNG && !bytes.Equal(got, icon.Bytes()) {
				t.Fatal("expected the site's PNG")
			}
			if !tc.wantPNG && len(got) != 0 {
				t.Fatal("invalid image returned as a PNG")
			}
		})
	}
}
