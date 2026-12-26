package services

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// The index stores only digests. Re-entering an identical URL with the same
// strong ETag, size and block format is required to locate a checkpoint.
// A lost write or corrupt block is re-fetched before publication.
const downloadBlock int64 = 2 << 20

type checkpoint struct {
	*os.File
	index *os.File
}

func openCheckpoint(dir string, m transferMeta) (*checkpoint, error) {
	if m.etag == "" {
		f, err := os.CreateTemp(dir, ".hypomux-*.part")
		if err != nil {
			return nil, err
		}
		return &checkpoint{File: f}, nil
	}
	key := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d\x00%d", m.url, m.etag, m.size, downloadBlock)))
	base := fmt.Sprintf(".hypomux-%x", key)
	part := filepath.Join(dir, base+".part")
	index := filepath.Join(dir, base+".blocks")
	header := append([]byte("HypoMux-ranges-v1\n"), key[:]...)
	idx, err := os.OpenFile(index, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		f, e := os.OpenFile(part, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			idx.Close()
			os.Remove(index)
			return nil, e
		}
		pair := &checkpoint{f, idx}
		if _, e = idx.Write(header); e != nil {
			pair.discard()
			return nil, e
		}
		if e = idx.Sync(); e != nil {
			pair.discard()
			return nil, e
		}
		return pair, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	// Only regular non-linked files in the known Downloads folder may resume.
	open := func(path string) (*os.File, error) {
		info, e := os.Lstat(path)
		if e != nil {
			return nil, e
		}
		if !info.Mode().IsRegular() {
			return nil, os.ErrInvalid
		}
		f, e := os.OpenFile(path, os.O_RDWR, 0)
		if e != nil {
			return nil, e
		}
		actual, e := f.Stat()
		if e != nil || !os.SameFile(info, actual) || !privatePartial(f) {
			f.Close()
			return nil, os.ErrInvalid
		}
		return f, nil
	}
	idx, err = open(index)
	if err != nil {
		return nil, err
	}
	got := make([]byte, len(header))
	if _, err = io.ReadFull(idx, got); err != nil || string(got) != string(header) {
		idx.Close()
		return nil, transferError("断点记录无效，已停止写入")
	}
	f, err := open(part)
	if err != nil {
		idx.Close()
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || info.Size() > m.size {
		idx.Close()
		f.Close()
		return nil, transferError("临时文件大小异常")
	}
	return &checkpoint{f, idx}, nil
}
func (c *checkpoint) close() {
	c.File.Close()
	if c.index != nil {
		c.index.Close()
	}
}
func (c *checkpoint) discard() {
	c.close()
	if c.index != nil {
		os.Remove(c.index.Name())
	}
	os.Remove(c.Name())
}

// Only a deliberate cancel removes a resumable download. An Agent restart,
// timeout or network failure must leave verified blocks available for reuse.
func (c *checkpoint) abort(cause error) {
	if c.index == nil || errors.Is(cause, context.Canceled) {
		c.discard()
		return
	}
	c.close()
}

func blockDigestOffset(start int64) int64 {
	return int64(len("HypoMux-ranges-v1\n")) + sha256.Size + (start/downloadBlock)*sha256.Size
}
func (c *checkpoint) has(start int64, buf []byte) bool {
	if c.index == nil {
		return false
	}
	var expected [sha256.Size]byte
	if _, err := c.index.ReadAt(expected[:], blockDigestOffset(start)); err != nil {
		return false
	}
	if _, err := c.File.ReadAt(buf, start); err != nil {
		return false
	}
	return sha256.Sum256(buf) == expected
}
func (c *checkpoint) WriteAt(buf []byte, start int64) (int, error) {
	n, err := c.File.WriteAt(buf, start)
	if err == nil && c.index != nil && n == len(buf) {
		sum := sha256.Sum256(buf)
		_, err = c.index.WriteAt(sum[:], blockDigestOffset(start))
	}
	return n, err
}
