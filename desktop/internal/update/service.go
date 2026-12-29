// Package update owns the signed release offer, download, verified installer
// and installation handoff for the lifetime of one Agent.
package update

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// Handoff stops new work, completes network cleanup and calls launch exactly
// once. The Agent stays in maintenance until exit after a successful launch.
type Handoff func(ctx context.Context, launch func() error) error

var (
	ErrStale = errors.New("更新信息已失效，请重新检查更新")
	ErrBusy  = errors.New("更新操作正在进行，请稍后重试")
)

type channelKey struct {
	name     string
	revision uint64
}
type offer struct {
	channelKey
	release ReleaseInfo
}
type artifact struct {
	offer
	id, path string
}

type work struct {
	operation string
	ctx       context.Context
	cancel    context.CancelCauseFunc
	channelKey
	done   chan struct{}
	result CheckResult
	id     string
	err    error
}

func (s *Service) currentChannel() channelKey {
	name, version := s.channel()
	return channelKey{name, version}
}

// Validate, fetch and verify without retaining a configuration lock. Work
// already accepted belongs to the Agent, even when a client disconnects.
func (s *Service) beginLocked(kind string, key channelKey) *work {
	job := &work{operation: kind, channelKey: key, done: make(chan struct{})}
	job.ctx, job.cancel = context.WithCancelCause(s.ctx)
	s.task = job
	return job
}

func (s *Service) finish(job *work) {
	job.cancel(nil)
	s.mu.Lock()
	// A cancelled download can report its failure after ChannelChanged
	// reset progress. A handoff keeps its installer until it returns.
	var old *artifact
	if !s.handedOff && s.currentChannel() != job.channelKey {
		old = s.resetOfferLocked()
		// The channel can change between committing a result and waking waiters.
		job.result, job.id, job.err = CheckResult{}, "", ErrStale
	}
	s.task = nil
	close(job.done)
	s.mu.Unlock()
	old.discard()
}

func copyCheck(result CheckResult) CheckResult {
	result.Release.InstallerURLs = slices.Clone(result.Release.InstallerURLs)
	return result
}

func (s *Service) Check() (CheckResult, error) {
	return s.CheckContext(context.Background())
}

// CheckContext owns a single wait, never the shared Agent job. Even the
// initiating client may disconnect while other callers await the same offer.
func (s *Service) CheckContext(ctx context.Context) (CheckResult, error) {
	if err := ctx.Err(); err != nil {
		return CheckResult{}, err
	}
	s.mu.Lock()
	key := s.currentChannel()
	if s.closed || s.handedOff {
		s.mu.Unlock()
		return CheckResult{}, context.Canceled
	}
	job := s.task
	if job != nil {
		if job.operation == "download" && job.channelKey == key && s.offer != nil {
			result := copyCheck(CheckResult{CurrentVersion: CurrentVersion, Available: true, Release: s.offer.release})
			s.mu.Unlock()
			return result, nil
		}
		s.mu.Unlock()
		if job.operation != "check" || job.channelKey != key {
			return CheckResult{}, ErrBusy
		}
	} else {
		job = s.beginLocked("check", key)
		s.mu.Unlock()
		go s.check(job)
	}
	select {
	case <-ctx.Done():
		return CheckResult{}, ctx.Err()
	case <-job.done:
		return copyCheck(job.result), job.err
	}
}

func (s *Service) check(job *work) {
	defer s.finish(job)
	key := job.channelKey
	job.result, job.err = s.checkVersion(job.ctx, CurrentVersion, key.name)
	s.mu.Lock()
	if err := context.Cause(job.ctx); err != nil {
		job.err = err
	} else if s.currentChannel() != key {
		job.err = ErrStale
	}
	if job.err != nil {
		s.mu.Unlock()
		job.result = CheckResult{}
		return
	}
	s.offer = nil
	if job.result.Available {
		s.offer = &offer{key, copyCheck(job.result).Release}
	}
	var old *artifact
	if s.ready != nil && (s.offer == nil || !s.ready.matches(*s.offer)) {
		old, s.ready = s.ready, nil
	}
	if s.ready == nil {
		s.progress = Progress{State: "idle"}
	}
	s.mu.Unlock()
	old.discard()
}

func (o offer) matches(other offer) bool {
	return o.channelKey == other.channelKey && sameReleaseMetadata(o.release, other.release)
}

// The caller identifies a release, but only the Agent's copy of the verified
// manifest supplies the file name, mirrors, size and digest. Never return a
// filesystem path or accept an arbitrary installer from the caller.
func (s *Service) Download(ctx context.Context, request ReleaseInfo) (string, error) {
	return s.acquire(ctx, request, false)
}

// Redownload bypasses a completed cache entry on an explicit user request.
// A concurrent transfer can still be joined. Replace the old credential only
// once its replacement has passed all of the same checks as a new download.
func (s *Service) Redownload(ctx context.Context, request ReleaseInfo) (string, error) {
	return s.acquire(ctx, request, true)
}

