package steamregion

import (
	"bytes"
	"encoding/binary"
	"io"
	"regexp"
	"strconv"
)

// Only the Steam client entry (App 7) and a small prefix of the v41 shared
// key table are needed. Older/newer formats fall back to numeric CellIDs.
func catalog(r io.ReaderAt) map[int]string {
	var header [16]byte
	if _, err := r.ReadAt(header[:], 0); err != nil || binary.LittleEndian.Uint32(header[:]) != 0x07564429 {
		return nil
	}
	table := int64(binary.LittleEndian.Uint64(header[8:]))
	if table < 16 || table > 1<<34 {
		return nil
	}
	var record [8]byte
	for pos, n := int64(16), 0; pos+8 < table && n < 64; n++ {
		if _, err := r.ReadAt(record[:], pos); err != nil {
			return nil
		}
		id := binary.LittleEndian.Uint32(record[:4])
		size := int64(binary.LittleEndian.Uint32(record[4:]))
		pos += 8
		if size <= 0 || pos+size > table || id == 0 {
			return nil
		}
		if id == 7 {
			if size > 1<<20 {
				return nil
			}
			client := make([]byte, size)
			if _, err := r.ReadAt(client, pos); err != nil {
				return nil
			}
			buf := make([]byte, 64<<10)
			count, _ := r.ReadAt(buf, table+4)
			return cells(client, bytes.SplitN(buf[:count], []byte{0}, 4096))
		}
		pos += size
	}
	return nil
}

var validName = regexp.MustCompile(`^[A-Za-z0-9_-]{2,64}$`)

func cells(data []byte, keys [][]byte) map[int]string {
	key := func(raw []byte) string {
		i := binary.LittleEndian.Uint32(raw)
		if i >= uint32(len(keys)) {
			return ""
		}
		return string(keys[i])
	}
	for len(data) >= 5 && (data[0] != 0 || key(data[1:5]) != "client_cell_list") {
		data = data[1:]
	}
	if len(data) < 5 {
		return nil
	}
	data = data[5:]
	result := map[int]string{}
	for len(data) >= 11 && data[0] == 0 && len(result) < 512 {
		id, err := strconv.Atoi(key(data[1:5]))
		if err != nil || id <= 0 || id > 65535 {
			return nil
		}
		data = data[5:]
		for len(data) > 0 && data[0] != 8 {
			if len(data) < 5 {
				return nil
			}
			kind, name := data[0], key(data[1:5])
			data = data[5:]
			switch kind {
			case 1:
				end := bytes.IndexByte(data, 0)
				if end < 0 {
					return nil
				}
				if name == "loc_name" && validName.Match(data[:end]) {
					result[id] = string(data[:end])
				}
				data = data[end+1:]
			case 2:
				if len(data) < 4 {
					return nil
				}
				data = data[4:]
			default:
				return nil
			}
		}
		if len(data) == 0 {
			return nil
		}
		data = data[1:]
	}
	return result
}
