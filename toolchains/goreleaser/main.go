// Goreleaser provides reusable GoReleaser CI primitives: a goreleaser-equipped
// build base, config validation, a git-repo bootstrap, and a platform check for
// built binaries. The image toolchain publishes and signs container images. The
// CI module of each project composes both into a release pipeline.
package goreleaser

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"dagger.io/dagger/core"
	"dagger/goreleaser/release"
)

const (
	goreleaserVersion = "v2.20.7" // renovate: datasource=github-releases depName=goreleaser/goreleaser

	// defaultGoImage and debianImage are Docker Official Images. The containers
	// repository mirrors them, because the upstream registries limit the pull
	// rate.

	defaultGoImage = "ghcr.io/macropower/mirror/golang:1.27-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50" // renovate: datasource=docker depName=ghcr.io/macropower/mirror/golang

	// upstreamGoImage serves the Go versions that a caller sets, because the
	// mirror holds only the default version.
	upstreamGoImage = "public.ecr.aws/docker/library/golang"

	debianImage = "ghcr.io/macropower/mirror/debian:13-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979" // renovate: datasource=docker depName=ghcr.io/macropower/mirror/debian
)

// ErrSourceRequired indicates that the caller passed neither a source directory
// nor a workspace to read one from.
var ErrSourceRequired = errors.New("source or workspace is required")

// Goreleaser provides reusable GoReleaser CI primitives. Create instances
// with [New].
type Goreleaser struct {
	// Project source directory.
	Source *core.Directory
	// Base container to build on (typically the consumer's Go build base).
	Base *core.Container
	// GoReleaser version, used to compose the default image tag.
	Version string
	// goreleaser container image. Defaults to ghcr.io/goreleaser/goreleaser at
	// Version; override to pull from a mirror or air-gapped registry.
	Image string
	// Git remote URL configured on the bootstrapped repo, used by GoReleaser
	// for changelog/version derivation and homebrew/nix repo resolution.
	RemoteURL string
}

// New creates a [Goreleaser] module with the given project source directory.
func New(
	// Workspace to read the project source from when source is unset. The
	// Dagger CLI supplies it.
	// +optional
	ws *core.Workspace,
	// Project source directory, which defaults to the workspace root. To
	// exclude paths, the consuming project passes a filtered directory, such as
	// through a setting in its dagger.toml.
	// +optional
	source *core.Directory,
	// Base container to build on, typically the consumer's Go build base
	// (e.g. the go toolchain's Base()), so GoReleaser reuses its caches and
	// Go version. When nil, a plain golang base is used.
	// +optional
	base *core.Container,
	// Go version for the fallback base image, which defaults to the version
	// pinned in this module. Only used when base is nil.
	// +optional
	goVersion string,
	// GoReleaser version. Defaults to the version pinned in this module.
	// +optional
	version string,
	// goreleaser container image. Defaults to ghcr.io/goreleaser/goreleaser at
	// the resolved version; override to pull from a mirror or air-gapped registry.
	// +optional
	image string,
	// Git remote URL to configure as origin on the bootstrapped repo.
	// +optional
	remoteURL string,
) (*Goreleaser, error) {
	if source == nil {
		if ws == nil {
			return nil, ErrSourceRequired
		}
		source = ws.Directory("/")
	}
	if version == "" {
		version = goreleaserVersion
	}
	if image == "" {
		image = "ghcr.io/goreleaser/goreleaser:" + version
	}
	if base == nil {
		goImage := defaultGoImage
		if goVersion != "" {
			goImage = upstreamGoImage + ":" + goVersion
		}
		base = core.NewContainer().From(goImage).WithWorkdir("/src")
	}
	return &Goreleaser{
		Source:    source,
		Base:      base,
		Version:   version,
		Image:     image,
		RemoteURL: remoteURL,
	}, nil
}

// ---------------------------------------------------------------------------
// Base containers
// ---------------------------------------------------------------------------

// Binary returns the goreleaser executable, extracted from the configured image
// so it can be layered onto another container (e.g. a release base alongside
// cosign and syft).
func (m *Goreleaser) Binary() *core.File {
	return core.NewContainer().From(m.Image).File("/usr/bin/goreleaser")
}

