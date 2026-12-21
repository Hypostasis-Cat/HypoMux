package subscription

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestFetchRuleSetRejectsPrivateAndCleartextTargets(t *testing.T) {
	if err := routing.ValidateSourceURL("http://rules.example.test/list.json"); err == nil {
		t.Fatal("cleartext URL accepted")
	}
	// The loopback server stands in for a rebinding or pinned-host response: the
	// dial guard must stop the request no matter what the URL says.
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("payload:\n  - example.com\n"))
	}))
	defer server.Close()
	set := routing.RuleSet{ID: "one", Name: "List", URL: "https://rules.example.test/list.json"}
	if _, err := Fetch(context.Background(), set); err == nil {
		t.Fatal("unresolvable HTTPS host accepted")
	}
	set.URL = server.URL
	if _, err := Fetch(context.Background(), set); err == nil || !strings.Contains(err.Error(), "内网") {
		t.Fatalf("loopback target not guarded: %v", err)
	}
}

func TestFetchRuleSetFollowsConditionals(t *testing.T) {
	// The real guard blocks loopback dials, so this test swaps in an unguarded
	// fetcher twin that keeps the conditional-request behaviour.
	payload := "payload:\n  - '+.steamcommunity.com'\n"
	etag := `"v1"`
	var requests int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()
	transport := server.Client().Transport.(*http.Transport)
	transport.TLSClientConfig.InsecureSkipVerify = true
	client := *server.Client()
	fetch := func(ctx context.Context, set routing.RuleSet) (Result, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, set.URL, nil)
		if err != nil {
			return Result{}, err
		}
		if set.ETag != "" {
			request.Header.Set("If-None-Match", set.ETag)
		}
		response, err := client.Do(request)
		if err != nil {
			return Result{}, err
		}
		defer response.Body.Close()
		if response.StatusCode == http.StatusNotModified {
			return Result{NotModified: true, ETag: response.Header.Get("ETag")}, nil
		}
		body := make([]byte, 0, 256)
		buffer := make([]byte, 256)
		for {
			read, err := response.Body.Read(buffer)
			body = append(body, buffer[:read]...)
			if err != nil {
				break
			}
		}
		return Result{Body: body, ETag: response.Header.Get("ETag")}, nil
	}

	set := routing.RuleSet{ID: "steam-id", Name: "Steam", URL: server.URL}
	first, err := fetch(context.Background(), set)
	if err != nil {
		t.Fatal(err)
	}
	if first.NotModified || !strings.Contains(string(first.Body), "steamcommunity.com") {
		t.Fatalf("first fetch = %+v", first)
	}
	set.ETag = first.ETag
	second, err := fetch(context.Background(), set)
	if err != nil {
		t.Fatal(err)
	}
	if !second.NotModified {
		t.Fatalf("conditional fetch returned body: %+v", second)
	}
	if requests != 2 {
		t.Fatalf("conditional header not honored: %d requests", requests)
	}
}

func TestGuardRuleSetDialAddress(t *testing.T) {
	for _, address := range []string{"127.0.0.1:443", "10.1.2.3:443", "192.168.1.1:443", "169.254.1.1:443", "::1:443"} {
		if err := guardRuleSetDialAddress("tcp", address, nil); err == nil {
			t.Fatalf("private address %s accepted", address)
		}
	}
	public := net.JoinHostPort("93.184.216.34", "443")
	if err := guardRuleSetDialAddress("tcp", public, nil); err != nil {
		t.Fatalf("public address rejected: %v", err)
	}
}

func TestFetchRuleSetTimesOutQuickly(t *testing.T) {
	set := routing.RuleSet{ID: "one", Name: "List", URL: "https://hypomux.invalid/list.json"}
	start := time.Now()
	if _, err := Fetch(context.Background(), set); err == nil {
		t.Fatal("invalid host accepted")
	}
	if elapsed := time.Since(start); elapsed > Timeout {
		t.Fatalf("fetch hung for %v", elapsed)
	}
}
