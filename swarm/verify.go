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

// VerifyTaskConfig holds validated configuration for `ax-swarm verify-task`.
type VerifyTaskConfig struct {
	Worker       string
	Workspace    string
	Name         string
	Gateway      string
	Atespace     string
	KubeContext  string
	Server       string
	AXBin        string
	VerifyScript string
	VerifyCmd    string
	SavePatch    string
	Keep         bool
	Timeout      time.Duration
}

// VerifierTaskManifest builds the AX Task manifest for an isolated verifier.
// When gateway is empty, no spec.gateway is attached (zero external egress).
func VerifierTaskManifest(name, workspace, worker, gateway string) map[string]any {
	spec := map[string]any{
		"workspace": map[string]any{"name": workspace},
		"goal":      map[string]any{"text": fmt.Sprintf("Isolated verifier for %s", worker)},
		"config": map[string]any{
			"role":   "verifier",
			"worker": worker,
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

func parseVerifyTaskArgs(args []string, axRoot string, stderr io.Writer) (VerifyTaskConfig, error) {
	var cfg VerifyTaskConfig
	timeout := timeoutFlag(5 * time.Minute)

	fs := flag.NewFlagSet("ax-swarm verify-task", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: ax-swarm verify-task [flags] [-- <verify-cmd...>]

Baseline clean-environment verifier (no AX API changes):
  1. Exports the candidate patch from --worker over ax ssh (git diff --binary HEAD).
  2. Creates and resumes a fresh AX Task from --workspace (zero egress by default).
  3. Applies the patch via ax ssh git apply and runs --verify-script (via python3 -
     for .py, sh -s otherwise, or piped to stdin of <verify-cmd> if both are set)
     or <verify-cmd> via sh -lc "cd /workspace && <verify-cmd>".
  4. Deletes the verifier Task on exit (unless --keep is set) and exits with the check's exit code.

Flags:
`)
		fs.PrintDefaults()
	}

	fs.StringVar(&cfg.Worker, "worker", "", "source worker AX Task name to export diff from (required)")
	fs.StringVar(&cfg.Workspace, "workspace", "", "clean AX Workspace name for the verifier Task (required)")
	fs.StringVar(&cfg.Name, "name", "", "verifier AX Task name (default: <worker>-v)")
	fs.StringVar(&cfg.Gateway, "gateway", "", "optional AX Gateway for verifier Task (default: none / zero egress)")
	fs.StringVar(&cfg.Atespace, "atespace", "default", "AX atespace name")
	fs.StringVar(&cfg.KubeContext, "context", "", "kubeconfig context (default: active context)")
	fs.StringVar(&cfg.Server, "server", strings.TrimSpace(os.Getenv("AX_SERVER")), "AX API server address")
	fs.StringVar(&cfg.AXBin, "ax-bin", defaultAXBin(axRoot), "path to ax CLI binary")
	fs.StringVar(&cfg.VerifyScript, "verify-script", "", "path to a local verification script piped over ax ssh stdin (runs via python3 - for .py, sh -s otherwise, or stdin to --cmd/<verify-cmd>)")
	fs.StringVar(&cfg.VerifyCmd, "cmd", "", "verification shell command run via sh -lc in /workspace (alternative to trailing args; overrides --verify-script interpreter when both are set)")
	fs.StringVar(&cfg.SavePatch, "save-patch", "", "optional local file path to save the exported worker patch")
	fs.BoolVar(&cfg.Keep, "keep", false, "keep the verifier Task after verification completes")
	fs.Var(&timeout, "timeout", "verification timeout as Go duration or seconds")

	if err := fs.Parse(args); err != nil {
		return VerifyTaskConfig{}, err
	}
	cfg.Timeout = time.Duration(timeout)
	if fs.NArg() > 0 {
		trailing := strings.TrimSpace(strings.Join(fs.Args(), " "))
		if cfg.VerifyCmd != "" && trailing != "" {
			return VerifyTaskConfig{}, fmt.Errorf("use either --cmd or trailing command args, not both")
		}
		if trailing != "" {
			cfg.VerifyCmd = trailing
		}
	}
	return cfg, nil
}

func validateVerifyTaskConfig(cfg *VerifyTaskConfig) error {
	if cfg.Worker == "" || !atespaceRe.MatchString(cfg.Worker) {
		return fmt.Errorf("--worker %q must be a valid AX Task name", cfg.Worker)
	}
	if cfg.Workspace == "" || !atespaceRe.MatchString(cfg.Workspace) {
		return fmt.Errorf("--workspace %q must be a valid AX Workspace name", cfg.Workspace)
	}
	if cfg.Name == "" {
		base := cfg.Worker
		if len(base) > 61 {
			base = strings.TrimRight(base[:61], "-")
		}
		cfg.Name = base + "-v"
	}
	if !atespaceRe.MatchString(cfg.Name) {
		return fmt.Errorf("--name %q must be a valid RFC 1123 AX Task name (max 63 chars)", cfg.Name)
	}
	if cfg.Name == cfg.Worker {
		return fmt.Errorf("--name %q must differ from --worker", cfg.Name)
	}
	if cfg.Gateway != "" && !atespaceRe.MatchString(cfg.Gateway) {
		return fmt.Errorf("--gateway %q must be a valid AX Gateway name", cfg.Gateway)
	}
	if !atespaceRe.MatchString(cfg.Atespace) {
		return fmt.Errorf("--atespace %q is invalid", cfg.Atespace)
	}
	if cfg.VerifyScript == "" && cfg.VerifyCmd == "" {
		return fmt.Errorf("provide --verify-script or a verification command (-- <cmd> or --cmd)")
	}
	if cfg.VerifyScript != "" {
		info, err := os.Stat(expandHome(cfg.VerifyScript))
		if err != nil {
			return fmt.Errorf("--verify-script: %w", err)
		}
		if info.IsDir() {
			return fmt.Errorf("--verify-script %q is a directory", cfg.VerifyScript)
		}
	}
	return nil
}

// VerifyTask executes the baseline clean-environment verification protocol:
// export diff from worker -> create & resume clean verifier Task -> apply diff -> run check -> cleanup.
func VerifyTask(ctx context.Context, ax *AX, cfg VerifyTaskConfig, stdout, stderr io.Writer) (int, error) {
	// 1. Export diff from the worker sandbox.
	patchOut, patchErr, err := ax.SSH(
		ctx,
		cfg.Worker,
		nil,
		"sh", "-lc", "cd /workspace && git -c safe.directory='*' add -A && git -c safe.directory='*' diff --binary HEAD",
	)
	if err != nil {
		detail := strings.TrimSpace(patchErr)
		if detail == "" {
			detail = err.Error()
		}
		return 2, fmt.Errorf("export diff from worker %s: %s", cfg.Worker, detail)
	}
	if cfg.SavePatch != "" {
		if werr := os.WriteFile(expandHome(cfg.SavePatch), []byte(patchOut), 0o644); werr != nil {
			return 2, fmt.Errorf("save patch to %s: %w", cfg.SavePatch, werr)
		}
	}

	// 2. Create a fresh verifier Task from the clean Workspace (no Gateway unless specified).
	manifest := VerifierTaskManifest(cfg.Name, cfg.Workspace, cfg.Worker, cfg.Gateway)
	if err := ax.Create(ctx, manifest); err != nil {
		return 2, fmt.Errorf("create verifier task %s: %w", cfg.Name, err)
	}
	if !cfg.Keep {
		defer func() {
			delCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if delErr := ax.Delete(delCtx, "task", cfg.Name); delErr != nil && !isNotFound(delErr) {
				fmt.Fprintf(stderr, "ax-swarm verify-task: warning: delete %s: %v\n", cfg.Name, delErr)
			}
		}()
	}

	// 3. Resume verifier Task.
	if err := ax.Resume(ctx, cfg.Name); err != nil {
		return 2, fmt.Errorf("resume verifier task %s: %w", cfg.Name, err)
	}

	// 4. Apply exported patch inside the clean verifier Task.
	if strings.TrimSpace(patchOut) != "" {
		applyOut, applyErr, err := ax.SSH(
			ctx,
			cfg.Name,
			[]byte(patchOut),
			"sh", "-lc", "cd /workspace && git -c safe.directory='*' apply",
		)
		if err != nil {
			detail := strings.TrimSpace(applyErr)
			if detail == "" {
				detail = strings.TrimSpace(applyOut)
			}
			if detail == "" {
				detail = err.Error()
			}
			return 2, fmt.Errorf("apply patch in verifier %s: %s", cfg.Name, detail)
		}
	}

	// 5. Run the verification check inside the verifier Task.
	var checkOut, checkErr string
	if cfg.VerifyScript != "" {
		scriptBytes, rerr := os.ReadFile(expandHome(cfg.VerifyScript))
		if rerr != nil {
			return 2, fmt.Errorf("read verify script %s: %w", cfg.VerifyScript, rerr)
		}
		if cfg.VerifyCmd != "" {
			checkOut, checkErr, err = ax.SSH(ctx, cfg.Name, scriptBytes, "sh", "-lc", "cd /workspace && "+cfg.VerifyCmd)
		} else if strings.HasSuffix(strings.ToLower(cfg.VerifyScript), ".py") {
			checkOut, checkErr, err = ax.SSH(ctx, cfg.Name, scriptBytes, "python3", "-")
		} else {
			checkOut, checkErr, err = ax.SSH(ctx, cfg.Name, scriptBytes, "sh", "-s")
		}
	} else {
		checkOut, checkErr, err = ax.SSH(ctx, cfg.Name, nil, "sh", "-lc", "cd /workspace && "+cfg.VerifyCmd)
	}

	if checkOut != "" {
		_, _ = io.WriteString(stdout, checkOut)
		if !strings.HasSuffix(checkOut, "\n") {
			_, _ = io.WriteString(stdout, "\n")
		}
	}
	if checkErr != "" {
		_, _ = io.WriteString(stderr, checkErr)
		if !strings.HasSuffix(checkErr, "\n") {
			_, _ = io.WriteString(stderr, "\n")
		}
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return 1, nil
	}
	return 0, nil
}

func runVerifyTask(args []string, stdout, stderr io.Writer) int {
	axRoot := defaultAXRoot()
	cfg, err := parseVerifyTaskArgs(args, axRoot, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if err := validateVerifyTaskConfig(&cfg); err != nil {
		fmt.Fprintf(stderr, "ax-swarm verify-task: %v\n", err)
		return 2
	}
	resolvedAX, err := exec.LookPath(cfg.AXBin)
	if err != nil {
		fmt.Fprintf(stderr, "ax-swarm verify-task: ax binary %q not found: %v\n", cfg.AXBin, err)
		return 1
	}
	cfg.AXBin = resolvedAX

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	axClient := newAX(cfg.AXBin, cfg.Atespace, cfg.KubeContext, cfg.Server)
	code, err := VerifyTask(ctx, axClient, cfg, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "ax-swarm verify-task: %v\n", err)
		return code
	}
	return code
}
