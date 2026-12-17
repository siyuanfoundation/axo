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
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// maxTaskConfigBytes is AX's 16 KiB JSON limit for Task.spec.config.
const maxTaskConfigBytes = 16 * 1024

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

// VerifierTaskParams holds the inputs embedded in a self-contained verifier Task.
type VerifierTaskParams struct {
	Name          string
	Workspace     string
	Worker        string
	Gateway       string
	Patch         []byte
	VerifyScript  []byte
	ScriptExt     string // e.g. ".py" or ".sh"
	VerifyCmd     string
	ForceCompress bool // for tests; normally auto-selected when needed to fit 16 KiB
}

func gzipBytes(in []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(in); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// buildVerifierConfig encodes the patch and optional verify script into
// Task.spec.config, matching ax/examples/verifier (`patchB64` in $AX_CONFIG_FILE).
// If plain base64 exceeds AX's 16 KiB spec.config limit, it automatically
// gzip-compresses payloads into `patchGzipB64` / `verifyScriptGzipB64`.
func buildVerifierConfig(p VerifierTaskParams) (map[string]any, error) {
	makeCfg := func(compress bool) (map[string]any, error) {
		cfg := map[string]any{
			"role":   "verifier",
			"worker": p.Worker,
		}
		if len(p.Patch) > 0 {
			if compress {
				gz, err := gzipBytes(p.Patch)
				if err != nil {
					return nil, fmt.Errorf("compress patch: %w", err)
				}
				cfg["patchGzipB64"] = base64.StdEncoding.EncodeToString(gz)
			} else {
				cfg["patchB64"] = base64.StdEncoding.EncodeToString(p.Patch)
			}
		}
		if len(p.VerifyScript) > 0 {
			if compress {
				gz, err := gzipBytes(p.VerifyScript)
				if err != nil {
					return nil, fmt.Errorf("compress verify script: %w", err)
				}
				cfg["verifyScriptGzipB64"] = base64.StdEncoding.EncodeToString(gz)
			} else {
				cfg["verifyScriptB64"] = base64.StdEncoding.EncodeToString(p.VerifyScript)
			}
		}
		return cfg, nil
	}

	if !p.ForceCompress {
		cfg, err := makeCfg(false)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			return nil, err
		}
		if len(raw) <= maxTaskConfigBytes {
			return cfg, nil
		}
	}

	cfg, err := makeCfg(true)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxTaskConfigBytes {
		return nil, fmt.Errorf("verifier spec.config is %d bytes even after gzip compression (exceeds AX's %d-byte limit)", len(raw), maxTaskConfigBytes)
	}
	return cfg, nil
}

// buildVerifierCommands builds the self-contained spec.commands script that
// reads patch/script from $AX_CONFIG_FILE, applies the patch cleanly, runs the
// verification check writing to $AX_OUTPUT_FILE, and records the exit code in
// /workspace/.ax/verify.rc so ax-runner writes /workspace/.ax/task-done.
func buildVerifierCommands(p VerifierTaskParams) []string {
	var runLine string
	switch {
	case len(p.VerifyScript) > 0 && p.VerifyCmd != "":
		runLine = fmt.Sprintf("(%s) < /workspace/.ax/verify_script", p.VerifyCmd)
	case len(p.VerifyScript) > 0 && strings.EqualFold(p.ScriptExt, ".py"):
		runLine = "python3 /workspace/.ax/verify_script"
	case len(p.VerifyScript) > 0:
		runLine = "sh /workspace/.ax/verify_script"
	default:
		runLine = p.VerifyCmd
	}

	script := fmt.Sprintf(`cd /workspace
if python3 -c 'import base64, gzip, json, os, subprocess
cfg = json.load(open(os.environ["AX_CONFIG_FILE"]))
patch = b""
if cfg.get("patchGzipB64"):
    patch = gzip.decompress(base64.b64decode(cfg["patchGzipB64"]))
elif cfg.get("patchB64"):
    patch = base64.b64decode(cfg["patchB64"])
if patch:
    subprocess.run(["git", "-c", "safe.directory=*", "apply"], input=patch, check=True)
script = b""
if cfg.get("verifyScriptGzipB64"):
    script = gzip.decompress(base64.b64decode(cfg["verifyScriptGzipB64"]))
elif cfg.get("verifyScriptB64"):
    script = base64.b64decode(cfg["verifyScriptB64"])
if script:
    os.makedirs("/workspace/.ax", exist_ok=True)
    open("/workspace/.ax/verify_script", "wb").write(script)
' > "$AX_OUTPUT_FILE" 2>&1; then
  %s >> "$AX_OUTPUT_FILE" 2>&1
  echo $? > /workspace/.ax/verify.rc
else
  echo 2 > /workspace/.ax/verify.rc
fi`, runLine)

	return []string{"sh", "-c", script}
}

// VerifierTaskManifest builds the self-contained AX Task manifest for an
// isolated verifier. Patch and optional verify script are embedded in
// spec.config ($AX_CONFIG_FILE) and applied inside spec.commands. When gateway
// is empty, no spec.gateway is attached (zero external egress).
func VerifierTaskManifest(p VerifierTaskParams) (map[string]any, error) {
	cfg, err := buildVerifierConfig(p)
	if err != nil {
		return nil, err
	}
	spec := map[string]any{
		"workspace": map[string]any{"name": p.Workspace},
		"goal":      map[string]any{"text": fmt.Sprintf("Isolated verifier for %s", p.Worker)},
		"config":    cfg,
		"debug":     true,
		"commands":  buildVerifierCommands(p),
	}
	if p.Gateway != "" {
		spec["gateway"] = map[string]any{"name": p.Gateway}
	}
	return map[string]any{
		"apiVersion": "ax.io/v1alpha1",
		"kind":       "Task",
		"metadata":   map[string]any{"name": p.Name},
		"spec":       spec,
	}, nil
}

