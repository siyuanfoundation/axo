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
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVerifierTaskManifest(t *testing.T) {
	patch := []byte("diff --git a/a.py b/a.py\n--- a/a.py\n+++ b/a.py\n@@ -1 +1 @@\n-x=1\n+x=2\n")
	m, err := VerifierTaskManifest(VerifierTaskParams{
		Name:      "demo-v-r1",
		Workspace: "demo",
		Worker:    "demo-r1",
		Patch:     patch,
		VerifyCmd: "python3 verify.py",
	})
	if err != nil {
		t.Fatalf("VerifierTaskManifest error: %v", err)
	}
	spec := m["spec"].(map[string]any)
	if _, hasGW := spec["gateway"]; hasGW {
		t.Fatalf("expected no gateway when empty (zero egress), got %#v", spec["gateway"])
	}
	if spec["debug"] != true {
		t.Fatalf("expected debug=true, got %#v", spec["debug"])
	}
	cfg := spec["config"].(map[string]any)
	decoded, err := base64.StdEncoding.DecodeString(cfg["patchB64"].(string))
	if err != nil || string(decoded) != string(patch) {
		t.Fatalf("patchB64 decoded = %q (err=%v), want %q", string(decoded), err, string(patch))
	}
	cmds := spec["commands"].([]string)
	if len(cmds) != 3 || cmds[0] != "sh" || !strings.Contains(cmds[2], "AX_CONFIG_FILE") || !strings.Contains(cmds[2], "/workspace/.ax/verify.rc") {
		t.Fatalf("unexpected commands: %#v", cmds)
	}

	mWithGW, err := VerifierTaskManifest(VerifierTaskParams{
		Name:      "demo-v-r1",
		Workspace: "demo",
		Worker:    "demo-r1",
		Gateway:   "eval-gw",
		VerifyCmd: "pytest",
	})
	if err != nil {
		t.Fatalf("VerifierTaskManifest(gateway) error: %v", err)
	}
	specGW := mWithGW["spec"].(map[string]any)
	gw, ok := specGW["gateway"].(map[string]any)
	if !ok || gw["name"] != "eval-gw" {
		t.Fatalf("expected gateway eval-gw, got %#v", specGW["gateway"])
	}
}

