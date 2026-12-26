// Package tests publishes fixture images to a registry service and reads the
// results back. Signing needs an OIDC token of GitHub Actions, so these tests
// cover only a publish whose signature fails.
package tests

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dagger.io/dagger/core"
	"golang.org/x/sync/errgroup"

	"dagger/tests/internal/dagger/clients/image"
)

const (
	craneImage = "gcr.io/go-containerregistry/crane:v0.22.1" // renovate: datasource=docker depName=gcr.io/go-containerregistry/crane

	// The containers repository mirrors these images, because public.ecr.aws
	// limits the pull rate. The digests make them identical to the upstream
	// images.

	registryImage = "ghcr.io/macropower/mirror/registry:3@sha256:b16f50434f3fc0f545c4b340b166b0d80f229c027859729bff1407396d006586" // renovate: datasource=docker depName=ghcr.io/macropower/mirror/registry

	fixtureImage = "ghcr.io/macropower/mirror/debian:13-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979" // renovate: datasource=docker depName=ghcr.io/macropower/mirror/debian

	// htpasswd holds the bcrypt hash of password for username.
	username = "fixture"
	password = "fixture-password"
	htpasswd = username + ":$2b$05$71s7QoTw5o5olWLssGTtN.rxNtlWJdNuq3KeAhI1LWROds7BopcdS"

	registry = "registry:5000/acme"
)

// errUnexpected indicates that a result differs from the expected one.
var errUnexpected = errors.New("unexpected result")

// Tests exercises the image toolchain.
type Tests struct{}

// All runs every test and reports the first failure. The tests run at the same
// time, because each one publishes to repositories of its own.
func (t *Tests) All(ctx context.Context) error {
	// The registry loses its images when the service stops, so the service
	// runs until the last read.
	service := core.NewContainer().
		From(registryImage).
		WithExposedPort(5000).
		AsService(core.ContainerAsServiceOpts{UseEntrypoint: true})
	if _, err := service.Start(ctx); err != nil {
		return fmt.Errorf("start registry: %w", err)
	}
	defer service.Stop(ctx) //nolint:errcheck // The session stops the service too.

	module := image.New(image.ImageOpts{RegistryService: service})
	cases := []struct {
		name string
		fn   func(context.Context, *image.Image, *core.Service) error
	}{
		{"version-tags", testVersionTags},
		{"publish", testPublish},
		{"is-current", testIsCurrent},
		{"failed-signature", testFailedSignature},
		{"copy", testCopy},
		{"login", testLogin},
	}
	g, gCtx := errgroup.WithContext(ctx)
	for _, tc := range cases {
		g.Go(func() error {
			if err := tc.fn(gCtx, module, service); err != nil {
				return fmt.Errorf("%s: %w", tc.name, err)
			}
			return nil
		})
	}
	return g.Wait()
}

// testVersionTags verifies the default and the override of the rolling tag. The
// unit tests of the release subpackage cover the derivation.
func testVersionTags(ctx context.Context, module *image.Image, _ *core.Service) error {
	got, err := module.VersionTags(ctx, "v1.2.3")
	if err != nil {
		return err
	}
	if want := []string{"v1.2.3", "v1.2", "v1", "latest"}; !slices.Equal(got, want) {
		return fmt.Errorf("%w: tags %v, want %v", errUnexpected, got, want)
	}

	got, err = module.VersionTags(ctx, "1.2", image.ImageVersionTagsOpts{Rolling: "rolling"})
	if err != nil {
		return err
	}
	if want := []string{"1.2", "1", "rolling"}; !slices.Equal(got, want) {
		return fmt.Errorf("%w: tags %v, want %v", errUnexpected, got, want)
	}
	return nil
}

