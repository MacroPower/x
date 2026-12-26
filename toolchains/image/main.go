// Image publishes container images. It pushes a multi-platform image under each
// of its tags, signs the image with cosign, and reports whether a published
// image is current. It also copies images between registries, sets the metadata
// of an image, and derives the tags of a version.
package image

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dagger.io/dagger/core"
	"golang.org/x/sync/errgroup"

	"dagger/image/release"
)

const (
	// definitionLabel holds the hash of the files that define an image.
	definitionLabel = "io.github.macropower.x.image.definition"

	craneImage = "gcr.io/go-containerregistry/crane:v0.22.1" // renovate: datasource=docker depName=gcr.io/go-containerregistry/crane
)

var (
	// ErrTagRequired indicates that the caller did not pass a tag to publish.
	ErrTagRequired = errors.New("at least one tag is required")

	// ErrReadPublished indicates that crane could not read a published image.
	// Some registries deny access to an image that does not exist.
	ErrReadPublished = errors.New("read published image")
)

// errCrane indicates that a crane command failed.
var errCrane = errors.New("crane failed")

// retryDelays holds the wait before each new attempt after a rate limit.
var retryDelays = []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second}

// generatedFiles lists the files of a Dagger module that Dagger or Go generates,
// and its README. A Dagger update changes the generated files, but it does not
// change the image that the module builds.
var generatedFiles = []string{
	".dagger-generated.json", "dagger-module.toml", "dagger.gen.go",
	"cmd/*-dispatch/", "internal/dagger/", "go.mod", "go.sum", "README.md",
}

// Image publishes container images. Create instances with [New].
type Image struct {
	// Registry service that receives each push in place of the public registry.
	RegistryService *core.Service // +private
}

// New creates an [Image] module.
func New(
	// Plain HTTP registry service that serves the host of each repository, such
	// as a local registry in a test.
	// +optional
	registryService *core.Service,
) *Image {
	return &Image{RegistryService: registryService}
}

// ---------------------------------------------------------------------------
// Publishing
// ---------------------------------------------------------------------------

