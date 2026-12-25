package proxy

import (
	"sync/atomic"
	"time"
)

type tcpActivity uint8

const (
	tcpIdle tcpActivity = iota
	tcpUploading
	tcpReceiving
)

const activeUploadSamples = 3

// Read the relay's existing counter once per sample. Uploads provide a weak
// liveness hint, never downstream rate, demand or occupancy.
func (l *performanceLease) trackUpload(counter *atomic.Uint64) {
	l.table.mu.Lock()
	defer l.table.mu.Unlock()
	if l.attached && !l.finished && !l.table.udp {
		l.upload = counter
		l.lastUpload = counter.Load()
	}
}

// Called under the table lock. Progress must come from the same open stream
// across consecutive windows, so short requests cannot accumulate credit.
func (l *performanceLease) sampleUpload(dt time.Duration) {
	b := l.upload.Load()
	if dt >= 500*time.Millisecond && dt <= 2*time.Second && b-l.lastUpload >= 64<<10 {
		l.uploadSamples = min(activeUploadSamples, l.uploadSamples+1)
	} else {
		l.uploadSamples = 0
	}
	l.lastUpload = b
	if l.uploadSamples == activeUploadSamples {
		l.link.uploaders++
	}
}

func (p *performanceTable) activity(a Adapter) tcpActivity {
	if p == nil {
		return tcpIdle
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.links[performanceKey(a)]
	if l == nil {
		return tcpIdle
	}
	now := p.now()
	if l.windowRate > 0 && !l.windowBlocked && now.Sub(l.updated) <= 2*time.Second {
		return tcpReceiving
	}
	if l.uploaders > 0 && now.Sub(l.lastSample) <= 2*time.Second {
		return tcpUploading
	}
	return tcpIdle
}
