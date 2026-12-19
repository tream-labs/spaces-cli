// Package selfupdate replaces the running program with the latest GitHub release.
package selfupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Repo is where releases are published.
const Repo = "tream-labs/spaces-cli"

var client = &http.Client{Timeout: 2 * time.Minute}

// AssetName is the release file for a platform, e.g. space_darwin_arm64.
func AssetName(goos, goarch string) string { return "space_" + goos + "_" + goarch }

// Latest returns the newest release tag. GitHub redirects /releases/latest to the tag's page,
// which needs no API token and has no rate limit to speak of.
func Latest() (string, error) {
	noFollow := &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := noFollow.Head("https://github.com/" + Repo + "/releases/latest")
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	location := resp.Header.Get("Location")
	if resp.StatusCode < 300 || resp.StatusCode > 399 || !strings.Contains(location, "/releases/tag/") {
		return "", errors.New("no release has been published yet")
	}
	return path.Base(location), nil
}

// Run updates the program if a different release is the latest. It reports that release's tag
// and whether anything was replaced.
func Run(current string) (latest string, updated bool, err error) {
	latest, err = Latest()
	if err != nil {
		return "", false, err
	}
	if latest == current {
		return latest, false, nil
	}
	base := "https://github.com/" + Repo + "/releases/download/" + latest + "/"
	asset := AssetName(runtime.GOOS, runtime.GOARCH)

	sums, err := fetch(base + "checksums.txt")
	if err != nil {
		return "", false, err
	}
	want, err := checksumFor(string(sums), asset)
	if err != nil {
		return "", false, err
	}
	binary, err := fetch(base + asset)
	if err != nil {
		return "", false, err
	}
	if sum := sha256.Sum256(binary); hex.EncodeToString(sum[:]) != want {
		return "", false, fmt.Errorf("%s did not match its published checksum; nothing was changed", asset)
	}

	self, err := os.Executable()
	if err != nil {
		return "", false, err
	}
	if real, err := filepath.EvalSymlinks(self); err == nil {
		self = real
	}
	// Write beside the target and rename over it: a rename is atomic, and works while running.
	next := self + ".new"
	if err := os.WriteFile(next, binary, 0o755); err != nil {
		return "", false, fmt.Errorf("cannot write to %s: %w", filepath.Dir(self), err)
	}
	if err := os.Rename(next, self); err != nil {
		os.Remove(next)
		return "", false, err
	}
	return latest, true, nil
}

func fetch(url string) ([]byte, error) {
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

// checksumFor finds a file's sha256 in `sha256sum` output ("<hex>  <name>" per line).
func checksumFor(sums, name string) (string, error) {
	for _, line := range strings.Split(sums, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("the release has no build for this platform (%s)", name)
}