func TestVerifierTaskManifestAutoGzipForLargePatch(t *testing.T) {
	// 20 KiB of repetitive Python code exceeds 16 KiB raw base64 but compresses easily.
	bigPatch := []byte(strings.Repeat("+    x = score_pod(p, cap)  # optimization\n", 500))
	m, err := VerifierTaskManifest(VerifierTaskParams{
		Name:      "demo-v-big",
		Workspace: "demo",
		Worker:    "demo-r1",
		Patch:     bigPatch,
		VerifyCmd: "pytest",
	})
	if err != nil {
		t.Fatalf("VerifierTaskManifest(big) error: %v", err)
	}
	cfg := m["spec"].(map[string]any)["config"].(map[string]any)
	if _, hasRaw := cfg["patchB64"]; hasRaw {
		t.Fatalf("expected compressed patchGzipB64, got raw patchB64")
	}
	gzBytes, err := base64.StdEncoding.DecodeString(cfg["patchGzipB64"].(string))
	if err != nil {
		t.Fatalf("decode patchGzipB64: %v", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer zr.Close()
	got, err := io.ReadAll(zr)
	if err != nil || !bytes.Equal(got, bigPatch) {
		t.Fatalf("decompressed patch mismatch (len=%d, err=%v)", len(got), err)
	}
}

func TestVerifyTaskFlowWithConfigAndScript(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "verify.py")
	scriptBody := "print('VERDICT=PASS total_nodes=215')\n"
	if err := os.WriteFile(scriptPath, []byte(scriptBody), 0o644); err != nil {
		t.Fatal(err)
	}
	patchOutPath := filepath.Join(dir, "saved.patch")
	fakePatch := "diff --git a/a.py b/a.py\n--- a/a.py\n+++ b/a.py\n@@ -1 +1 @@\n-x=1\n+x=2\n"

	fr := &fakeRunner{
		handler: func(c fakeCall) (string, string, error) {
			joined := strings.Join(c.args, " ")
			switch {
			case strings.Contains(joined, "ssh demo-r1 --") && strings.Contains(joined, "git -c safe.directory='*' diff"):
				return fakePatch, "", nil
			case strings.Contains(joined, "create -f -"):
				var manifest map[string]any
				if err := json.Unmarshal([]byte(c.stdin), &manifest); err != nil {
					t.Errorf("invalid manifest json: %v", err)
				}
				spec := manifest["spec"].(map[string]any)
				if _, hasGW := spec["gateway"]; hasGW {
					t.Errorf("expected zero-egress verifier task (no gateway), got %#v", spec["gateway"])
				}
				cfg := spec["config"].(map[string]any)
				pBytes, _ := base64.StdEncoding.DecodeString(cfg["patchB64"].(string))
				if string(pBytes) != fakePatch {
					t.Errorf("spec.config.patchB64 decoded = %q, want %q", string(pBytes), fakePatch)
				}
				sBytes, _ := base64.StdEncoding.DecodeString(cfg["verifyScriptB64"].(string))
				if string(sBytes) != scriptBody {
					t.Errorf("spec.config.verifyScriptB64 decoded = %q, want %q", string(sBytes), scriptBody)
				}
				return "created", "", nil
			case strings.Contains(joined, "resume task demo-v-r1"):
				return "resumed", "", nil
			case strings.Contains(joined, "ssh demo-v-r1 -- test -f /workspace/.ax/task-done"):
				return "", "", nil
			case strings.Contains(joined, "ssh demo-v-r1 -- cat /workspace/.ax/verify.rc"):
				return "0\n", "", nil
			case strings.Contains(joined, "ssh demo-v-r1 -- cat /workspace/.ax/output"):
				return "VERDICT=PASS total_nodes=215\n", "", nil
			case strings.Contains(joined, "delete task demo-v-r1"):
				return "deleted", "", nil
			default:
				t.Errorf("unexpected ax call: %v", c.args)
				return "", "", nil
			}
		},
	}

	axClient := &AX{Bin: "ax", Atespace: "default", Runner: fr, PollInterval: time.Millisecond}
	var outBuf, errBuf bytes.Buffer
	code, err := VerifyTask(context.Background(), axClient, VerifyTaskConfig{
		Worker:       "demo-r1",
		Workspace:    "demo",
		Name:         "demo-v-r1",
		Atespace:     "default",
		VerifyScript: scriptPath,
		SavePatch:    patchOutPath,
	}, &outBuf, &errBuf)
	if err != nil {
		t.Fatalf("VerifyTask error: %v", err)
	}
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(outBuf.String(), "VERDICT=PASS total_nodes=215") {
		t.Fatalf("unexpected stdout: %q", outBuf.String())
	}
	saved, err := os.ReadFile(patchOutPath)
	if err != nil || string(saved) != fakePatch {
		t.Fatalf("saved patch mismatch: %q, err=%v", string(saved), err)
	}
	if len(fr.calls) != 7 {
		t.Fatalf("expected 7 ax calls, got %d", len(fr.calls))
	}
}

func TestVerifyTaskDeletesOnCheckFailure(t *testing.T) {
	deleted := false
	fr := &fakeRunner{
		handler: func(c fakeCall) (string, string, error) {
			joined := strings.Join(c.args, " ")
			switch {
			case strings.Contains(joined, "ssh demo-r1 --"):
				return "", "", nil
			case strings.Contains(joined, "ssh demo-v-r1 -- test -f /workspace/.ax/task-done"):
				return "", "", nil
			case strings.Contains(joined, "ssh demo-v-r1 -- cat /workspace/.ax/verify.rc"):
				return "1\n", "", nil
			case strings.Contains(joined, "ssh demo-v-r1 -- cat /workspace/.ax/output"):
				return "VERDICT=FAIL reason=overcommit\n", "", nil
			case strings.Contains(joined, "delete task demo-v-r1"):
				deleted = true
				return "deleted", "", nil
			default:
				return "", "", nil
			}
		},
	}

	axClient := &AX{Bin: "ax", Atespace: "default", Runner: fr, PollInterval: time.Millisecond}
	var outBuf, errBuf bytes.Buffer
	code, err := VerifyTask(context.Background(), axClient, VerifyTaskConfig{
		Worker:    "demo-r1",
		Workspace: "demo",
		Name:      "demo-v-r1",
		Atespace:  "default",
		VerifyCmd: "python3 verify.py",
	}, &outBuf, &errBuf)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(outBuf.String(), "VERDICT=FAIL reason=overcommit") {
		t.Fatalf("unexpected stdout: %q", outBuf.String())
	}
	if !deleted {
		t.Fatalf("expected verifier task to be deleted on check failure")
	}
}

func TestBuildSwarmPromptWithVerification(t *testing.T) {
	cfg := Config{
		Goal:         "Optimize pod scheduler",
		Name:         "podsched-demo",
		Atespace:     "default",
		Parallel:     6,
		AXBin:        "/usr/bin/ax",
		SelfBin:      "/usr/local/bin/ax-swarm",
		VerifyScript: "/tmp/verify.py",
		VerifyRounds: 2,
		AutoResume:   true,
	}
	prompt := BuildSwarmPrompt(cfg, "/usr/bin/ax -a default")

	required := []string{
		"## Isolated Verification & Path Pruning",
		"no Gateway (zero external egress)",
		"spec.config",
		"/usr/local/bin/ax-swarm verify-task --worker podsched-demo-<step> --workspace podsched-demo --name podsched-demo-v-<step> --atespace default --ax-bin /usr/bin/ax --verify-script /tmp/verify.py",
		"Up to 2 rounds (bounded by `--parallel 6`)",
		"Prune losing paths.",
		"Seed the next round without task forking.",
	}
	for _, s := range required {
		if !strings.Contains(prompt, s) {
			t.Errorf("prompt missing expected snippet %q", s)
		}
	}

	rules := agyPermissionRules(cfg)
	foundSelf := false
	for _, r := range rules {
		if r == "command(/usr/local/bin/ax-swarm)" {
			foundSelf = true
		}
	}
	if !foundSelf {
		t.Fatalf("expected SelfBin allow rule in %v", rules)
	}
}

func TestTUIRenderSwarmTableClassifiesVerifier(t *testing.T) {
	m := tuiModel{
		cfg:    Config{Name: "podsched-demo", Parallel: 4, Verify: "python3 verify.py", VerifyRounds: 2},
		styles: newTUIStyles(&bytes.Buffer{}, "never", false),
		tasks: []AXTaskInfo{
			{Name: "podsched-demo-r1-a", Step: "r1-a", State: "Running"},
			{Name: "podsched-demo-v-r1-a", Step: "v-r1-a", State: "Running"},
		},
		taskStateSince: map[string]time.Time{},
		workerSince:    map[string]time.Time{},
	}
	tbl := m.renderSwarmTable()
	if !strings.Contains(tbl, "verifier") || !strings.Contains(tbl, "podsched-demo-v-r1-a") {
		t.Fatalf("expected verifier row in TUI table, got:\n%s", tbl)
	}
	if !strings.Contains(tbl, "ax task") || !strings.Contains(tbl, "podsched-demo-r1-a") {
		t.Fatalf("expected ax task row in TUI table, got:\n%s", tbl)
	}
}
