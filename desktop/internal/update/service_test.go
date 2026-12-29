package update

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func testDigest(payload string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
}

func readyService(t *testing.T, quit func()) *Service {
	t.Helper()
	var handoff Handoff
	if quit != nil {
		handoff = func(_ context.Context, launch func() error) error {
			if err := launch(); err != nil {
				return err
			}
			quit()
			return nil
		}
	}
	s := New(nil, handoff)
	t.Cleanup(s.Close)
	path := filepath.Join(t.TempDir(), "installer.exe")
	if err := os.WriteFile(path, []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	s.offer = &offer{s.currentChannel(), testRelease("65535.0.0", []byte("payload"))}
	s.ready = &artifact{offer: *s.offer, path: path, id: "artifact"}
	return s
}

// Both sources use a locally signed manifest. No test contacts a release host
// or runs the downloaded fixture.
func signedSource(t *testing.T, s *Service, payload []byte, fetch func(*http.Request) *http.Response) {
	t.Helper()
	body, signature := signedManifestJSON(t, testManifest("65535.0.1", payload))
	s.manifestPublicKey = testManifestPublicKey()
	s.verifyInstaller = func(string) error { return nil }
	s.client = clientFor(func(req *http.Request) *http.Response {
		switch {
		case strings.HasSuffix(req.URL.Path, "latest.json.sig"):
			return bytesResponse(req, http.StatusOK, signature)
		case strings.HasSuffix(req.URL.Path, "latest.json"):
			return stringResponse(req, http.StatusOK, body)
		default:
			return fetch(req)
		}
	})
}

func TestOnlyCurrentSignedOfferMayDownloadAndInstall(t *testing.T) {
	var version atomic.Uint64
	var requests atomic.Int32
	payload := []byte("test release")
	var launches int
	s := New(func() (string, uint64) { return "stable", version.Load() }, func(_ context.Context, launch func() error) error { return launch() })
	t.Cleanup(s.Close)
	signedSource(t, s, payload, func(r *http.Request) *http.Response {
		requests.Add(1)
		return bytesResponse(r, http.StatusOK, payload)
	})
	s.launchInstaller = func(path string, pid int, digest string, _ uint32) error {
		launches++
		if pid != os.Getpid() || verifyDigest(path, digest) != nil {
			t.Fatal("wrong installer")
		}
		return nil
	}
	release := testRelease("65535.0.1", payload)
	if _, err := s.Download(t.Context(), release); !errors.Is(err, ErrStale) {
		t.Fatalf("unchecked offer: %v", err)
	}
	checked, err := s.Check()
	if err != nil || !checked.Available {
		t.Fatal(checked, err)
	}
	checked.Release.InstallerURLs[0] = "https://untrusted.invalid/fixture"
	if _, err = s.Download(t.Context(), checked.Release); !errors.Is(err, ErrStale) {
		t.Fatal("caller changed a mirror")
	}
	modified := release
	modified.InstallerDigest = testDigest("changed")
	if _, err = s.Download(t.Context(), modified); !errors.Is(err, ErrStale) || requests.Load() != 0 {
		t.Fatal("untrusted download", err, requests.Load())
	}
	id, err := s.Download(t.Context(), release)
	if err != nil || id == "" || strings.ContainsAny(id, "/\\") || s.ready == nil || id == s.ready.path {
		t.Fatalf("unusable credential %q %v", id, err)
	}
	if got, err := s.Download(t.Context(), release); err != nil || got != id || requests.Load() != 1 {
		t.Fatalf("reconnect redownloaded: %q %v", got, err)
	}
	if err := s.Install(t.Context(), s.ready.path, 45); !errors.Is(err, ErrStale) {
		t.Fatal("accepted a path", err)
	}
	// Preview then stable between two calls. The value alone is identical.
	version.Add(2)
	if err := s.Install(t.Context(), id, 45); !errors.Is(err, ErrStale) || launches != 0 {
		t.Fatal("reused stale installer", err)
	}
	old := s.ready.path
	if _, err = s.Check(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old installer retained", err)
	}
	id2, err := s.Download(t.Context(), release)
	if err != nil || id == id2 {
		t.Fatal(id2, err)
	}
	path := s.ready.path
	t.Cleanup(func() { _ = os.Remove(path); _ = os.Remove(filepath.Dir(path)) })
	if err = s.Install(t.Context(), id2, 45); err != nil || launches != 1 {
		t.Fatalf("install failed %v launches=%d", err, launches)
	}
	if err = s.Install(t.Context(), id2, 45); err == nil || launches != 1 {
		t.Fatal("replayed installation")
	}
	s.Close()
	if _, err = os.Stat(path); err != nil {
		t.Fatal("deleted file owned by helper")
	}
}

func TestDownloadCallerDisconnectReleasesPipeWhileTransferContinues(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	payload := []byte("local transfer")
	var calls atomic.Int32
	s := New(nil, func(context.Context, func() error) error { t.Error("download started installation"); return nil })
	t.Cleanup(s.Close)
	signedSource(t, s, payload, func(req *http.Request) *http.Response {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			return bytesResponse(req, http.StatusOK, payload)
		case <-req.Context().Done():
			return stringResponse(req, http.StatusRequestTimeout, "")
		}
	})
	checked, err := s.Check()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.Download(ctx, checked.Release); done <- err }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("transfer not started")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("disconnected caller still holds a control connection")
	}
	if s.Progress().State != "downloading" {
		t.Fatal(s.Progress())
	}
	close(release)
	id, err := s.Download(t.Context(), checked.Release)
	if id == "" || err != nil || calls.Load() != 1 || s.Progress().State != "ready" {
		t.Fatal(id, err, calls.Load(), s.Progress())
	}
}

