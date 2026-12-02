package policy

import (
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (trip roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return trip(req)
}

func TestFetchRU(t *testing.T) {
	const prefix = `{"status":"ok","data_call_name":"country-resource-list","data":{"query_time":"2026-11-29T00:00:00","resources":{"ipv4":`
	for _, tt := range []struct {
		name string
		body string
		code int
		ok   bool
	}{
		{"canonical cover", prefix + `["2.56.25.0/24","2.56.24.0/24","2.56.24.0/24"]}}}`, http.StatusOK, true},
		{"spans private space", prefix + `["8.0.0.0/6"]}}}`, http.StatusOK, false},
		{"noncanonical", prefix + `["2.56.25.1/24"]}}}`, http.StatusOK, false},
		{"IPv6", prefix + `["2a00:1fa0::/29"]}}}`, http.StatusOK, false},
		{"empty snapshot", prefix + `[]}}}`, http.StatusOK, false},
		{"bad response", prefix, http.StatusOK, false},
		{"upstream unavailable", "", http.StatusServiceUnavailable, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if got := req.URL.Query(); req.URL.Scheme != "https" || req.URL.Host != "stat.ripe.net" ||
					got.Get("resource") != "ru" || got.Get("v4_format") != "prefix" || got.Get("time") != "2026-11-29" {
					t.Fatalf("unexpected RIPEstat URL %s", req.URL)
				}
				return &http.Response{StatusCode: tt.code, Body: io.NopCloser(strings.NewReader(tt.body)), Header: make(http.Header)}, nil
			})}
			snapshot, err := FetchRU(t.Context(), client, "2026-11-29")
			if (err == nil) != tt.ok {
				t.Fatalf("unexpected snapshot result %+v, %v", snapshot, err)
			}
			if tt.ok && (snapshot.Date != "2026-11-29" || !slices.Equal(snapshot.Prefixes, []netip.Prefix{netip.MustParsePrefix("2.56.24.0/23")})) {
				t.Fatalf("unexpected canonical snapshot %+v", snapshot)
			}
		})
	}
}
