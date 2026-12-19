//go:build !noembed

// Package agentbin carries the Linux build of this same program, which the laptop copies to the
// space and runs there as `space agent`. `make build` puts it in bin/ before compiling.
package agentbin

import (
	"embed"
	"errors"
)

//go:embed bin
var files embed.FS

// Gzipped returns the gzip-compressed linux/amd64 binary.
func Gzipped() ([]byte, error) {
	data, err := files.ReadFile("bin/space-linux-amd64.gz")
	if err != nil {
		return nil, errors.New("this build of space has no agent inside it; build with `make build`, or install a release")
	}
	return data, nil
}