// WithGoreleaser installs the goreleaser binary at /usr/local/bin/goreleaser in
// the given container, for layering onto a caller's own build environment.
func (m *Goreleaser) WithGoreleaser(
	// Container to install goreleaser into.
	ctr *core.Container,
) *core.Container {
	return ctr.WithFile("/usr/local/bin/goreleaser", m.Binary())
}

// GoreleaserBase returns the base container with the goreleaser binary
// installed. This is the common base for config checks and release builds;
// callers mount source and bootstrap a git repo before running goreleaser.
// The binary is copied out of the official image rather than running that
// image directly, so it layers onto the caller's Go build environment.
func (m *Goreleaser) GoreleaserBase() *core.Container {
	return m.WithGoreleaser(m.Base)
}

// CheckBase returns a container with goreleaser, the project source mounted
// at /src, and a bootstrapped git repo -- sufficient for `goreleaser check`.
func (m *Goreleaser) CheckBase() *core.Container {
	ctr := m.GoreleaserBase().
		WithMountedDirectory("/src", m.Source).
		WithWorkdir("/src")
	return m.EnsureGitRepo(ctr, m.RemoteURL)
}

// Check validates the GoReleaser configuration (.goreleaser.yaml) syntax.
//
// +check
func (m *Goreleaser) Check(ctx context.Context) error {
	_, err := m.CheckBase().
		WithExec([]string{"goreleaser", "check"}).
		Sync(ctx)
	return err
}

// ---------------------------------------------------------------------------
// Git bootstrap
// ---------------------------------------------------------------------------

// EnsureGitRepo ensures the container has a valid git repository at its
// working directory with all files staged and committed. When running from a
// git worktree, the .git file references a host path absent in the container;
// in that case a full repository is initialized so tools like GoReleaser that
// depend on committed files, dirty-tree detection, and version derivation
// continue to work. A fixed committer date keeps the result cache-stable.
func (m *Goreleaser) EnsureGitRepo(
	// Container to initialize.
	ctr *core.Container,
	// Remote URL to add as origin. When empty, no remote is configured.
	// +optional
	remoteURL string,
) *core.Container {
	remoteCmd := ""
	if remoteURL != "" {
		remoteCmd = "git remote add origin " + remoteURL + " && "
	}
	return ctr.WithExec([]string{
		"sh", "-c",
		"if ! git rev-parse --git-dir >/dev/null 2>&1; then " +
			"rm -f .git && " +
			"git init -q && " +
			remoteCmd +
			"git add -A && " +
			"GIT_COMMITTER_DATE='2000-01-01T00:00:00+00:00' " +
			"git -c user.email=ci@dagger -c user.name=ci commit -q --allow-empty -m init " +
			"--date='2000-01-01T00:00:00+00:00'; " +
			"fi",
	})
}

// ---------------------------------------------------------------------------
// Release artifact verification
// ---------------------------------------------------------------------------

// VerifyBinaryPlatform runs the `file` command on a built binary and asserts
// that its reported architecture matches the expected architecture for the
// target platform, catching cross-compilation mismatches. Returns an error
// when the architecture token is absent from the `file` output.
func (m *Goreleaser) VerifyBinaryPlatform(
	ctx context.Context,
	// Built binary to inspect.
	bin *core.File,
	// Target platform (e.g. "linux/amd64").
	platform core.Platform,
) error {
	expected, err := release.FileArch(string(platform))
	if err != nil {
		return err
	}

	name, err := bin.Name(ctx)
	if err != nil {
		return fmt.Errorf("get binary name: %w", err)
	}

	mntPath := "/mnt/" + name
	out, err := core.NewContainer().
		From(debianImage).
		WithExec([]string{"sh", "-c", "apt-get update -qq && apt-get install -y -qq file"}).
		WithMountedFile(mntPath, bin).
		WithExec([]string{"file", mntPath}).
		Stdout(ctx)
	if err != nil {
		return fmt.Errorf("run file on binary %s: %w", name, err)
	}

	matched := false
	for _, token := range expected {
		if strings.Contains(out, token) {
			matched = true

			break
		}
	}
	if !matched {
		return fmt.Errorf("binary %s: none of the expected architecture tokens %v (%s) found in file output: %s", name, expected, platform, out)
	}

	return nil
}
