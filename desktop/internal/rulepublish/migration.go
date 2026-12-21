package rulepublish

import (
	"errors"
	"fmt"
	"os"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

// MigrationCache only lives for the duration of WithMigration. Always take
// the publication lease before entering the profile writer, as Commit does.
type MigrationCache struct{ publisher *Publisher }

func (p *Publisher) WithMigration(run func(*MigrationCache) error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return run(&MigrationCache{publisher: p})
}

// Use fixed slot numbers, not user IDs or arbitrary filenames. A later backup
// can reuse at most RuleSetMaxCount files per profile slot. The slot is next
// to the profile backup, outside the live watch directory and orphan cleanup.
func backupSourcePath(path string, index int) string {
	return fmt.Sprintf("%s.%02d.source.json", path, index)
}

func (c *MigrationCache) BackupSources(path string, sets []routing.RuleSet) ([]string, error) {
	digests := make([]string, len(sets))
	for i, set := range sets {
		if set.PendingDownload {
			continue
		}
		data, err := os.ReadFile(routing.SourcePath(c.publisher.directory, set))
		if errors.Is(err, os.ErrNotExist) && set.ContentSHA256 == "" {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("读取规则集 %s 失败：%w", set.Name, err)
		}
		if _, err := decodeSource(set, data); err != nil {
			return nil, err
		}
		if err := storage.WriteVerifiedFile(backupSourcePath(path, i), data, 0600); err != nil {
			return nil, fmt.Errorf("备份规则集 %s 失败：%w", set.Name, err)
		}
		digests[i] = routing.Digest(data)
	}
	return digests, nil
}

// Verify the complete restore set before replacing any local file. Keep
// current sources available for compensation if the profile commit fails.
func (c *MigrationCache) RestoreSources(path string, sets []routing.RuleSet, digests []string) (func() error, error) {
	if len(digests) != len(sets) {
		return nil, errors.New("迁移前规则集备份数量不符")
	}
	files := make([]routing.File, 0, len(sets))
	for i, set := range sets {
		if digests[i] == "" {
			if set.ContentSHA256 != "" {
				return nil, fmt.Errorf("规则集 %s 缺少备份摘要", set.Name)
			}
			continue
		}
		data, err := os.ReadFile(backupSourcePath(path, i))
		if err != nil {
			return nil, fmt.Errorf("读取规则集 %s 的备份失败：%w", set.Name, err)
		}
		if routing.Digest(data) != digests[i] {
			return nil, fmt.Errorf("规则集 %s 的备份已改变", set.Name)
		}
		if _, err := decodeSource(set, data); err != nil {
			return nil, err
		}
		files = append(files, routing.File{Path: routing.SourcePath(c.publisher.directory, set), Data: data, Mode: 0600})
	}
	if len(files) > 0 {
		if err := os.MkdirAll(c.publisher.directory, 0700); err != nil {
			return nil, err
		}
	}
	return PublishFiles(files, c.publisher.replace)
}