func parseVerifyTaskArgs(args []string, axRoot string, stderr io.Writer) (VerifyTaskConfig, error) {
	var cfg VerifyTaskConfig
	timeout := timeoutFlag(5 * time.Minute)

	fs := flag.NewFlagSet("ax-swarm verify-task", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: ax-swarm verify-task [flags] [-- <verify-cmd...>]

Baseline clean-environment verifier (no AX API changes, matching ax/examples/verifier):
  1. Exports the candidate patch from --worker over ax ssh (git diff --binary HEAD).
  2. Creates and resumes a self-contained verifier AX Task from --workspace (zero egress
     by default) with the patch (and optional --verify-script) in spec.config ($AX_CONFIG_FILE).
  3. The verifier Task's spec.commands applies the patch, runs --verify-script (via python3
     for .py, sh otherwise, or stdin to <verify-cmd> if both are set) or <verify-cmd>,
     writes output to $AX_OUTPUT_FILE and exit code to /workspace/.ax/verify.rc.
  4. Waits for /workspace/.ax/task-done, reads output and exit code, deletes the verifier
     Task on exit (unless --keep is set), and exits with the check's exit code.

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
	fs.StringVar(&cfg.VerifyScript, "verify-script", "", "path to a local verification script passed via Task spec.config (runs via python3 for .py, sh otherwise, or stdin to --cmd/<verify-cmd>)")
	fs.StringVar(&cfg.VerifyCmd, "cmd", "", "verification shell command run in /workspace (alternative to trailing args; overrides --verify-script interpreter when both are set)")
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

func waitForVerifierDone(ctx context.Context, ax *AX, taskName string) error {
	poll := ax.PollInterval
	if poll <= 0 {
		poll = time.Second
	}
	for {
		_, _, err := ax.SSH(ctx, taskName, nil, "test", "-f", "/workspace/.ax/task-done")
		if err == nil {
			return nil
		}
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("timed out waiting for /workspace/.ax/task-done on %s: %w", taskName, ctx.Err())
		case <-timer.C:
		}
	}
}

// VerifyTask executes the baseline clean-environment verification protocol:
// export diff from worker -> create & resume self-contained verifier Task with
// patch in spec.config ($AX_CONFIG_FILE) -> wait for /workspace/.ax/task-done
// -> read /workspace/.ax/verify.rc and /workspace/.ax/output -> cleanup.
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

	var scriptBytes []byte
	var scriptExt string
	if cfg.VerifyScript != "" {
		var rerr error
		scriptBytes, rerr = os.ReadFile(expandHome(cfg.VerifyScript))
		if rerr != nil {
			return 2, fmt.Errorf("read verify script %s: %w", cfg.VerifyScript, rerr)
		}
		if strings.HasSuffix(strings.ToLower(cfg.VerifyScript), ".py") {
			scriptExt = ".py"
		}
	}

	// 2. Create a self-contained verifier Task with patch/script in spec.config.
	manifest, err := VerifierTaskManifest(VerifierTaskParams{
		Name:         cfg.Name,
		Workspace:    cfg.Workspace,
		Worker:       cfg.Worker,
		Gateway:      cfg.Gateway,
		Patch:        []byte(patchOut),
		VerifyScript: scriptBytes,
		ScriptExt:    scriptExt,
		VerifyCmd:    cfg.VerifyCmd,
	})
	if err != nil {
		return 2, fmt.Errorf("build verifier manifest %s: %w", cfg.Name, err)
	}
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

	// 3. Resume verifier Task (spec.commands applies patch & runs check automatically).
	if err := ax.Resume(ctx, cfg.Name); err != nil {
		return 2, fmt.Errorf("resume verifier task %s: %w", cfg.Name, err)
	}

	// 4. Wait for ax-runner's /workspace/.ax/task-done marker.
	if err := waitForVerifierDone(ctx, ax, cfg.Name); err != nil {
		return 2, err
	}

	// 5. Read /workspace/.ax/verify.rc and /workspace/.ax/output.
	rcOut, rcErr, err := ax.SSH(ctx, cfg.Name, nil, "cat", "/workspace/.ax/verify.rc")
	if err != nil {
		detail := strings.TrimSpace(rcErr)
		if detail == "" {
			detail = err.Error()
		}
		return 2, fmt.Errorf("read /workspace/.ax/verify.rc from %s: %s", cfg.Name, detail)
	}
	verifyOut, outErr, err := ax.SSH(ctx, cfg.Name, nil, "cat", "/workspace/.ax/output")
	if err != nil {
		detail := strings.TrimSpace(outErr)
		if detail == "" {
			detail = err.Error()
		}
		return 2, fmt.Errorf("read /workspace/.ax/output from %s: %s", cfg.Name, detail)
	}

	if verifyOut != "" {
		_, _ = io.WriteString(stdout, verifyOut)
		if !strings.HasSuffix(verifyOut, "\n") {
			_, _ = io.WriteString(stdout, "\n")
		}
	}

	rc, parseErr := strconv.Atoi(strings.TrimSpace(rcOut))
	if parseErr != nil {
		return 2, fmt.Errorf("parse /workspace/.ax/verify.rc %q: %w", strings.TrimSpace(rcOut), parseErr)
	}
	return rc, nil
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
