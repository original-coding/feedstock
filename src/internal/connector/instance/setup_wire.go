package instance

import (
	"context"

	"github.com/original-coding/feedstock/src/internal/connector/setup"
)

// setupRunner returns the configured setup hook, or an adapter over the setup
// package when no hook was injected by the command entry point.
func (c *runContext) setupRunner() SetupFunc {
	if c.opts.Setup != nil {
		return c.opts.Setup
	}
	return func(ctx context.Context, req SetupRequest) int {
		opts := []setup.Option{
			setup.WithIO(req.IO.Stdin, req.IO.Stdout, req.IO.Stderr),
			setup.WithEnv(req.Env),
			setup.WithStdinTTY(req.StdinIsTTY),
			setup.WithContext(ctx),
		}
		if req.Instance != nil {
			opts = append(opts, setup.WithDataDir(req.Instance.DataDir), setup.WithInstallEnvPath(req.Instance.EnvPath))
		}
		if c.opts.Version != "" {
			opts = append(opts, setup.WithReleaseVersion(c.opts.Version))
		}
		return setup.Run(req.Args, opts...)
	}
}

// caRunner returns the configured CA hook, or an adapter over setup.RunCA.
func (c *runContext) caRunner() CAFunc {
	if c.opts.CA != nil {
		return c.opts.CA
	}
	return func(ctx context.Context, req CARequest) int {
		opts := []setup.Option{
			setup.WithIO(req.IO.Stdin, req.IO.Stdout, req.IO.Stderr),
			setup.WithEnv(req.Env),
			setup.WithStdinTTY(req.StdinIsTTY),
			setup.WithContext(ctx),
		}
		if req.Instance != nil {
			opts = append(opts, setup.WithDataDir(req.Instance.DataDir), setup.WithInstallEnvPath(req.Instance.EnvPath))
		}
		if c.opts.Version != "" {
			opts = append(opts, setup.WithReleaseVersion(c.opts.Version))
		}
		return setup.RunCA(req.Args, opts...)
	}
}
