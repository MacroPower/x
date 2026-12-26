// Package release maps Go platforms to the architecture names that the `file`
// command prints. It does not import Dagger, so `go test` runs its tests
// without an engine.
package release

import (
	"fmt"
	"strings"
)

// platformToFileArch maps a Go platform architecture (GOARCH) to the
// architecture tokens the `file` command may print for it. ELF (Linux) and
// Mach-O (darwin) spell the same architecture differently -- amd64 is "x86-64"
// in ELF but "x86_64" in Mach-O, and arm64 is "aarch64" in ELF but "arm64" in
// Mach-O -- so both spellings are accepted.
var platformToFileArch = map[string][]string{
	"amd64": {"x86-64", "x86_64"},
	"arm64": {"aarch64", "arm64"},
}

// FileArch returns the architecture tokens that `file` may print for the given
// Go platform string. It accepts a bare GOARCH ("amd64") or a full platform
// ("linux/amd64") and uses the GOARCH component. An unrecognized architecture
// returns an error.
func FileArch(platform string) ([]string, error) {
	parts := strings.Split(platform, "/")
	arch := parts[len(parts)-1]
	if len(parts) >= 2 {
		arch = parts[1]
	}
	expected, ok := platformToFileArch[arch]
	if !ok {
		return nil, fmt.Errorf("unknown platform architecture %q", arch)
	}
	return expected, nil
}
