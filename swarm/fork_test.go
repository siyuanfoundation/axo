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
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestForkedTaskManifest(t *testing.T) {
	m := ForkedTaskManifest("demo-r2-a", "demo", "demo", "demo-r1-win", "")
	spec := m["spec"].(map[string]any)
	gw, ok := spec["gateway"].(map[string]any)
	if !ok || gw["name"] != "demo" {
		t.Fatalf("expected gateway demo, got %#v", spec["gateway"])
	}
	if spec["debug"] != true {
		t.Fatalf("expected debug=true, got %#v", spec["debug"])
	}
	goal := spec["goal"].(map[string]any)
	if goal["text"] != "Forked from demo-r1-win" {
		t.Fatalf("unexpected default goal: %#v", goal["text"])
	}
	cfg := spec["config"].(map[string]any)
	if cfg["forkedFrom"] != "demo-r1-win" {
		t.Fatalf("expected forkedFrom=demo-r1-win, got %#v", cfg["forkedFrom"])
	}

	mNoGW := ForkedTaskManifest("demo-r2-a", "demo", "", "demo-r1-win", "Custom goal")
	specNoGW := mNoGW["spec"].(map[string]any)
	if _, hasGW := specNoGW["gateway"]; hasGW {
		t.Fatalf("expected no gateway when empty, got %#v", specNoGW["gateway"])
	}
	if specNoGW["goal"].(map[string]any)["text"] != "Custom goal" {
		t.Fatalf("unexpected custom goal: %#v", specNoGW["goal"])
	}
}

func TestValidateForkTaskConfig(t *testing.T) {
	valid := ForkTaskConfig{
		From:      "demo-r1-win",
		To:        "demo-r2-a",
		Workspace: "demo",
		Gateway:   "demo",
		Atespace:  "default",
	}
	if err := validateForkTaskConfig(&valid); err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*ForkTaskConfig)
	}{
		{"missing from", func(c *ForkTaskConfig) { c.From = "" }},
		{"missing to", func(c *ForkTaskConfig) { c.To = "" }},
		{"same from and to", func(c *ForkTaskConfig) { c.To = c.From }},
		{"missing workspace", func(c *ForkTaskConfig) { c.Workspace = "" }},
		{"bad gateway", func(c *ForkTaskConfig) { c.Gateway = "BAD_GW" }},
		{"bad atespace", func(c *ForkTaskConfig) { c.Atespace = "BAD_NS" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := valid
			tc.mutate(&c)
			if err := validateForkTaskConfig(&c); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestForkTaskFlowWithPatch(t *testing.T) {
	fakePatch := "diff --git a/a.py b/a.py\n--- a/a.py\n+++ b/a.py\n@@ -1 +1 @@\n-x=1\n+x=2\n"

	fr := &fakeRunner{
		handler: func(c fakeCall) (string, string, error) {
			joined := strings.Join(c.args, " ")
			switch {
			case strings.Contains(joined, "ssh demo-r1-win --") && strings.Contains(joined, "git -c safe.directory='*' diff --binary HEAD"):
				return fakePatch, "", nil
			case strings.Contains(joined, "create -f -"):
				var manifest map[string]any
				if err := json.Unmarshal([]byte(c.stdin), &manifest); err != nil {
					t.Errorf("invalid manifest json: %v", err)
				}
				if manifest["metadata"].(map[string]any)["name"] != "demo-r2-a" {
					t.Errorf("unexpected task name: %#v", manifest["metadata"])
				}
				return "created", "", nil
			case strings.Contains(joined, "resume task demo-r2-a"):
				return "resumed", "", nil
			case strings.Contains(joined, "ssh demo-r2-a --") && strings.Contains(joined, "git -c safe.directory='*' apply"):
				if c.stdin != fakePatch {
					t.Errorf("git apply stdin = %q, want %q", c.stdin, fakePatch)
				}
				return "", "", nil
			default:
				t.Errorf("unexpected ax call: %v", c.args)
				return "", "", nil
			}
		},
	}

	axClient := &AX{Bin: "ax", Atespace: "default", Runner: fr, PollInterval: time.Millisecond}
	var outBuf, errBuf bytes.Buffer
	err := ForkTask(context.Background(), axClient, ForkTaskConfig{
		From:      "demo-r1-win",
		To:        "demo-r2-a",
		Workspace: "demo",
		Gateway:   "demo",
		Atespace:  "default",
	}, &outBuf, &errBuf)
	if err != nil {
		t.Fatalf("ForkTask error: %v", err)
	}
	if !strings.Contains(outBuf.String(), "forked demo-r2-a from demo-r1-win") {
		t.Fatalf("unexpected stdout: %q", outBuf.String())
	}
	if len(fr.calls) != 4 {
		t.Fatalf("expected 4 ax calls, got %d", len(fr.calls))
	}
}

func TestForkTaskCleansUpOnApplyFailure(t *testing.T) {
	deleted := false
	fr := &fakeRunner{
		handler: func(c fakeCall) (string, string, error) {
			joined := strings.Join(c.args, " ")
			switch {
			case strings.Contains(joined, "ssh demo-r1-win --"):
				return "diff --git a/a.py b/a.py\n+bad\n", "", nil
			case strings.Contains(joined, "ssh demo-r2-a --") && strings.Contains(joined, "apply"):
				return "", "patch does not apply", errors.New("exit status 1")
			case strings.Contains(joined, "delete task demo-r2-a"):
				deleted = true
				return "deleted", "", nil
			default:
				return "", "", nil
			}
		},
	}

	axClient := &AX{Bin: "ax", Atespace: "default", Runner: fr}
	var outBuf, errBuf bytes.Buffer
	err := ForkTask(context.Background(), axClient, ForkTaskConfig{
		From:      "demo-r1-win",
		To:        "demo-r2-a",
		Workspace: "demo",
		Gateway:   "demo",
		Atespace:  "default",
	}, &outBuf, &errBuf)
	if err == nil {
		t.Fatalf("expected error on apply failure, got nil")
	}
	if !deleted {
		t.Fatalf("expected failed forked task demo-r2-a to be cleaned up")
	}
}
