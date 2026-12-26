// Package tests implements fixture-based tests for the zizmor toolchain module.
// A clean workflow set must pass the lint; a workflow with a template-injection
// finding (a stable offline zizmor audit) must fail it.
package tests

import (
	"context"
	"errors"
	"fmt"

	"dagger.io/dagger/core"

	"dagger/tests/internal/dagger/clients/zizmor"
)

// Tests exercises the zizmor toolchain.
type Tests struct{}

// fixture returns the named fixture project under testdata.
func (t *Tests) fixture(name string) *core.Directory {
	return core.NewCurrentModule().Source().Directory("testdata/" + name)
}

// All runs every test in sequence and reports the first failure.
func (t *Tests) All(ctx context.Context) error {
	cases := []struct {
		name string
		fn   func(context.Context) error
	}{
		{"lint-clean", t.LintClean},
		{"lint-detects-issue", t.LintDetectsIssue},
		{"lint-no-config", t.LintNoConfig},
	}
	for _, tc := range cases {
		if err := tc.fn(ctx); err != nil {
			return fmt.Errorf("%s: %w", tc.name, err)
		}
	}
	return nil
}

// LintClean verifies a finding-free workflow set passes the lint.
func (t *Tests) LintClean(ctx context.Context) error {
	return checkError(ctx, zizmor.New(zizmor.ZizmorOpts{Source: t.fixture("clean")}).Lint())
}

// LintDetectsIssue verifies a workflow with a template-injection finding fails
// the lint, proving zizmor runs and its exit code is honored.
func (t *Tests) LintDetectsIssue(ctx context.Context) error {
	passed, err := zizmor.New(zizmor.ZizmorOpts{Source: t.fixture("dirty")}).Lint().Pass(ctx)
	if err != nil {
		return err
	}
	if passed {
		return fmt.Errorf("expected zizmor lint to flag the template-injection workflow")
	}
	return nil
}

// LintNoConfig verifies that a project with no zizmor config file lints against
// zizmor's built-in defaults and passes, rather than erroring on a missing
// config. This is the "droppable into any consumer" path.
func (t *Tests) LintNoConfig(ctx context.Context) error {
	return checkError(ctx, zizmor.New(zizmor.ZizmorOpts{Source: t.fixture("no-config")}).Lint())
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
