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
	"fmt"
	"strings"
)

// BuildSwarmPrompt constructs the `/swarm ...` prompt passed to `agy -p`.
// The prompt places `/swarm` at byte 0 so agy activates its native swarm mode,
// and instructs the swarm to own and drive all task execution directly inside
// AX Tasks via raw `ax` CLI commands.
func BuildSwarmPrompt(cfg Config, axBaseCmd string) string {
	goalLine := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(cfg.Goal, "\r\n", " "), "\n", " "))

	var b strings.Builder
	fmt.Fprintf(&b, "/swarm %s\n\n", goalLine)

	b.WriteString("## Goal\n\n")
	b.WriteString(strings.TrimSpace(cfg.Goal))
	b.WriteString("\n\n")

	b.WriteString("## AX Execution Environment\n\n")
	b.WriteString("Exactly one shared AX Workspace and one shared AX Gateway have been provisioned and verified Ready for this entire swarm:\n")
	fmt.Fprintf(&b, "- Swarm name / task prefix: `%s`\n", cfg.Name)
	fmt.Fprintf(&b, "- Atespace: `%s`\n", cfg.Atespace)
	fmt.Fprintf(&b, "- Shared Workspace (single per swarm): `%s` (Phase: `Ready`, mounted at `/workspace` inside every AX Task)\n", cfg.Name)
	fmt.Fprintf(&b, "- Shared Gateway (single per swarm): `%s` (HTTPS egress for GitHub, PyPI, npm, Go proxy)\n", cfg.Name)
	fmt.Fprintf(&b, "- Base `ax` CLI command: `%s`\n", axBaseCmd)
	fmt.Fprintf(&b, "- Target max concurrent AX Tasks: `%d`\n", cfg.Parallel)
	ws := WorkspaceManifest(cfg.Name, cfg.Image, cfg.WorkspaceSpec)
	if repos := workspaceRepos(ws); len(repos) > 0 {
		b.WriteString("- Cloned repositories in `/workspace`:\n")
		for _, repo := range repos {
			fmt.Fprintf(&b, "  - `%s`\n", repo)
		}
	}
	if cmds := workspaceCommands(ws); len(cmds) > 0 {
		b.WriteString("- Setup commands already applied to `/workspace`:\n")
		for _, cmd := range cmds {
			fmt.Fprintf(&b, "  - `%s`\n", cmd)
		}
	}
	b.WriteString("\n")

	b.WriteString("## Mandatory Swarm Execution & Task Control Rules\n\n")
	b.WriteString("1. **The swarm controls all AX task execution.** Plan the work, decompose it into independent parallel workstreams, spawn swarm agents concurrently, and have the swarm directly create, resume, execute commands inside, inspect, suspend, retry, and delete AX Tasks via the `ax` CLI.\n")
	fmt.Fprintf(&b, "2. **Single Workspace and single Gateway per swarm.** Every AX Task in this swarm MUST reuse the single pre-provisioned Workspace (`%s`) and single pre-provisioned Gateway (`%s`). NEVER create, modify, or delete `Workspace` or `Gateway` resources (`kind: Workspace` or `kind: Gateway`); only create and control `kind: Task` resources.\n", cfg.Name, cfg.Name)
	b.WriteString("3. **Run ALL substantive work inside AX Tasks, never on the local host.** Do not inspect, build, test, or modify local host files to answer the goal. Local shell calls must only invoke `ax` commands to control AX Tasks")
	if cfg.VerificationEnabled() {
		b.WriteString(" and `verify-task` to run isolated verification")
	}
	b.WriteString(". Every exploration, file read, build, test, or experiment must execute inside an AX Task's `/workspace` via `ax ssh`.\n")
	fmt.Fprintf(&b, "4. **Pass AX control details to every swarm worker.** Spawned swarm agents do not automatically inherit this initial prompt. Whenever delegating work to a swarm agent, include the exact base `ax` command (`%s`), the single shared Workspace and Gateway name (`%s` — tell them NOT to create new Workspaces or Gateways), its assigned unique AX Task name (`%s-<step>`), and copy the one-shot \"create and start\" command and the batched `ssh` guidance from the reference below into its brief so it starts its task in a single shell call.\n", axBaseCmd, cfg.Name, cfg.Name)
	fmt.Fprintf(&b, "5. **Strict task naming.** Name every AX Task `%s-<step>`, where `<step>` uses only lowercase letters, digits, and `-`, starts with a letter, is at most 24 characters long, and is unique across the run. `ax create` rejects a Task name that already exists, so pick a fresh `<step>` or delete the existing Task first. Keeping this prefix lets `ax-swarm` clean up any leftover tasks automatically.\n", cfg.Name)
	fmt.Fprintf(&b, "6. **Parallelism and isolation.** Fan out independent files, components, hypotheses, or checks across parallel swarm agents, up to %d concurrent AX Tasks. Each AX Task receives its own isolated copy of `/workspace` from the single shared Workspace snapshot; filesystem changes in one task are not visible in other tasks. Share results and coordinate fan-in through the swarm.\n", cfg.Parallel)
	b.WriteString("7. **Handle failures actively.** If an AX Task enters `Failed` or `Crashed`, inspect it with `describe task`, diagnose the cause, and adjust the approach rather than blindly repeating the same command.\n")
	if cfg.Keep {
		b.WriteString("8. **Keep tasks (`--keep` is set).** Do not delete AX Tasks when finished unless cleaning up a broken attempt; the user requested preserving swarm resources for inspection.\n")
	} else {
		fmt.Fprintf(&b, "8. **Clean up completed tasks.** Delete each AX Task with `%s delete task <task-name>` once its work is collected (or suspend idle tasks with `suspend task` if you plan to reuse them). Any remaining `%s-*` tasks, along with the shared Workspace and Gateway, will also be deleted automatically when this session exits.\n", axBaseCmd, cfg.Name)
	}
	b.WriteString("9. **Every worker must report back, and the session must end.** The coordinator waits until a worker posts a message naming `@coordinator`, so a worker that finishes silently leaves the whole swarm waiting forever. End every worker brief with: \"When you finish, or if you are blocked or fail, post exactly one board message starting with `@coordinator [done]` or `@coordinator [blocked]` and a short summary with evidence. Do this even if the work failed.\" Once every worker has reported (or been stopped), write the final answer and end the session; do not keep waiting.\n")
	b.WriteString("\n")

	b.WriteString("## AX CLI Task Lifecycle Reference\n\n")
	b.WriteString("Use these exact commands to control each AX Task. Every separate shell call costs a full model turn, so keep the number of calls small.\n\n")

	b.WriteString("### 1. Create and start an AX Task (ONE shell call)\n\n")
	b.WriteString("Run this whole block as a single command. It creates the task and waits until it is `Running`. New tasks start `Suspended`")
	if cfg.AutoResume {
		b.WriteString("; ax-swarm resumes them automatically within about a second, and the loop also resumes them itself")
	} else {
		b.WriteString(" and the loop resumes them")
	}
	b.WriteString(". Do not poll with separate `get tasks` / `resume` calls.\n\n")
	b.WriteString("```bash\n")
	fmt.Fprintf(&b, "T=%s-<step>\n", cfg.Name)
	fmt.Fprintf(&b, "%s create -f - <<'EOF' || exit 1\n", axBaseCmd)
	b.WriteString("apiVersion: ax.io/v1alpha1\n")
	b.WriteString("kind: Task\n")
	b.WriteString("metadata:\n")
	fmt.Fprintf(&b, "  name: %s-<step>\n", cfg.Name)
	b.WriteString("spec:\n")
	b.WriteString("  workspace:\n")
	fmt.Fprintf(&b, "    name: %s\n", cfg.Name)
	b.WriteString("  gateway:\n")
	fmt.Fprintf(&b, "    name: %s\n", cfg.Name)
	b.WriteString("  goal:\n")
	b.WriteString("    text: \"<concise step goal>\"\n")
	b.WriteString("  config:\n")
	fmt.Fprintf(&b, "    swarm: %s\n", cfg.Name)
	b.WriteString("    step: <step>\n")
	b.WriteString("  debug: true\n")
	b.WriteString("EOF\n")
	b.WriteString("for i in $(seq 1 120); do\n")
	fmt.Fprintf(&b, "  S=$(%s get tasks | awk -v t=\"$T\" '$1==t {print $3}')\n", axBaseCmd)
	b.WriteString("  case \"$S\" in\n")
	b.WriteString("    Running) break ;;\n")
	fmt.Fprintf(&b, "    Suspended) %s resume task \"$T\" >/dev/null 2>&1 ;;\n", axBaseCmd)
	b.WriteString("    Failed|Crashed) break ;;\n")
	b.WriteString("  esac\n")
	b.WriteString("  sleep 1\n")
	b.WriteString("done\n")
	b.WriteString("echo \"$T: $S\"\n")
	b.WriteString("```\n\n")
	b.WriteString("`debug: true` is required so `ax ssh` can run commands inside the task container.\n\n")

	b.WriteString("### 2. Execute Commands inside `/workspace` (batch them)\n\n")
	b.WriteString("Put several related commands into one `ax ssh` call (list files, read several files, run tests) instead of one call per command.\n\n")
	b.WriteString("```bash\n")
	fmt.Fprintf(&b, "%s ssh %s-<step> -- sh -lc 'cd /workspace && <command 1> && <command 2>'\n", axBaseCmd, cfg.Name)
	b.WriteString("```\n\n")

	b.WriteString("### 3. Inspect, Suspend, or Delete Tasks\n\n")
	b.WriteString("```bash\n")
	fmt.Fprintf(&b, "%s describe task %s-<step>\n", axBaseCmd, cfg.Name)
	fmt.Fprintf(&b, "%s suspend task %s-<step>\n", axBaseCmd, cfg.Name)
	fmt.Fprintf(&b, "%s delete task %s-<step>\n", axBaseCmd, cfg.Name)
	b.WriteString("```\n\n")

	if cfg.VerificationEnabled() {
		writeVerificationSection(&b, cfg)
	}

	b.WriteString("Finish by synthesizing the evidence gathered from the AX Tasks into a clear, well-supported answer for the user.\n")

	return b.String()
}