// Publish pushes the platform variants as one image under each tag. It returns
// one reference for each tag, such as "ghcr.io/acme/app:v1.2.3@sha256:hex".
//
// Publish pushes the first tag, and it signs the image when the caller sets
// oidcRequestToken. It then moves the other tags. So when a push of the first
// tag or a signature fails, the other tags still name the previous image. Pass
// the exact version first, as [Image.VersionTags] returns it.
//
// +cache="never"
func (m *Image) Publish(
	ctx context.Context,
	// Image repository with its registry host, such as "ghcr.io/acme/app".
	repository string,
	// Tags to publish, with the exact version first.
	tags []string,
	// One container for each platform of the image.
	variants []*core.Container,
	// Source directory of the Dagger module that builds the image. Publish
	// records its hash in a label of the image, which is-current reads.
	// +optional
	definition *core.Directory,
	// Registry username.
	// +optional
	registryUsername string,
	// Registry password.
	// +optional
	registryPassword *core.Secret,
	// OIDC token request URL (ACTIONS_ID_TOKEN_REQUEST_URL in GitHub Actions).
	// +optional
	oidcRequestURL string,
	// Bearer token of the OIDC request (ACTIONS_ID_TOKEN_REQUEST_TOKEN in
	// GitHub Actions). Publish does not sign the image without it.
	// +optional
	oidcRequestToken *core.Secret,
) ([]string, error) {
	if len(tags) == 0 {
		return nil, ErrTagRequired
	}
	if definition != nil {
		hash, err := hashDefinition(ctx, definition)
		if err != nil {
			return nil, err
		}
		labeled := make([]*core.Container, len(variants))
		for i, variant := range variants {
			labeled[i] = variant.WithLabel(definitionLabel, hash)
		}
		variants = labeled
	}

	sign := func(digests []string) error {
		if oidcRequestToken == nil {
			return nil
		}
		return signKeyless(ctx, digests, oidcRequestURL, oidcRequestToken,
			release.RegistryHost(repository), registryUsername, registryPassword)
	}

	refs, err := m.push(ctx, repository, tags[:1], variants, registryUsername, registryPassword)
	if err != nil {
		return nil, err
	}
	if err := sign(refs); err != nil {
		return nil, err
	}

	rest, err := m.push(ctx, repository, tags[1:], variants, registryUsername, registryPassword)
	if err != nil {
		return nil, err
	}
	refs = append(refs, rest...)
	// The tags share one digest unless the engine built a variant again and the
	// build is not reproducible.
	if digests := release.DeduplicateDigests(refs); len(digests) > 1 {
		if err := sign(digests[1:]); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

// push publishes the variants under each tag. It returns one reference with a
// digest for each tag.
func (m *Image) push(
	ctx context.Context,
	repository string,
	tags []string,
	variants []*core.Container,
	username string,
	password *core.Secret,
) ([]string, error) {
	publisher := core.NewContainer()
	if password != nil {
		publisher = publisher.WithRegistryAuth(release.RegistryHost(repository), username, password)
	}

	opts := core.ContainerPublishOpts{PlatformVariants: variants}
	if m.RegistryService != nil {
		opts.RegistryService = m.RegistryService
		opts.Protocol = core.RegistryProtocolHttp
	}

	refs := make([]string, len(tags))
	g, gCtx := errgroup.WithContext(ctx)
	for i, tag := range tags {
		g.Go(func() error {
			ref, err := publisher.Publish(gCtx, repository+":"+tag, opts)
			if err != nil {
				return fmt.Errorf("publish %s:%s: %w", repository, tag, err)
			}
			refs[i] = ref
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return refs, nil
}

// Copy copies an image to another repository, such as a mirror of an upstream
// image. The copy keeps the digest and every platform of the source image. Copy
// does not sign the image. It tries again after a delay when a registry reports
// a rate limit.
//
// +cache="never"
func (m *Image) Copy(
	ctx context.Context,
	// Image to copy, such as "docker.io/library/debian:13-slim@sha256:hex". The
	// registry must allow anonymous pulls unless it is the registry of target.
	source string,
	// Reference to publish, such as "ghcr.io/acme/mirror/debian:13-slim".
	target string,
	// Username for the registry of target.
	// +optional
	registryUsername string,
	// Password for the registry of target.
	// +optional
	registryPassword *core.Secret,
) error {
	_, err := m.crane(ctx, release.RegistryHost(target), registryUsername, registryPassword, "copy", source, target)
	if err != nil {
		return fmt.Errorf("copy %s to %s: %w", source, target, err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Change detection
// ---------------------------------------------------------------------------

// IsCurrent reports whether [Image.Publish] published an image from the same
// definition. It returns false when the registry does not hold the image. It
// compares only the definition, so it does not detect a new version of a base
// image or a package that the definition does not pin.
//
// +cache="never"
func (m *Image) IsCurrent(
	ctx context.Context,
	// Published image to compare with, such as "ghcr.io/acme/app:latest".
	ref string,
	// Source directory of the Dagger module that builds the image. The
	// comparison ignores its README, its go.mod and go.sum, and the files that
	// Dagger generates.
	definition *core.Directory,
	// Platform of the image whose label the comparison reads.
	// +default="linux/amd64"
	platform core.Platform,
	// Registry username.
	// +optional
	registryUsername string,
	// Registry password.
	// +optional
	registryPassword *core.Secret,
) (bool, error) {
	hash, err := hashDefinition(ctx, definition)
	if err != nil {
		return false, err
	}

	config, err := m.crane(ctx, release.RegistryHost(ref), registryUsername, registryPassword,
		"config", "--platform", string(platform), ref)
	if err != nil {
		if errors.Is(err, errCrane) &&
			(strings.Contains(err.Error(), "MANIFEST_UNKNOWN") || strings.Contains(err.Error(), "NAME_UNKNOWN")) {
			return false, nil
		}
		return false, fmt.Errorf("%w %s: %w", ErrReadPublished, ref, err)
	}
	var published struct {
		Config struct {
			Labels map[string]string
		} `json:"config"`
	}
	if err := json.Unmarshal([]byte(config), &published); err != nil {
		return false, fmt.Errorf("parse image config: %w", err)
	}
	return published.Config.Labels[definitionLabel] == hash, nil
}

// hashDefinition returns the hash of the files that define an image.
func hashDefinition(ctx context.Context, definition *core.Directory) (string, error) {
	definition = definition.Filter(core.DirectoryFilterOpts{Exclude: generatedFiles})
	paths, err := definition.Glob(ctx, "**/*")
	if err != nil {
		return "", fmt.Errorf("list definition: %w", err)
	}
	files := make(map[string]string)
	for _, path := range paths {
		if strings.HasSuffix(path, "/") {
			continue
		}
		files[path], err = definition.File(path).Contents(ctx)
		if err != nil {
			return "", fmt.Errorf("read definition file %s: %w", path, err)
		}
	}
	return release.HashFiles(files), nil
}

// ---------------------------------------------------------------------------
// Registry access
// ---------------------------------------------------------------------------

// Platforms returns the platforms of a multi-platform image, such as
// "linux/amd64". It leaves out the variant of each platform, such as "v8". The
// list is empty when the image does not have an index of platforms. Platforms
// sends one request, so it uses less of a rate limit than a pull does.
//
// +cache="never"
func (m *Image) Platforms(
	ctx context.Context,
	// Image with its registry host, such as "docker.io/library/debian:13-slim".
	ref string,
	// Registry username.
	// +optional
	registryUsername string,
	// Registry password.
	// +optional
	registryPassword *core.Secret,
) ([]string, error) {
	out, err := m.crane(ctx, release.RegistryHost(ref), registryUsername, registryPassword, "manifest", ref)
	if err != nil {
		return nil, fmt.Errorf("read manifest of %s: %w", ref, err)
	}
	platforms, err := release.IndexPlatforms([]byte(out))
	if err != nil {
		return nil, fmt.Errorf("parse manifest of %s: %w", ref, err)
	}
	return platforms, nil
}

// crane runs a crane command with access to the registry at host, and it
// returns the standard output of the command. It runs the command again after a
// delay when a registry reports a rate limit.
func (m *Image) crane(
	ctx context.Context,
	host, username string,
	password *core.Secret,
	args ...string,
) (string, error) {
	ctr, err := withRegistryConfig(ctx, core.NewContainer().From(craneImage), host, username, password)
	if err != nil {
		return "", err
	}
	args = append([]string{"crane"}, args...)
	if m.RegistryService != nil {
		hostname, _, _ := strings.Cut(host, ":")
		ctr = ctr.WithServiceBinding(hostname, m.RegistryService)
		args = append(args, "--insecure")
	}

	var out string
	err = release.Retry(ctx, retryDelays, func() error {
		run := ctr.
			// The cache key of a command does not cover the contents of the
			// registry, so each attempt needs a key of its own.
			WithEnvVariable("CACHE_BUSTER", time.Now().String()).
			WithExec(args, core.ContainerWithExecOpts{Expect: core.ReturnTypeAny})
		code, err := run.ExitCode(ctx)
		if err != nil {
			return fmt.Errorf("run crane: %w", err)
		}
		if code != 0 {
			stderr, err := run.Stderr(ctx)
			if err != nil {
				return fmt.Errorf("read crane output: %w", err)
			}
			return fmt.Errorf("%w: %s", errCrane, strings.TrimSpace(stderr))
		}
		out, err = run.Stdout(ctx)
		if err != nil {
			return fmt.Errorf("read crane output: %w", err)
		}
		return nil
	})
	return out, err
}

// ---------------------------------------------------------------------------
// Metadata
// ---------------------------------------------------------------------------

// WithMetadata sets the OCI metadata of an image as labels and as annotations.
// It skips each argument that the caller leaves empty.
func (m *Image) WithMetadata(
	// Container to describe.
	ctr *core.Container,
	// Name of the image.
	// +optional
	title string,
	// Summary of what the image holds.
	// +optional
	description string,
	// URL of the source repository. GitHub Packages links the image to it.
	// +optional
	source string,
	// URL of the page that describes the image.
	// +optional
	url string,
	// Image version, such as "v1.2.3".
	// +optional
	version string,
	// Git commit that the image is built from.
	// +optional
	revision string,
	// Build time in the format of RFC 3339. Each new value changes the digest of
	// the image.
	// +optional
	created string,
	// Person or organization that distributes the image.
	// +optional
	vendor string,
	// SPDX license expression, such as "Apache-2.0".
	// +optional
	licenses string,
) *core.Container {
	for _, field := range []struct{ key, value string }{
		{"title", title},
		{"description", description},
		{"source", source},
		{"url", url},
		{"version", version},
		{"revision", revision},
		{"created", created},
		{"vendor", vendor},
		{"licenses", licenses},
	} {
		if field.value == "" {
			continue
		}
		name := "org.opencontainers.image." + field.key
		ctr = ctr.WithLabel(name, field.value).WithAnnotation(name, field.value)
	}
	return ctr
}

// ---------------------------------------------------------------------------
// Tags and digests (the logic is in the release subpackage)
// ---------------------------------------------------------------------------

// IsPrerelease reports whether a version has a pre-release identifier, such as
// "v1.0.0-rc.1".
func (m *Image) IsPrerelease(
	// Version, such as "v1.2.3".
	version string,
) bool {
	return release.IsPrerelease(version)
}

// VersionTags returns the image tags of a version, with the exact version
// first. For example, "v1.2.3" yields "v1.2.3", "v1.2", "v1", and "latest". A
// pre-release version yields only the exact version.
func (m *Image) VersionTags(
	// Version, such as "v1.2.3" or "1.2.3". The tags have a "v" prefix only when
	// the version has one.
	version string,
	// Tag that names the last published version.
	// +default="latest"
	rolling string,
) []string {
	return release.VersionTags(version, rolling)
}

// DeduplicateDigests returns the first reference to each sha256 digest. It
// drops each reference that does not have a digest.
func (m *Image) DeduplicateDigests(
	// Image references, such as "ghcr.io/acme/app:v1.2.3@sha256:hex".
	refs []string,
) []string {
	return release.DeduplicateDigests(refs)
}

// FormatDigestChecksums converts image references to the lines that the
// subject-checksums input of actions/attest-build-provenance reads. Each digest
// yields one "hex  registry/image" line.
func (m *Image) FormatDigestChecksums(
	// Image references, such as "ghcr.io/acme/app:v1.2.3@sha256:hex".
	refs []string,
) string {
	return release.FormatDigestChecksums(refs)
}

// RegistryHost returns the host and the optional port of an image repository.
// For example, "ghcr.io/acme/app" yields "ghcr.io".
func (m *Image) RegistryHost(
	// Image repository with its registry host, such as "ghcr.io/acme/app".
	repository string,
) string {
	return release.RegistryHost(repository)
}