func TestCheckReleasesDisconnectedWaitersButSharesTheVerifiedOffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(nil, nil)
		defer s.Close()
		body, signature := signedManifestJSON(t, testManifest("65535.0.1", []byte("fixture")))
		s.manifestPublicKey = testManifestPublicKey()
		release := make(chan struct{})
		var calls atomic.Int32
		s.client = clientFor(func(req *http.Request) *http.Response {
			if strings.HasSuffix(req.URL.Path, ".sig") {
				return bytesResponse(req, http.StatusOK, signature)
			}
			calls.Add(1)
			select {
			case <-release:
				return stringResponse(req, http.StatusOK, body)
			case <-req.Context().Done():
				return stringResponse(req, http.StatusRequestTimeout, "")
			}
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		disconnected := make(chan error, 2)
		for range 2 {
			go func() { _, err := s.CheckContext(ctx); disconnected <- err }()
			synctest.Wait()
		}
		remaining := make(chan error, 1)
		go func() {
			got, err := s.CheckContext(t.Context())
			if err == nil && !got.Available {
				err = errors.New("verified offer missing")
			}
			remaining <- err
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if len(disconnected) != 2 || len(remaining) != 0 {
			t.Fatal("closing the initiating UI failed to detach only its own waits")
		}
		for range 2 {
			if err := <-disconnected; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		}
		close(release)
		if err := <-remaining; err != nil || calls.Load() != 2 {
			t.Fatal("expected one check of each stable source", err, calls.Load())
		}
		if _, err := s.CheckContext(ctx); !errors.Is(err, context.Canceled) || calls.Load() != 2 {
			t.Fatal("already disconnected caller started another check", err)
		}
	})
}

