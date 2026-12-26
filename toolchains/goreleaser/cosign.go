package goreleaser

import (
	"dagger.io/dagger/core"
)

const (
	// cosignVersion is the pinned cosign release of the default image. The image
	// toolchain pins cosign too, because it signs image digests. Renovate
	// updates both pins together.
	cosignVersion = "v3.1.7" // renovate: datasource=github-releases depName=sigstore/cosign

	// cosignImage is the official cosign image the binary is extracted from.
	cosignImage = "gcr.io/projectsigstore/cosign:" + cosignVersion

	// cosignBinPath is the cosign executable path inside the official image.
	cosignBinPath = "/ko-app/cosign"
)

// cosignBinary returns the cosign executable, extracted from the official image
// so it can be layered onto a release container (where GoReleaser drives its
// own blob signing).
func (m *Goreleaser) cosignBinary() *core.File {
	return core.NewContainer().From(cosignImage).File(cosignBinPath)
}

// WithCosign installs the cosign binary at /usr/local/bin/cosign in the given
// container, for tools (like GoReleaser's sign step) that invoke it directly.
func (m *Goreleaser) WithCosign(
	// Container to install cosign into.
	ctr *core.Container,
) *core.Container {
	return ctr.WithFile("/usr/local/bin/cosign", m.cosignBinary())
}
