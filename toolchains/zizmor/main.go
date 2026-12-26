// Zizmor lints GitHub Actions workflows for security issues using zizmor.
package zizmor

import (
	"context"
	"errors"

	"dagger.io/dagger/core"
)

const (
	defaultImage = "ghcr.io/zizmorcore/zizmor:1.33.1" // renovate: datasource=docker depName=ghcr.io/zizmorcore/zizmor

	defaultWorkflowsDir = ".github/workflows"
)

// ErrSourceRequired indicates that the caller passed neither a source directory
// nor a workspace to read one from.
var ErrSourceRequired = errors.New("source or workspace is required")

// Zizmor lints GitHub Actions workflows for security issues using zizmor.
// Create instances with [New].
type Zizmor struct {
	// Project source directory.
	Source *core.Directory
	// zizmor container image reference.
	Image string
	// Path to the zizmor config file, relative to the source root. When empty,
	// zizmor auto-discovers a config (e.g. .github/zizmor.yml) or falls back to
	// its built-in audit defaults, so the module drops into projects that have
	// no config file.
	ConfigPath string
	// Directory of workflows to lint, relative to the source root.
	WorkflowsDir string
}

// New creates a new [Zizmor] module.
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
	// zizmor container image.
	// +optional
	image string,
	// Path to the zizmor config file, relative to the source root. When empty,
	// zizmor auto-discovers a config or uses its built-in defaults.
	// +optional
	configPath string,
	// Directory of workflows to lint, relative to the source root.
	// +optional
	workflowsDir string,
) (*Zizmor, error) {
	if source == nil {
		if ws == nil {
			return nil, ErrSourceRequired
		}
		source = ws.Directory("/")
	}
	if image == "" {
		image = defaultImage
	}
	if workflowsDir == "" {
		workflowsDir = defaultWorkflowsDir
	}
	return &Zizmor{
		Source:       source,
		Image:        image,
		ConfigPath:   configPath,
		WorkflowsDir: workflowsDir,
	}, nil
}

// LintBase returns the zizmor container with the project source mounted at
// /src. It is exposed so consumers can wrap it (e.g. with a cache-bust) for
// benchmarks without pulling in another toolchain dependency.
func (m *Zizmor) LintBase() *core.Container {
	return core.NewContainer().
		From(m.Image).
		WithMountedDirectory("/src", m.Source).
		WithWorkdir("/src")
}

// Lint runs zizmor against the workflows directory. The config file is passed
// only when [Zizmor.ConfigPath] is set; otherwise zizmor auto-discovers a
// config or uses its built-in defaults.
//
// +check
func (m *Zizmor) Lint(ctx context.Context) error {
	args := []string{"zizmor", m.WorkflowsDir}
	if m.ConfigPath != "" {
		args = append(args, "--config", m.ConfigPath)
	}
	_, err := m.LintBase().WithExec(args).Sync(ctx)
	return err
}