func (s *Service) acquire(ctx context.Context, request ReleaseInfo, fresh bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.mu.Lock()
	if s.closed || s.handedOff {
		s.mu.Unlock()
		return "", context.Canceled
	}
	key := s.currentChannel()
	if s.offer == nil || !s.offer.matches(offer{key, request}) {
		s.mu.Unlock()
		return "", ErrStale
	}
	trusted := *s.offer
	job := s.task
	switch {
	case job != nil:
		if job.operation != "download" || job.channelKey != key {
			s.mu.Unlock()
			return "", ErrBusy
		}
	case !fresh && s.ready != nil && s.ready.matches(trusted):
		id, size := s.ready.id, trusted.release.InstallerSize
		s.progress = Progress{State: "ready", Downloaded: size, Total: size}
		s.mu.Unlock()
		return id, nil
	default:
		job = s.beginLocked("download", key)
		go s.transfer(job, trusted)
	}
	s.mu.Unlock()
	// Disconnecting releases just this RPC and its pipe slot. Other UI
	// instances can still await the same Agent-owned transfer.
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-job.done:
		return job.id, job.err
	}
}

func (s *Service) transfer(job *work, trusted offer) {
	defer s.finish(job)
	path, err := s.download(job.ctx, trusted.release)
	if err != nil {
		if cause := context.Cause(job.ctx); cause != nil {
			err = s.failDownload(cause)
		}
		job.err = err
		return
	}
	next := &artifact{offer: trusted, path: path, id: rand.Text()}
	s.mu.Lock()
	err = context.Cause(job.ctx)
	if err == nil && s.currentChannel() != job.channelKey {
		err = ErrStale
	}
	if err != nil {
		s.mu.Unlock()
		next.discard()
		job.err = s.failDownload(err)
		return
	}
	old := s.ready
	s.ready = next
	job.id = next.id
	s.mu.Unlock()
	old.discard()
}

// ChannelChanged invalidates a stale offer after a committed preference edit.
// A transfer must not hold up the new channel until a slow mirror times out.
// A running installer handoff owns its file until its final channel check.
func (s *Service) ChannelChanged() {
	s.mu.Lock()
	key := s.currentChannel()
	if job := s.task; job != nil {
		if job.operation == "install" {
			s.mu.Unlock()
			return
		}
		if job.channelKey != key {
			job.cancel(ErrStale)
		}
	}
	var old *artifact
	if s.offer != nil && s.offer.channelKey != key {
		old = s.resetOfferLocked()
	}
	s.mu.Unlock()
	old.discard()
}

func (s *Service) resetOfferLocked() *artifact {
	old := s.ready
	s.ready = nil
	s.offer = nil
	s.progress = Progress{State: "idle"}
	return old
}

// Install is the only explicit authority to start the helper. Download
// completion, client loss and shutdown can never trigger it.
func (s *Service) Install(ctx context.Context, id string, uiPID uint32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key := s.currentChannel()
	s.mu.Lock()
	if s.closed || s.handedOff || s.task != nil {
		s.mu.Unlock()
		return ErrBusy
	}
	file := s.ready
	if id == "" || file == nil || file.id != id || file.channelKey != key || s.offer == nil || !file.matches(*s.offer) {
		s.mu.Unlock()
		return ErrStale
	}
	if uiPID == 0 {
		s.mu.Unlock()
		return errors.New("缺少已认证的界面进程")
	}
	if s.handoff == nil {
		s.mu.Unlock()
		return errors.New("应用退出清理尚未初始化")
	}
	job := s.beginLocked("install", key)
	s.mu.Unlock()
	defer s.finish(job)
	s.setProgress(Progress{State: "verifying"})
	digest, err := normalizeSHA256(file.release.InstallerDigest)
	if err == nil {
		err = verifyDigest(file.path, digest)
	}
	if err != nil {
		s.mu.Lock()
		s.ready = nil
		s.mu.Unlock()
		file.discard()
		return s.failDownload(err)
	}
	if err = ctx.Err(); err != nil {
		return s.failDownload(err)
	}
	if err = s.ctx.Err(); err != nil {
		return s.failDownload(err)
	}
	if s.currentChannel() != key {
		return s.failDownload(ErrStale)
	}
	s.setProgress(Progress{State: "installing"})
	// From this point the Agent owns the accepted transaction. An unrelated
	// transport timeout must not interrupt restoration of system networking.
	err = s.handoff(s.ctx, func() error {
		if s.currentChannel() != key {
			return ErrStale
		}
		if err := s.ctx.Err(); err != nil {
			return err
		}
		return s.launchInstaller(file.path, os.Getpid(), digest, uiPID)
	})
	if err != nil {
		return s.failDownload(err)
	}
	s.mu.Lock()
	s.handedOff = true
	s.ready = nil
	s.mu.Unlock()
	return nil
}

func verifyDigest(path, digest string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("无法读取已下载的安装包：%w", err)
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxInstallerSize+1))
	if err != nil {
		return err
	}
	if n > maxInstallerSize {
		return errors.New("已下载的安装包超过大小限制")
	}
	if hex.EncodeToString(h.Sum(nil)) != digest {
		return errors.New("已下载的安装包内容发生变化，请重新下载")
	}
	return nil
}

func (a *artifact) discard() {
	if a == nil {
		return
	}
	// Never recursively remove a directory which may now contain a helper
	// failure report or a file created by someone else.
	_ = os.Remove(a.path)
	_ = os.Remove(filepath.Dir(a.path))
}

func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	task := s.task
	s.mu.Unlock()
	s.cancel()
	if task != nil {
		<-task.done
	}
	s.mu.Lock()
	old := s.ready
	s.ready = nil
	s.offer = nil
	s.mu.Unlock()
	old.discard()
	s.client.CloseIdleConnections()
}