func buildVerifyTaskCommandTemplate(cfg Config) string {
	bin := cfg.SelfBin
	if bin == "" {
		bin = "ax-swarm"
	}
	parts := []string{
		shellQuote(bin),
		"verify-task",
		"--worker", fmt.Sprintf("%s-<step>", cfg.Name),
		"--workspace", cfg.Name,
		"--name", fmt.Sprintf("%s-v-<step>", cfg.Name),
		"--atespace", cfg.Atespace,
	}
	if cfg.KubeContext != "" {
		parts = append(parts, "--context", shellQuote(cfg.KubeContext))
	}
	if cfg.Server != "" {
		parts = append(parts, "--server", shellQuote(cfg.Server))
	}
	if cfg.AXBin != "" {
		parts = append(parts, "--ax-bin", shellQuote(cfg.AXBin))
	}
	if cfg.VerifyGateway != "" {
		parts = append(parts, "--gateway", cfg.VerifyGateway)
	}
	if cfg.VerifyScript != "" {
		parts = append(parts, "--verify-script", shellQuote(cfg.VerifyScript))
	}
	if cfg.Keep {
		parts = append(parts, "--keep")
	}
	if cfg.Verify != "" {
		parts = append(parts, "--", cfg.Verify)
	}
	return strings.Join(parts, " ")
}

