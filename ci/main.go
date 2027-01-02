// CI functions specific to the x repository. Most quality gates are Taskfile
// targets that call local tools (go, golangci-lint, prettier) provided by
// devbox. These functions run those same tasks inside the project's devbox
// environment via the devbox toolchain, so CI reproduces exactly what
// developers run locally: local skips the container for speed, CI keeps it for
// reproducibility.
//
// Three gates instead compose a sibling toolchain directly because their tools
// are not on the devbox PATH: LintActions runs the zizmor toolchain, Security
// runs the security toolchain (Trivy), and the release functions in release.go
// run the goreleaser and image toolchains.
// Renovate-config validation stays self-contained here (a pinned
// renovate-config-validator in a Node container) because it is the one check
// neither devbox nor a shared toolchain provides.
package ci

import (
	"context"
	"errors"
	"fmt"

	"dagger.io/dagger/core"

	"dagger/ci/internal/dagger/clients/devbox"
	"dagger/ci/internal/dagger/clients/goreleaser"
	"dagger/ci/internal/dagger/clients/image"
	"dagger/ci/internal/dagger/clients/security"
	"dagger/ci/internal/dagger/clients/zizmor"
)

const (
	// renovateConfig is the Renovate configuration file validated by
	// [Ci.LintRenovate], relative to the source root.
	renovateConfig = ".github/renovate.json5"

	// Docker Official Image. The containers repository mirrors it, because the
	// upstream registries limit the pull rate.
	renovateImage = "ghcr.io/macropower/mirror/node:26-slim@sha256:a74d637856659a6f5bb7e8e815a0c9c0be1901711ae0d0279c1e8a53e8d0c27e" // renovate: datasource=docker depName=ghcr.io/macropower/mirror/node

	renovateVersion = "45.61.2" // renovate: datasource=npm depName=renovate

	// zizmorConfig is the zizmor configuration file used by [Ci.LintActions],
	// relative to the source root.
	zizmorConfig = ".github/zizmor.yaml"

	// cacheNamespace prefixes this module's cache volumes.
	cacheNamespace = "go.jacobcolvin.com/x/ci"

	// devboxHome is the home directory of the devbox image's non-root user,
	// under which the Go and golangci-lint caches are mounted.
	devboxHome = "/home/devbox"
	// devboxUser owns the mounted caches so the containerized tasks can
	// write to them.
	devboxUser = "devbox"
)

// scanExclude lists the source paths [Ci.Security] and
// [Ci.SecuritySourceSarif] leave out of the Trivy scan. The Dagger modules
// there only drive CI and never ship, and their Go SDK dependencies move with
// `task dagger:update` rather than with the vulnerability database.
var scanExclude = []string{"ci", "toolchains"}

// Ci provides CI functions for the x repository. Create instances with [New].
type Ci struct {
	// Project source directory.
	Source *core.Directory
	// Devbox toolchain instance the task-based checks run inside.
	Devbox *devbox.Devbox // +private
	// Goreleaser toolchain used to build, validate, and release the monorepo's
	// binary packages. It also installs cosign and syft for GoReleaser (see
	// release.go).
	Goreleaser *goreleaser.Goreleaser // +private
	// Image toolchain used to describe, publish, and sign the container images
	// of the packages (see release.go).
	Image *image.Image // +private
	// Scanner is the security toolchain (Trivy) backing [Ci.Security]. Named
	// Scanner rather than Security to avoid colliding with that method.
	Scanner *security.Security // +private
	// Zizmor is the zizmor toolchain backing [Ci.LintActions].
	Zizmor *zizmor.Zizmor // +private
}

// New creates an [Ci] module with the given project source directory.
func New(
	// Project source directory.
	// +defaultPath="/"
	// +ignore=[".git", ".claude", ".worktrees", ".devbox", ".task", ".test", ".tmp", "dist", "toolchains"]
	source *core.Directory,
) *Ci {
	return &Ci{
		Source: source,
		Devbox: devbox.New(devbox.DevboxOpts{
			Source:         source,
			CacheNamespace: cacheNamespace,
		}),
		Goreleaser: goreleaser.New(goreleaser.GoreleaserOpts{
			Source:    source,
			Version:   goreleaserVersion,
			RemoteURL: repoRemoteURL,
		}),
		Image: image.New(),
		Scanner: security.New(security.SecurityOpts{
			Source:         source.Filter(core.DirectoryFilterOpts{Exclude: scanExclude}),
			CacheNamespace: cacheNamespace + ":security",
		}),
		Zizmor: zizmor.New(zizmor.ZizmorOpts{
			Source:     source,
			ConfigPath: zizmorConfig,
		}),
	}
}

