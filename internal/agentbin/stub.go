//go:build noembed

// Package agentbin: this variant is compiled into the agent itself, which has no use for a copy
// of itself.
package agentbin

import "errors"

// Gzipped always fails in the agent build.
func Gzipped() ([]byte, error) {
	return nil, errors.New("the agent build carries no agent")
}
