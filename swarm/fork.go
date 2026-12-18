// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// ForkTaskConfig holds validated configuration for `ax-swarm fork-task`.
type ForkTaskConfig struct {
	From        string
	To          string
	Workspace   string
	Gateway     string
	Goal        string
	Atespace    string
	KubeContext string
	Server      string
	AXBin       string
	Timeout     time.Duration
}

// ForkedTaskManifest builds the AX Task manifest for a Task forked from an
// existing worker Task.
func ForkedTaskManifest(name, workspace, gateway, from, goal string) map[string]any {
	if strings.TrimSpace(goal) == "" {
		goal = fmt.Sprintf("Forked from %s", from)
	}
	spec := map[string]any{
		"workspace": map[string]any{"name": workspace},
		"goal":      map[string]any{"text": goal},
		"config": map[string]any{
			"swarm":      workspace,
			"forkedFrom": from,
		},
		"debug": true,
	}
	if gateway != "" {
		spec["gateway"] = map[string]any{"name": gateway}
	}
	return map[string]any{
		"apiVersion": "ax.io/v1alpha1",
		"kind":       "Task",
		"metadata":   map[string]any{"name": name},
		"spec":       spec,
	}
}

func parseForkTaskArgs(args []string, axRoot string, stderr io.Writer) (ForkTaskConfig, error) {
	var cfg ForkTaskConfig
	timeout := timeoutFlag(5 * time.Minute)

	fs := flag.NewFlagSet("ax-swarm fork-task", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: ax-swarm fork-task [flags]

Creates a new worker AX Task seeded with the uncommitted git diff from an existing Task:
  1. Exports the patch from --from over ax ssh (git add -A && git diff --binary HEAD).
  2. Creates and resumes a fresh AX Task (--to) from --workspace (and optional --gateway).
  3. Applies the patch to --to's /workspace working tree via ax ssh git apply (leaving HEAD at baseline so subsequent verify-task exports the cumulative diff).

Flags:
`)
		fs.PrintDefaults()
	}

	fs.StringVar(&cfg.From, "from", "", "source AX Task name to copy diff from (required)")
	fs.StringVar(&cfg.To, "to", "", "new AX Task name to create and seed (required)")
	fs.StringVar(&cfg.Workspace, "workspace", "", "shared AX Workspace name (required)")
	fs.StringVar(&cfg.Gateway, "gateway", "", "optional AX Gateway name for the new Task")
	fs.StringVar(&cfg.Goal, "goal", "", "goal text for the new AX Task (default: 'Forked from <from>')")
	fs.StringVar(&cfg.Atespace, "atespace", "default", "AX atespace name")
	fs.StringVar(&cfg.KubeContext, "context", "", "kubeconfig context (default: active context)")
	fs.StringVar(&cfg.Server, "server", strings.TrimSpace(os.Getenv("AX_SERVER")), "AX API server address")
	fs.StringVar(&cfg.AXBin, "ax-bin", defaultAXBin(axRoot), "path to ax CLI binary")
	fs.Var(&timeout, "timeout", "fork timeout as Go duration or seconds")

	if err := fs.Parse(args); err != nil {
		return ForkTaskConfig{}, err
	}
	if fs.NArg() > 0 {
		return ForkTaskConfig{}, fmt.Errorf("unexpected positional arguments: %s", strings.Join(fs.Args(), " "))
	}
	cfg.Timeout = time.Duration(timeout)
	return cfg, nil
}

func validateForkTaskConfig(cfg *ForkTaskConfig) error {
	if cfg.From == "" || !atespaceRe.MatchString(cfg.From) {
		return fmt.Errorf("--from %q must be a valid AX Task name", cfg.From)
	}
	if cfg.To == "" || !atespaceRe.MatchString(cfg.To) {
		return fmt.Errorf("--to %q must be a valid RFC 1123 AX Task name (max 63 chars)", cfg.To)
	}
	if cfg.To == cfg.From {
		return fmt.Errorf("--to %q must differ from --from", cfg.To)
	}
	if cfg.Workspace == "" || !atespaceRe.MatchString(cfg.Workspace) {
		return fmt.Errorf("--workspace %q must be a valid AX Workspace name", cfg.Workspace)
	}
	if cfg.Gateway != "" && !atespaceRe.MatchString(cfg.Gateway) {
		return fmt.Errorf("--gateway %q must be a valid AX Gateway name", cfg.Gateway)
	}
	if !atespaceRe.MatchString(cfg.Atespace) {
		return fmt.Errorf("--atespace %q is invalid", cfg.Atespace)
	}
	return nil
}

// ForkTask exports the diff from cfg.From, creates and resumes cfg.To, and
// applies the patch into cfg.To's /workspace working tree.
func ForkTask(ctx context.Context, ax *AX, cfg ForkTaskConfig, stdout, stderr io.Writer) error {
	// 1. Export diff from the source Task.
	patchOut, patchErr, err := ax.SSH(
		ctx,
		cfg.From,
		nil,
		"sh", "-lc", "cd /workspace && git -c safe.directory='*' add -A && git -c safe.directory='*' diff --binary HEAD",
	)
	if err != nil {
		detail := strings.TrimSpace(patchErr)
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("export diff from %s: %s", cfg.From, detail)
	}

	// 2. Create the target Task from the shared Workspace.
	manifest := ForkedTaskManifest(cfg.To, cfg.Workspace, cfg.Gateway, cfg.From, cfg.Goal)
	if err := ax.Create(ctx, manifest); err != nil {
		return fmt.Errorf("create forked task %s: %w", cfg.To, err)
	}

	cleanupOnErr := func() {
		delCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if delErr := ax.Delete(delCtx, "task", cfg.To); delErr != nil && !isNotFound(delErr) {
			fmt.Fprintf(stderr, "ax-swarm fork-task: warning: cleanup %s: %v\n", cfg.To, delErr)
		}
	}

	// 3. Resume the target Task and wait until it is Running.
	if err := ax.Resume(ctx, cfg.To); err != nil {
		cleanupOnErr()
		return fmt.Errorf("resume forked task %s: %w", cfg.To, err)
	}

	// 4. Apply exported patch to the target Task's working tree (leaving HEAD at baseline).
	if strings.TrimSpace(patchOut) != "" {
		applyOut, applyErr, err := ax.SSH(
			ctx,
			cfg.To,
			[]byte(patchOut),
			"sh", "-lc", "cd /workspace && git -c safe.directory='*' apply",
		)
		if err != nil {
			cleanupOnErr()
			detail := strings.TrimSpace(applyErr)
			if detail == "" {
				detail = strings.TrimSpace(applyOut)
			}
			if detail == "" {
				detail = err.Error()
			}
			return fmt.Errorf("apply patch in %s: %s", cfg.To, detail)
		}
	}

	fmt.Fprintf(stdout, "forked %s from %s (Running, %d bytes patched)\n", cfg.To, cfg.From, len(patchOut))
	return nil
}

func runForkTask(args []string, stdout, stderr io.Writer) int {
	axRoot := defaultAXRoot()
	cfg, err := parseForkTaskArgs(args, axRoot, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if err := validateForkTaskConfig(&cfg); err != nil {
		fmt.Fprintf(stderr, "ax-swarm fork-task: %v\n", err)
		return 2
	}
	resolvedAX, err := exec.LookPath(cfg.AXBin)
	if err != nil {
		fmt.Fprintf(stderr, "ax-swarm fork-task: ax binary %q not found: %v\n", cfg.AXBin, err)
		return 1
	}
	cfg.AXBin = resolvedAX

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	axClient := newAX(cfg.AXBin, cfg.Atespace, cfg.KubeContext, cfg.Server)
	if err := ForkTask(ctx, axClient, cfg, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "ax-swarm fork-task: %v\n", err)
		return 1
	}
	return 0
}
