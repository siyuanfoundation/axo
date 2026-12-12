# Demo screencast for baseline isolated verification + path pruning (CUJ 1).
# Records a real ax-swarm --verify-script run against the local AX cluster.
# Regenerate with:
#
#   (cd swarm && GOWORK=off make install) && vhs swarm/assets/demo-verify.tape
#
# Requires ax-swarm, agy, and ax on PATH and a running AX cluster.

Output swarm/assets/demo-verify.gif

Require ax-swarm
Require agy
Require ax

Set Shell "bash"
Set FontSize 15
Set Width 1400
Set Height 820
Set Padding 20
Set Theme "Catppuccin Mocha"
Set TypingSpeed 35ms
Set Framerate 15
Set PlaybackSpeed 12

Hide
Type "export PATH=$HOME/go/bin:$HOME/.gemini/bin:$PATH PS1='$ ' && clear"
Enter
Show

Type `ax-swarm --name podsched-demo --workspace-config examples/podsched/workspace.json --verify-script examples/podsched/verify.py --verify-rounds 2 --parallel 6 "Optimize podsched/scheduler.py to minimize total nodes used across multi-dimensional CPU/memory/GPU + anti-affinity workloads within 1.0s."`
Sleep 500ms
Enter

Wait+Line@25m /^\$\s*$/
Sleep 5s
