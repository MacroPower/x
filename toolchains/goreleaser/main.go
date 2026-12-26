// Goreleaser provides reusable GoReleaser CI primitives: a goreleaser-equipped
// build base, config validation, a git-repo bootstrap, and the pure
// tag/digest helpers shared by release pipelines. The full release
// orchestration (publishing, signing, runtime images) stays in each project's
// own CI module, which composes these primitives.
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
	defaultGoVersion  = "1.27"    // renovate: datasource=golang-version depName=go
	goreleaserVersion = "v2.20.7" // renovate: datasource=github-releases depName=goreleaser/goreleaser

	// Docker Official Images, pulled from Docker's verified publisher
	// space on ECR Public to avoid Docker Hub pull rate limits.
	defaultGoImage = "public.ecr.aws/docker/library/golang"
	debianImage    = "public.ecr.aws/docker/library/debian:13-slim" // renovate: datasource=docker depName=public.ecr.aws/docker/library/debian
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
	// Go version. When nil, a plain golang base at goVersion is used.
	// +optional
	base *core.Container,
	// Go version for the fallback base image. Only used when base is nil.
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
	if goVersion == "" {
		goVersion = defaultGoVersion
	}
	if version == "" {
		version = goreleaserVersion
	}
	if image == "" {
		image = "ghcr.io/goreleaser/goreleaser:" + version
	}
	if base == nil {
		base = core.NewContainer().From(defaultGoImage + ":" + goVersion).WithWorkdir("/src")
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

// ---------------------------------------------------------------------------
// Version + digest helpers (pure; logic lives in the release subpackage so it
// is unit-testable without a live engine)
// ---------------------------------------------------------------------------

// IsPrerelease reports whether the version tag contains a pre-release
// identifier (e.g. "v1.0.0-rc.1").
func (m *Goreleaser) IsPrerelease(
	// Version tag (e.g. "v1.2.3").
	tag string,
) bool {
	return release.IsPrerelease(tag)
}

// VersionTags returns the image tags derived from a version tag string.
// For example, "v1.2.3" yields ["latest", "v1.2.3", "v1", "v1.2"].
// Pre-release versions (e.g. "v1.0.0-rc.1") yield only the exact tag.
func (m *Goreleaser) VersionTags(
	// Version tag (e.g. "v1.2.3").
	tag string,
) []string {
	return release.VersionTags(tag)
}

// DeduplicateDigests returns unique image references from a list, keeping
// only the first occurrence of each sha256 digest.
func (m *Goreleaser) DeduplicateDigests(
	// Image references (e.g. "registry/image:tag@sha256:hex").
	refs []string,
) []string {
	return release.DeduplicateDigests(refs)
}

// FormatDigestChecksums converts publish output references to the checksums
// format expected by actions/attest-build-provenance. Each reference has the
// form "registry/image:tag@sha256:hex"; this emits "hex  registry/image:tag"
// lines, deduplicating by digest.
func (m *Goreleaser) FormatDigestChecksums(
	// Image references (e.g. "registry/image:tag@sha256:hex").
	refs []string,
) string {
	return release.FormatDigestChecksums(refs)
}

// RegistryHost extracts the host (with optional port) from a registry address.
// For example, "ghcr.io/acme/app" returns "ghcr.io".
func (m *Goreleaser) RegistryHost(
	// Registry address (e.g. "ghcr.io/acme/app").
	registry string,
) string {
	return release.RegistryHost(registry)
}
