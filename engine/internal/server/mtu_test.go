package server

import (
	"context"
	"io"
	"strings"
	"testing"
)

func TestMTURejectsUnprivilegedRunningAndInvalidRequests(t *testing.T) {
	for _, test := range []struct {
		name              string
		elevated, running bool
		want              string
	}{
		{"unprivileged", false, false, "elevation_required"},
		{"running", true, true, "engine_running"},
		{"invalid", true, false, "invalid_params"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := New(strings.NewReader(""), io.Discard, Metadata{})
			s.identity.Elevated = test.elevated
			if test.running {
				startTUNPoolForLifecycleTest(t, s)
				defer s.stopProxy("stop")
			}
			response, shutdown := s.handle(context.Background(), []byte(`{"protocol":1,"id":"mtu","method":"mtu.set","params":{"value":1}}`))
			if shutdown || response.Error == nil || response.Error.Code != test.want {
				t.Fatalf("unexpected response: %+v", response)
			}
		})
	}
}
