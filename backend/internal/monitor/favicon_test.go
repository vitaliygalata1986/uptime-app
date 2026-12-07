package monitor

import (
	"bytes"
	"encoding/binary"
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
	ico := make([]byte, 22, 22+icon.Len())
	ico[2], ico[4], ico[6], ico[7] = 1, 1, 16, 16
	binary.LittleEndian.PutUint32(ico[14:], uint32(icon.Len()))
	binary.LittleEndian.PutUint32(ico[18:], 22)
	ico = append(ico, icon.Bytes()...)
	for _, tc := range []struct {
		name     string
		document string
		location string
		wantPNG  bool
		icoPath  string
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
		{
			name:     "use a declared ICO when there is no PNG",
			document: `<head><link rel="shortcut icon" type="image/x-icon" href="/site.ico"></head>`,
			icoPath:  "/site.ico",
		},
		{
			name:     "prefer a PNG touch icon over ICO",
			document: `<head><link rel="icon" href="/site.ico"><link rel="apple-touch-icon" href="/touch.png"></head>`,
			location: "/touch.png",
			wantPNG:  true,
			icoPath:  "/site.ico",
		},
		{
			name:    "try the conventional ICO when no icon is declared",
			icoPath: "/favicon.ico",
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
				case tc.icoPath:
					body = string(ico)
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
			if !tc.wantPNG && tc.icoPath != "" && !bytes.Equal(got, ico) {
				t.Fatal("expected the site's ICO")
			}
			if !tc.wantPNG && tc.icoPath == "" && len(got) != 0 {
				t.Fatal("invalid image returned as a favicon")
			}
		})
	}
}
