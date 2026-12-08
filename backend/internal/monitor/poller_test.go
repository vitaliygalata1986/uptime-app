package monitor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckHTTP(t *testing.T) {
	for _, code := range []int{200, 204, 302, 500} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var redirects atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/redirected" {
					redirects.Add(1)
					w.WriteHeader(http.StatusOK)
					return
				}
				if r.Method != http.MethodGet {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Location", "/redirected")
				w.WriteHeader(code)
			}))
			defer target.Close()
			client := target.Client()
			client.CheckRedirect = pollHTTP.CheckRedirect
			endpoint, err := url.Parse(target.URL)
			if err != nil {
				t.Fatal(err)
			}
			result := checkHTTP(t.Context(), client, endpoint, time.Now())
			if result.HTTPStatus == nil || *result.HTTPStatus != code || (result.Status == "up") != (code == 200) {
				t.Fatalf("unexpected observation: %+v", result)
			}
			if redirects.Load() != 0 {
				t.Fatal("followed redirect")
			}
		})
	}
}

func TestCheckHTTPTimeoutAndPrivateAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	client := server.Client()
	client.Timeout = 30 * time.Millisecond
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	got := checkHTTP(context.Background(), client, target, time.Now())
	if got.Status != "down" || got.Reason != "timeout" {
		t.Fatalf("timeout: %+v", got)
	}
	got = checkHTTP(t.Context(), pollHTTP, target, time.Now())
	if got.Status != "blocked" || got.Reason != "non_public_address" {
		t.Fatalf("private endpoint: %+v", got)
	}
}