// testPublish publishes an image with metadata. It then verifies the
// references, the tags, the platforms, the labels, and the checksums.
func testPublish(ctx context.Context, module *image.Image, service *core.Service) error {
	repository := registry + "/publish"
	tags := []string{"1.2.3", "1.2", "1", "rolling"}

	variants := fixture()
	for i, variant := range variants {
		variants[i] = module.WithMetadata(variant, image.ImageWithMetadataOpts{
			Title:    "fixture",
			Source:   "https://github.com/acme/fixture",
			Version:  "1.2.3",
			Revision: "abc123",
		})
	}
	refs, err := module.Publish(ctx, repository, tags, variants)
	if err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	if len(refs) != len(tags) {
		return fmt.Errorf("%w: references %v, want one for each of %v", errUnexpected, refs, tags)
	}

	if err := expectTags(ctx, service, repository, tags); err != nil {
		return err
	}
	var digest string
	for i, tag := range tags {
		digest, err = crane(ctx, service, "digest", repository+":"+tag)
		if err != nil {
			return fmt.Errorf("read digest of %s: %w", tag, err)
		}
		if want := repository + ":" + tag + "@" + digest; refs[i] != want {
			return fmt.Errorf("%w: reference %q, want %q", errUnexpected, refs[i], want)
		}
	}

	checksums, err := module.FormatDigestChecksums(ctx, refs)
	if err != nil {
		return fmt.Errorf("format checksums: %w", err)
	}
	if want := strings.TrimPrefix(digest, "sha256:") + "  " + repository + "\n"; checksums != want {
		return fmt.Errorf("%w: checksums %q, want %q", errUnexpected, checksums, want)
	}

	for _, arch := range []string{"amd64", "arm64"} {
		config, err := crane(ctx, service, "config", "--platform", "linux/"+arch, repository+":1.2.3")
		if err != nil {
			return fmt.Errorf("read config of %s: %w", arch, err)
		}
		for _, want := range []string{
			`"architecture":"` + arch + `"`,
			`"org.opencontainers.image.title":"fixture"`,
			`"org.opencontainers.image.source":"https://github.com/acme/fixture"`,
			`"org.opencontainers.image.version":"1.2.3"`,
			`"org.opencontainers.image.revision":"abc123"`,
		} {
			if !strings.Contains(config, want) {
				return fmt.Errorf("%w: config of %s does not contain %s: %s", errUnexpected, arch, want, config)
			}
		}
		if unset := "org.opencontainers.image.vendor"; strings.Contains(config, unset) {
			return fmt.Errorf("%w: config of %s contains the unset label %s", errUnexpected, arch, unset)
		}
	}
	return nil
}

// testIsCurrent verifies the comparison with a published definition.
func testIsCurrent(ctx context.Context, module *image.Image, _ *core.Service) error {
	repository := registry + "/is-current"
	definition := core.NewDirectory().WithNewFile("main.go", "package fixture")

	expect := func(name string, definition *core.Directory, want bool) error {
		got, err := module.IsCurrent(ctx, repository+":latest", definition)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if got != want {
			return fmt.Errorf("%w: %s: current is %t, want %t", errUnexpected, name, got, want)
		}
		return nil
	}

	if err := expect("before the first publish", definition, false); err != nil {
		return err
	}
	_, err := module.Publish(ctx, repository, []string{"latest"}, fixture(), image.ImagePublishOpts{Definition: definition})
	if err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	return errors.Join(
		expect("same definition", definition, true),
		expect("changed generated file", definition.
			WithNewFile("dagger.gen.go", "package fixture").
			WithNewFile("cmd/fixture-dispatch/main.go", "package main"), true),
		expect("changed command", definition.WithNewFile("cmd/fixture/main.go", "package main"), false),
		expect("changed definition", definition.WithNewFile("entrypoint.sh", "true"), false),
	)
}

// testFailedSignature verifies that a publish whose signature fails does not
// move the tags after the first one.
func testFailedSignature(ctx context.Context, module *image.Image, service *core.Service) error {
	repository := registry + "/failed-signature"
	_, err := module.Publish(ctx, repository, []string{"v1.2.3", "latest"}, fixture(), image.ImagePublishOpts{
		OidcRequestURL:   "http://oidc.invalid",
		OidcRequestToken: core.SetSecret("image-test-oidc", "invalid"),
	})
	if err == nil {
		return fmt.Errorf("%w: publish succeeded with an invalid OIDC token", errUnexpected)
	}
	if !strings.Contains(err.Error(), "sign "+repository) {
		return fmt.Errorf("%w: publish did not fail on the signature: %w", errUnexpected, err)
	}
	return expectTags(ctx, service, repository, []string{"v1.2.3"})
}

