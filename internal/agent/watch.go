package agent

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Folders that hold build output or tool state, never source. A change in them must not restart a
// service (a build writes to them, which would restart the build, forever).
var ignoredDirs = map[string]bool{
	".git": true, "node_modules": true, "build": true, ".gradle": true, ".next": true,
	".idea": true, ".kotlin": true, "target": true, "__pycache__": true, ".turbo": true,
}

type stamp struct {
	modTime time.Time
	size    int64
}

// snapshot records every source file under roots. A root may be a file, a folder, or not exist yet.
func snapshot(roots []string) map[string]stamp {
	files := map[string]stamp{}
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable or vanished mid-walk: skip it, the next scan sees the truth
			}
			name := entry.Name()
			if entry.IsDir() {
				if path != root && ignoredDirs[name] {
					return filepath.SkipDir
				}
				return nil
			}
			if ignoredFile(name) {
				return nil
			}
			if info, err := entry.Info(); err == nil {
				files[path] = stamp{info.ModTime(), info.Size()}
			}
			return nil
		})
	}
	return files
}

// ignoredFile skips editor swap files and the temporary names a file sync writes under.
func ignoredFile(name string) bool {
	return name == ".DS_Store" ||
		strings.HasSuffix(name, "~") ||
		strings.HasSuffix(name, ".swp") ||
		strings.HasSuffix(name, ".swx") ||
		strings.HasPrefix(name, ".mutagen-") ||
		strings.HasPrefix(name, ".#")
}

// diff returns one changed path (added, removed or modified) and how many changed in total.
func diff(before, after map[string]stamp) (example string, count int) {
	note := func(path string) {
		if count == 0 || path < example {
			example = path
		}
		count++
	}
	for path, now := range after {
		if was, ok := before[path]; !ok || was != now {
			note(path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			note(path)
		}
	}
	return example, count
}

// watch polls roots and sends a short description each time files change. It waits for the files
// to stop changing first, so a sync that lands a hundred files causes one restart, not a hundred.
// A change that arrives while one is already waiting to be read is folded into it.
func watch(roots []string, interval time.Duration, changes chan<- string, stop <-chan struct{}) {
	sleep := func() bool {
		select {
		case <-stop:
			return false
		case <-time.After(interval):
			return true
		}
	}
	previous := snapshot(roots)
	for sleep() {
		current := snapshot(roots)
		example, count := diff(previous, current)
		if count == 0 {
			continue
		}
		for sleep() { // settle: keep scanning until two scans in a row agree
			next := snapshot(roots)
			_, more := diff(current, next)
			current = next
			if more == 0 {
				break
			}
		}
		// Count the files that differ from before the burst, not the changes seen along the way:
		// a file caught half-written is seen changing twice. If everything changed back, the
		// first sighting is still reported, since the service may have read the files meanwhile.
		if settled, files := diff(previous, current); files > 0 {
			example, count = settled, files
		}
		previous = current
		select {
		case changes <- describeChange(example, count):
		default:
		}
	}
}

func describeChange(example string, count int) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(example, home+string(filepath.Separator)) {
		example = "~" + strings.TrimPrefix(example, home)
	}
	if count == 1 {
		return example
	}
	return fmt.Sprintf("%s and %d more", example, count-1)
}