// env returns the devbox environment container with the project source
// overlaid and the Go module, build, and golangci-lint caches mounted, ready
// to run `devbox run -- task <target>`. The caches persist across runs so the
// containerized tasks reuse work the way the local toolchain does.
func (m *Ci) env() *core.Container {
	owner := core.ContainerWithMountedCacheOpts{Owner: devboxUser}
	return m.Devbox.WithSource().
		WithMountedCache(devboxHome+"/go/pkg/mod", core.NewCacheVolume(cacheNamespace+":gomod"), owner).
		WithEnvVariable("GOMODCACHE", devboxHome+"/go/pkg/mod").
		// Mounting pkg/mod leaves its parents root-owned, and go creates
		// pkg/sumdb beside it to record checksum-database state; without a
		// writable mount there, verifying any checksum absent from go.sum
		// fails with a misleading "open .../sumdb/.../latest: no such file"
		// error.
		WithMountedCache(devboxHome+"/go/pkg/sumdb", core.NewCacheVolume(cacheNamespace+":gosumdb"), owner).
		WithMountedCache(devboxHome+"/.cache/go-build", core.NewCacheVolume(cacheNamespace+":gobuild"), owner).
		WithEnvVariable("GOCACHE", devboxHome+"/.cache/go-build").
		WithMountedCache(devboxHome+"/.cache/golangci-lint", core.NewCacheVolume(cacheNamespace+":golangci-lint"), owner)
}

// runTask runs a Taskfile target inside the devbox environment, failing if it
// exits non-zero.
func (m *Ci) runTask(ctx context.Context, target string) error {
	_, err := m.env().
		WithExec([]string{"devbox", "run", "--", "task", target}).
		Sync(ctx)
	return err
}

// Lint runs the lint gate (golangci-lint, go mod tidy check, prettier) inside
// the devbox environment, mirroring `task lint`.
//
// +check
func (m *Ci) Lint(ctx context.Context) error {
	return m.runTask(ctx, "lint")
}

// Test runs the workspace unit tests with the race detector inside the devbox
// environment, mirroring `task go:test`.
//
// +check
func (m *Ci) Test(ctx context.Context) error {
	return m.runTask(ctx, "go:test")
}

// TestIntegration runs the workspace integration tests with the race detector
// inside the devbox environment, mirroring `task go:test:integration`.
//
// +check
func (m *Ci) TestIntegration(ctx context.Context) error {
	return m.runTask(ctx, "go:test:integration")
}

// Security scans source dependencies for known vulnerabilities by composing the
// security toolchain (Trivy) directly, the way the release functions compose
// the goreleaser toolchain. The scan covers the project source without the
// Dagger modules in ci and toolchains, which only drive CI (see scanExclude).
//
// +check
func (m *Ci) Security(ctx context.Context) error {
	return m.Scanner.ScanSource(ctx)
}

// SecuritySourceSarif scans source dependencies for known vulnerabilities and
// returns the results as a SARIF file for upload to GitHub Code Scanning. Unlike
// [Ci.Security], it does not gate on findings: SARIF capture must produce the
// file even when vulnerabilities are present, so they can be published to the
// Security tab. It scans the same source as the gate.
func (m *Ci) SecuritySourceSarif() *core.File {
	return m.Scanner.ScanSourceSarif()
}

// LintActions lints the GitHub Actions workflows for security issues by
// composing the zizmor toolchain directly, the way Security composes the
// security toolchain. zizmor is not on the devbox PATH, so this gate does not
// run through devbox. It pins .github/zizmor.yaml as the config path rather than
// relying on zizmor's auto-discovery.
//
// +check
func (m *Ci) LintActions(ctx context.Context) error {
	return checkError(ctx, m.Zizmor.Lint())
}

// checkError runs a check of another module and returns the failure of the
// check as an error. It returns nil when the check passes.
func checkError(ctx context.Context, check *core.Check) error {
	failure, err := check.Error(ctx)
	if err != nil {
		return fmt.Errorf("run check: %w", err)
	}
	if failure == nil {
		return nil
	}
	message, err := failure.Message(ctx)
	if err != nil {
		return fmt.Errorf("read check failure: %w", err)
	}
	return errors.New(message)
}

// TestCoverage runs all tests with coverage profiling inside the devbox
// environment (mirroring `task go:test:cover`) and returns the coverage
// profile file.
func (m *Ci) TestCoverage() *core.File {
	return m.env().
		WithExec([]string{"devbox", "run", "--", "task", "go:test:cover"}).
		File(".test/coverage.txt")
}

// LintRenovate validates the Renovate configuration with
// renovate-config-validator, installed at a pinned version in a Node container
// so the check is self-contained and Renovate can bump its own validator
// version. It is the one check that composes neither devbox nor a shared
// toolchain.
//
// +check
func (m *Ci) LintRenovate(ctx context.Context) error {
	_, err := core.NewContainer().
		From(renovateImage).
		WithMountedCache("/root/.npm", core.NewCacheVolume(cacheNamespace+":npm")).
		WithExec([]string{"npm", "install", "-g", "renovate@" + renovateVersion}).
		WithMountedFile("/src/"+renovateConfig, m.Source.File(renovateConfig)).
		WithWorkdir("/src").
		WithExec([]string{"renovate-config-validator", "--strict", "--no-global", renovateConfig}).
		Sync(ctx)
	return err
}
