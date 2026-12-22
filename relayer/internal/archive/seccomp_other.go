//go:build linux && !amd64 && !arm64

package archive

import (
	"errors"
	"runtime"
)

// denyUnixSockets is written for amd64 and arm64 only: elsewhere no executor is started.
func denyUnixSockets() error {
	return errors.New("the replay executor runs on amd64 and arm64 only, not " + runtime.GOARCH)
}