func buildForkTaskCommandTemplate(cfg Config) string {
	bin := cfg.SelfBin
	if bin == "" {
		bin = "ax-swarm"
	}
	parts := []string{
		shellQuote(bin),
		"fork-task",
		"--from", fmt.Sprintf("%s-<source-step>", cfg.Name),
		"--to", fmt.Sprintf("%s-<new-step>", cfg.Name),
		"--workspace", cfg.Name,
		"--gateway", cfg.Name,
		"--atespace", cfg.Atespace,
	}
	if cfg.KubeContext != "" {
		parts = append(parts, "--context", shellQuote(cfg.KubeContext))
	}
	if cfg.Server != "" {
		parts = append(parts, "--server", shellQuote(cfg.Server))
	}
	if cfg.AXBin != "" {
		parts = append(parts, "--ax-bin", shellQuote(cfg.AXBin))
	}
	return strings.Join(parts, " ")
}

func writeVerificationSection(b *strings.Builder, cfg Config) {
	b.WriteString("## Isolated Verification & Path Pruning\n\n")
	b.WriteString("Verification is enabled for this swarm. Do not rely on a worker's self-reported results as final evidence: every candidate must be judged by an independent verifier AX Task that starts from the clean shared Workspace, receives only the candidate's `git diff` over `ax ssh`, and runs in isolation")
	if cfg.VerifyGateway == "" {
		b.WriteString(" with **no Gateway (zero external egress)**")
	} else {
		fmt.Fprintf(b, " behind Gateway `%s`", cfg.VerifyGateway)
	}
	b.WriteString(".\n\n")

	b.WriteString("### Verification Command\n\n")
	b.WriteString("Run this single command to verify any candidate AX Task `<swarm>-<step>`. It exports the worker's diff over `ax ssh`, boots a fresh verifier Task named `<swarm>-v-<step>`, applies the patch, runs the verification criteria, prints the verdict, and cleans up the verifier Task:\n\n")
	b.WriteString("```bash\n")
	b.WriteString(buildVerifyTaskCommandTemplate(cfg))
	b.WriteString("\n```\n\n")
	if cfg.VerifyScript != "" {
		b.WriteString("The verification script is piped into the verifier Task at verify time; workers do not have access to it inside `/workspace`.\n\n")
	}

	b.WriteString("### Iterative Exploration, Pruning, and Forking\n\n")
	fmt.Fprintf(b, "- **Up to %d rounds (bounded by `--parallel %d`).** Choose how many distinct approaches to explore in parallel within the concurrency limit, and verify each candidate with `verify-task`.\n", cfg.VerifyRounds, cfg.Parallel)
	b.WriteString("- **Prune losing paths.** Compare verifier outputs across candidates. Delete AX Tasks for failing or dominated candidates so only the strongest candidate(s) survive.\n")
	b.WriteString("- **Forking from a previous Task (`fork-task`).** To carry a previous Task's diff into a new AX Task (before deleting the source Task), run:\n\n")
	b.WriteString("```bash\n")
	b.WriteString(buildForkTaskCommandTemplate(cfg))
	b.WriteString("\n```\n\n")
	b.WriteString("  `fork-task` exports the source Task's `git diff`, creates and resumes the new AX Task, and applies the patch to its `/workspace` working tree (leaving `HEAD` at the Workspace baseline so `verify-task` verifies the cumulative diff).\n")
	b.WriteString("- **Report full verification lineage.** In the final answer, summarize each round's candidates, their verifier verdicts/scores, which paths were pruned and why, and the final verified winning diff.\n\n")
}
