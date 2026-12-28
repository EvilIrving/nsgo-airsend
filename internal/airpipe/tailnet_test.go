package airpipe

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestParseTailnetStatus(t *testing.T) {
	const raw = `{
		"Self": {"TailscaleIPs": ["100.64.0.1", "fd7a:115c:a1e0::1"]},
		"Peer": {
			"a": {"Online": true, "TailscaleIPs": ["100.70.114.113", "fd7a:115c:a1e0::e835:7272"]},
			"b": {"Online": false, "TailscaleIPs": ["100.66.1.2"]},
			"c": {"Online": true, "TailscaleIPs": ["192.168.3.5", "100.65.2.3", "100.70.114.113"]},
			"d": null
		}
	}`
	got, ok := parseTailnetStatus(strings.NewReader(raw))
	if !ok {
		t.Fatal("parseTailnetStatus failed")
	}
	// JSON null decodes to zero-value struct; only online CGNAT peers must be returned, deduped and sorted.
	want := []string{"100.65.2.3", "100.70.114.113"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, ok := parseTailnetStatus(strings.NewReader("not json")); ok {
		t.Fatal("invalid JSON must not succeed")
	}
}

func TestFetchTailnetPeersLocalAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/localapi/v0/status" {
			http.NotFound(w, r)
			return
		}
		if r.Host != localAPIHost {
			http.Error(w, "invalid localapi request", http.StatusForbidden)
			return
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "tailscale" || pass != "secret-token" {
			http.Error(w, "auth required", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Peer":{"k":{"Online":true,"TailscaleIPs":["100.70.114.113"]}}}`))
	}))
	defer srv.Close()

	target := localAPITarget{network: "tcp", address: strings.TrimPrefix(srv.URL, "http://"), token: "secret-token"}
	got, ok := fetchTailnetPeers(context.Background(), target)
	if !ok || !reflect.DeepEqual(got, []string{"100.70.114.113"}) {
		t.Fatalf("got %v ok=%v", got, ok)
	}
	bad := localAPITarget{network: "tcp", address: strings.TrimPrefix(srv.URL, "http://"), token: "wrong"}
	if _, ok := fetchTailnetPeers(context.Background(), bad); ok {
		t.Fatal("wrong token must fail")
	}
}
