package publish

import (
	"errors"
	"io/fs"
	"path/filepath"
	"syscall"
)

// Usage is one repo directory's file bytes; Deduped is the part hardlinked to another file.
type Usage struct {
	Bytes   int64 `json:"bytes"`
	Deduped int64 `json:"deduped"`
}

// Total is every repo's file bytes and what they really take on disk (each inode once).
type Total struct {
	Bytes int64 `json:"bytes"`
	Disk  int64 `json:"disk"`
}

// DiskUsage walks each named dir (a missing one counts as empty).
// ponytail: walks the tree on every call; cache it if repos get big enough to make that slow.
func DiskUsage(dirs map[string]string) (map[string]Usage, Total, error) {
	per := map[string]Usage{}
	var tot Total
	seen := map[[2]uint64]bool{}
	for name, dir := range dirs {
		var u Usage
		err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			n := fi.Size()
			u.Bytes += n
			st, ok := fi.Sys().(*syscall.Stat_t)
			if !ok {
				tot.Disk += n
				return nil
			}
			if st.Nlink > 1 {
				u.Deduped += n
			}
			if k := [2]uint64{uint64(st.Dev), st.Ino}; !seen[k] {
				seen[k] = true
				tot.Disk += n
			}
			return nil
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, tot, err
		}
		per[name] = u
		tot.Bytes += u.Bytes
	}
	return per, tot, nil
}
