// Package tests implements fixture-based tests for the goreleaser toolchain
// module. The architecture lookup has fast unit tests in the module's release
// subpackage; these exercise the engine-backed functions against a synthetic
// fixture.
package tests

import (
	"context"
	"errors"
	"fmt"

	"dagger.io/dagger/core"

	"dagger/tests/internal/dagger/clients/goreleaser"
)

// Tests exercises the goreleaser toolchain.
type Tests struct{}

// fixture returns the synthetic project with a valid .goreleaser.yaml.
func (t *Tests) fixture() *core.Directory {
	return core.NewCurrentModule().Source().Directory("testdata/fixture")
}

// All runs every test in sequence and reports the first failure.
func (t *Tests) All(ctx context.Context) error {
	cases := []struct {
		name string
		fn   func(context.Context) error
	}{
		{"check-valid", t.CheckValid},
		{"check-invalid", t.CheckInvalid},
		{"with-cosign-installs", t.WithCosignInstalls},
		{"with-syft-installs", t.WithSyftInstalls},
	}
	for _, tc := range cases {
		if err := tc.fn(ctx); err != nil {
			return fmt.Errorf("%s: %w", tc.name, err)
		}
	}
	return nil
}

// fixtureRemote is a fake origin URL; goreleaser check needs a remote
// configured to resolve version/ref templates (it does not fetch it).
const fixtureRemote = "https://github.com/example/fixture.git"

// CheckValid verifies a valid .goreleaser.yaml passes `goreleaser check`.
func (t *Tests) CheckValid(ctx context.Context) error {
	return checkError(ctx, goreleaser.New(goreleaser.GoreleaserOpts{
		Source:    t.fixture(),
		RemoteURL: fixtureRemote,
	}).Check())
}

// CheckInvalid verifies a malformed .goreleaser.yaml fails the check. The
// remote is configured so the only reason for failure is the bad config.
func (t *Tests) CheckInvalid(ctx context.Context) error {
	bad := core.NewDirectory().WithNewFile(".goreleaser.yaml", "version: 2\nbuilds: not-a-list\n")
	passed, err := goreleaser.New(goreleaser.GoreleaserOpts{
		Source:    bad,
		RemoteURL: fixtureRemote,
	}).Check().Pass(ctx)
	if err != nil {
		return err
	}
	if passed {
		return fmt.Errorf("expected goreleaser check to reject an invalid config")
	}
	return nil
}

// debianImage is a neutral base used to verify the installed cosign and syft
// binaries are runnable outside their own images.
const debianImage = "ghcr.io/macropower/mirror/debian:13-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979" // renovate: datasource=docker depName=ghcr.io/macropower/mirror/debian

// WithCosignInstalls verifies the cosign binary installed by the goreleaser
// toolchain is runnable in another image.
func (t *Tests) WithCosignInstalls(ctx context.Context) error {
	_, err := goreleaser.New(goreleaser.GoreleaserOpts{Source: t.fixture()}).
		WithCosign(core.NewContainer().From(debianImage)).
		WithExec([]string{"cosign", "version"}).
		Sync(ctx)
	return err
}

// WithSyftInstalls verifies the syft binary installed by the goreleaser
// toolchain is runnable in another image.
func (t *Tests) WithSyftInstalls(ctx context.Context) error {
	_, err := goreleaser.New(goreleaser.GoreleaserOpts{Source: t.fixture()}).
		WithSyft(core.NewContainer().From(debianImage)).
		WithExec([]string{"syft", "version"}).
		Sync(ctx)
	return err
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
