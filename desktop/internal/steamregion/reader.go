package steamregion

import (
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Reader serializes the Agent and toolbox polls. Cached reports are immutable.
// Ignore old log rotations and never send raw file contents to the Core.
type Reader struct {
	mu            sync.Mutex
	last, checked time.Time
	report        Report
	path          string
	size          int64
	modified      time.Time
	names         map[int]string
	namesAt       time.Time
}

func (r *Reader) Read(now time.Time) Report {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.checked.IsZero() && now.Sub(r.checked) >= 0 && now.Sub(r.checked) < 5*time.Second {
		return r.report
	}
	r.checked = now
	return r.read(installDir(), now)
}

func (r *Reader) read(root string, now time.Time) Report {
	fail := func() Report {
		r.path = ""
		r.report = Report{State: "unavailable", Regions: []Region{}}
		return r.report
	}
	if root == "" || !filepath.IsAbs(root) || len(filepath.VolumeName(root)) > 2 {
		return fail()
	}
	path := filepath.Join(root, "logs", "content_log.txt")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fail()
	}
	if path == r.path && info.Size() == r.size && info.ModTime().Equal(r.modified) && now.Sub(r.last) >= 0 && now.Sub(r.last) < time.Minute && r.last.Sub(r.modified) >= 5*time.Second {
		return r.report
	}
	f, err := os.Open(path)
	if err != nil {
		return fail()
	}
	defer f.Close()
	const maxLog = 4 << 20
	offset := max(0, info.Size()-maxLog)
	data, err := io.ReadAll(io.NewSectionReader(f, offset, info.Size()-offset))
	if err != nil {
		return fail()
	}
	if path != r.path || now.Sub(r.namesAt) >= time.Hour {
		r.namesAt = now
		r.names = nil
		if meta, err := os.Open(filepath.Join(root, "appcache", "appinfo.vdf")); err == nil {
			r.names = catalog(meta)
			meta.Close()
		}
	}
	r.path, r.size, r.modified, r.last = path, info.Size(), info.ModTime(), now
	r.report = Analyze(data, now, r.names)
	// Older samples are context for manual comparisons only. No old endpoints
	// or scores enter the Core's live hints.
	old := analyzeWindow(data, now.Add(-3*Horizon), now.Add(-Horizon-time.Second), r.names)
	for _, region := range old.Regions {
		if region.Samples >= 2 && len(r.report.History) < 5 {
			r.report.History = append(r.report.History, region)
		}
	}
	return r.report
}