// testCopy copies an upstream image and verifies that the copy has the same
// digest and lists its platforms.
func testCopy(ctx context.Context, module *image.Image, service *core.Service) error {
	target := registry + "/mirror/registry:3"
	if err := module.Copy(ctx, registryImage, target); err != nil {
		return err
	}
	want, err := crane(ctx, service, "digest", registryImage)
	if err != nil {
		return fmt.Errorf("read upstream digest: %w", err)
	}
	got, err := crane(ctx, service, "digest", target)
	if err != nil {
		return fmt.Errorf("read digest of the copy: %w", err)
	}
	if got != want {
		return fmt.Errorf("%w: digest %s, want %s", errUnexpected, got, want)
	}

	platforms, err := module.Platforms(ctx, target)
	if err != nil {
		return err
	}
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		if !slices.Contains(platforms, platform) {
			return fmt.Errorf("%w: platforms %v do not contain %s", errUnexpected, platforms, platform)
		}
	}
	return nil
}

// testLogin verifies that each push and each read sends the registry
// credentials. It uses a registry of its own that requires a login.
func testLogin(ctx context.Context, _ *image.Image, _ *core.Service) error {
	service := core.NewContainer().
		From(registryImage).
		WithNewFile("/auth/htpasswd", htpasswd).
		WithEnvVariable("REGISTRY_AUTH", "htpasswd").
		WithEnvVariable("REGISTRY_AUTH_HTPASSWD_REALM", "fixture").
		WithEnvVariable("REGISTRY_AUTH_HTPASSWD_PATH", "/auth/htpasswd").
		WithExposedPort(5000).
		AsService(core.ContainerAsServiceOpts{UseEntrypoint: true})
	if _, err := service.Start(ctx); err != nil {
		return fmt.Errorf("start registry: %w", err)
	}
	defer service.Stop(ctx) //nolint:errcheck // The session stops the service too.

	module := image.New(image.ImageOpts{RegistryService: service})
	secret := core.SetSecret("image-test-password", password)

	mirror := registry + "/mirror/registry:3"
	if err := module.Copy(ctx, registryImage, mirror); err == nil {
		return fmt.Errorf("%w: copy without credentials passed", errUnexpected)
	}
	err := module.Copy(ctx, registryImage, mirror, image.ImageCopyOpts{
		RegistryUsername: username,
		RegistryPassword: secret,
	})
	if err != nil {
		return err
	}

	repository := registry + "/login"
	definition := core.NewDirectory().WithNewFile("main.go", "package fixture")
	_, err = module.Publish(ctx, repository, []string{"latest"}, fixture(), image.ImagePublishOpts{
		Definition:       definition,
		RegistryUsername: username,
		RegistryPassword: secret,
	})
	if err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	current, err := module.IsCurrent(ctx, repository+":latest", definition, image.ImageIsCurrentOpts{
		RegistryUsername: username,
		RegistryPassword: secret,
	})
	if err != nil {
		return err
	}
	if !current {
		return fmt.Errorf("%w: the published image is not current", errUnexpected)
	}
	return nil
}

// fixture returns the platform variants of an image.
func fixture() []*core.Container {
	return []*core.Container{
		core.NewContainer(core.ContainerOpts{Platform: "linux/amd64"}).From(fixtureImage),
		core.NewContainer(core.ContainerOpts{Platform: "linux/arm64"}).From(fixtureImage),
	}
}

// expectTags verifies that a repository holds the tags in any order and does not
// hold another tag.
func expectTags(ctx context.Context, service *core.Service, repository string, tags []string) error {
	out, err := crane(ctx, service, "ls", repository)
	if err != nil {
		return fmt.Errorf("list tags: %w", err)
	}
	got, want := strings.Fields(out), slices.Clone(tags)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		return fmt.Errorf("%w: tags %v, want %v", errUnexpected, got, want)
	}
	return nil
}

// crane runs a crane command against the registry service.
func crane(ctx context.Context, service *core.Service, args ...string) (string, error) {
	out, err := core.NewContainer().
		From(craneImage).
		WithServiceBinding("registry", service).
		// The cache key of a command does not cover the contents of the
		// registry, so each read needs a key of its own.
		WithEnvVariable("CACHE_BUSTER", time.Now().String()).
		WithExec(append([]string{"crane"}, append(args, "--insecure")...)).
		Stdout(ctx)
	return strings.TrimSpace(out), err
}