func TestChannelChangeCancelsOldWorkWithoutTryingAnotherMirror(t *testing.T) {
	for _, phase := range []string{"check", "download"} {
		t.Run(phase, func(t *testing.T) {
			var version atomic.Uint64
			s := New(func() (string, uint64) { return "stable", version.Load() }, nil)
			t.Cleanup(s.Close)
			started := make(chan struct{}, 4)
			var requests atomic.Int32
			block := func(req *http.Request) *http.Response {
				requests.Add(1)
				started <- struct{}{}
				<-req.Context().Done()
				return stringResponse(req, http.StatusRequestTimeout, "")
			}
			done := make(chan error, 1)
			if phase == "check" {
				s.client = clientFor(block)
				go func() { _, err := s.Check(); done <- err }()
			} else {
				signedSource(t, s, []byte("download"), block)
				checked, err := s.Check()
				if err != nil {
					t.Fatal(err)
				}
				go func() { _, err := s.Download(t.Context(), checked.Release); done <- err }()
			}
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("request did not start")
			}
			version.Add(2) // stable -> preview -> stable
			s.ChannelChanged()
			select {
			case err := <-done:
				if !errors.Is(err, ErrStale) {
					t.Fatal("missing stale result", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("update did not release channel")
			}
			if s.ready != nil || s.offer != nil || s.task != nil {
				t.Fatal("old job survived")
			}
			if got := s.Progress(); got != (Progress{State: "idle"}) {
				t.Fatal("old job changed progress on the new channel", got)
			}
			if phase == "download" && requests.Load() != 1 {
				t.Fatal("retried stale download", requests.Load())
			}
		})
	}
}

func TestChannelChangeDuringHandoffDiscardsStaleInstaller(t *testing.T) {
	s := readyService(t, nil)
	path := s.ready.path
	s.launchInstaller = func(string, int, string, uint32) error {
		t.Fatal("launched an installer from the old channel")
		return nil
	}
	s.handoff = func(_ context.Context, launch func() error) error {
		s.channel = func() (string, uint64) { return "preview", 1 }
		s.ChannelChanged()
		if _, err := os.Stat(path); err != nil {
			t.Fatal("removed installer during handoff", err)
		}
		return launch()
	}
	if err := s.Install(t.Context(), "artifact", 45); !errors.Is(err, ErrStale) {
		t.Fatalf("handoff error = %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("stale installer retained", err)
	}
	if s.offer != nil || s.ready != nil || s.Progress() != (Progress{State: "idle"}) {
		t.Fatal("old installer state survived the channel switch")
	}
}

func TestChannelChangeBeforeNotifyingWaitersInvalidatesResult(t *testing.T) {
	for _, phase := range []string{"check", "download"} {
		t.Run(phase, func(t *testing.T) {
			s := readyService(t, nil)
			s.mu.Lock()
			job := s.beginLocked(phase, s.currentChannel())
			if phase == "check" {
				job.result = CheckResult{Available: true, Release: s.offer.release}
			} else {
				job.id = s.ready.id
			}
			s.mu.Unlock()
			// The job committed its result, but the callers are still waiting.
			s.channel = func() (string, uint64) { return "preview", 1 }
			s.ChannelChanged()
			s.finish(job)
			if !errors.Is(job.err, ErrStale) || job.result.Available || job.id != "" {
				t.Fatal("stale result delivered", job.err, job.result, job.id)
			}
		})
	}
}

func TestExplicitRedownloadKeepsLastVerifiedArtifactUntilReplacement(t *testing.T) {
	payload := []byte("verified installer")
	s := New(nil, nil)
	t.Cleanup(s.Close)
	requests := 0
	failing := false
	signedSource(t, s, payload, func(r *http.Request) *http.Response {
		requests++
		if failing {
			return stringResponse(r, http.StatusBadGateway, "not available")
		}
		return bytesResponse(r, http.StatusOK, payload)
	})
	checked, err := s.Check()
	if err != nil || !checked.Available {
		t.Fatal(checked, err)
	}
	first, err := s.Download(t.Context(), checked.Release)
	if err != nil || first == "" {
		t.Fatal(err)
	}
	path := s.ready.path
	failing = true
	if _, err = s.Redownload(t.Context(), checked.Release); err == nil {
		t.Fatal("failed refresh reported success")
	}
	calls := requests
	if got, err := s.Download(t.Context(), checked.Release); err != nil || got != first || calls != requests {
		t.Fatal("lost previous installer after failed redownload", got, err)
	}
	if s.Progress().State != "ready" {
		t.Fatal("cache hit retained failed status", s.Progress())
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
	failing = false
	second, err := s.Redownload(t.Context(), checked.Release)
	if err != nil || first == second || second == "" || requests != calls+1 {
		t.Fatal("did not replace credential", requests, err)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("replaced file retained", err)
	}
	if err = s.Install(t.Context(), first, 45); !errors.Is(err, ErrStale) {
		t.Fatal("old credential accepted", err)
	}
	if err = os.WriteFile(s.ready.path, []byte("unexpected"), 0600); err != nil {
		t.Fatal(err)
	}
	s.handoff = func(context.Context, func() error) error { t.Fatal("installing invalid artifact"); return nil }
	if err = s.Install(t.Context(), second, 45); err == nil {
		t.Fatal("invalid installer accepted")
	}
	if got, err := s.Download(t.Context(), checked.Release); err != nil || got == second || requests != calls+2 {
		t.Fatal("invalid package could not be acquired again", err)
	}
}

func TestChangedPayloadAndCanceledRequestDoNotDrain(t *testing.T) {
	s := readyService(t, func() { t.Error("unexpected quit") })
	s.handoff = func(context.Context, func() error) error { t.Fatal("unexpected maintenance"); return nil }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Install(ctx, "artifact", 45); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.ready.path, []byte("PAYLOAD"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Install(t.Context(), "artifact", 45); err == nil || s.ready != nil || s.Progress().State != "failed" {
		t.Fatal("modified installer was retained", err)
	}
}

func TestBackgroundDownloadRejoinsAndNeverAutoInstalls(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	payload := []byte("download")
	var requests atomic.Int32
	s := New(nil, func(context.Context, func() error) error { t.Error("download installed on its own"); return nil })
	t.Cleanup(s.Close)
	signedSource(t, s, payload, func(req *http.Request) *http.Response {
		if requests.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
		case <-req.Context().Done():
		}
		return bytesResponse(req, http.StatusOK, payload)
	})
	info, err := s.Check()
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan string, 2)
	download := func() {
		id, err := s.Download(t.Context(), info.Release)
		if err != nil {
			t.Error(err)
		}
		result <- id
	}
	go download()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("download did not start")
	}
	other, err := s.Check()
	if err != nil || !sameReleaseMetadata(info.Release, other.Release) {
		t.Fatal(err)
	}
	go download()
	close(release)
	a, b := <-result, <-result
	if a == "" || a != b || requests.Load() != 1 || s.Progress().State != "ready" {
		t.Fatal(a, b, requests.Load(), s.Progress())
	}
	file := s.ready.path
	s.Close()
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("unclaimed installer leaked", err)
	}
}

func TestServiceCloseCancelsActiveTransfer(t *testing.T) {
	for _, phase := range []string{"check", "download"} {
		t.Run(phase, func(t *testing.T) {
			s := New(nil, nil)
			t.Cleanup(s.Close)
			started := make(chan struct{}, 4)
			var calls atomic.Int32
			block := func(req *http.Request) *http.Response {
				calls.Add(1)
				select {
				case started <- struct{}{}:
				default:
				}
				<-req.Context().Done()
				return stringResponse(req, http.StatusRequestTimeout, "")
			}
			s.client = clientFor(block)
			done := make(chan error, 1)
			if phase == "check" {
				go func() { _, err := s.Check(); done <- err }()
			} else {
				signedSource(t, s, []byte("fixture"), block)
				result, err := s.Check()
				if err != nil {
					t.Fatal(err)
				}
				go func() { _, err := s.Download(t.Context(), result.Release); done <- err }()
			}
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("no request")
			}
			s.Close()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal("work not canceled", err)
			}
			if phase == "download" && calls.Load() != 1 {
				t.Fatal("retried after exit", calls.Load())
			}
			if _, err := s.Check(); !errors.Is(err, context.Canceled) {
				t.Fatal("check after exit", err)
			}
		})
	}
}
