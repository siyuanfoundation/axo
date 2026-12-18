# Demo screencast for isolated verification + fork-task ML refinement.
# Records a real ax-swarm --verify-script run of examples/mlforecast against GKE.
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
Set PlaybackSpeed 10

Hide
Type "cd swarm && export PATH=$HOME/.gvm/pkgsets/go1.27.2/global/bin:$HOME/go/bin:$HOME/.gemini/bin:$PATH PS1='$ ' && clear"
Enter
Show

Type `ax-swarm --context gke_sizhang-gke-dev_us-east4-a_ax-std --name mlforecast-demo --workspace-config examples/mlforecast/workspace.json --verify-script examples/mlforecast/verify.py --allow-host '*.pytorch.org' --model hydrogen-l-tf-medium --effort medium --verify-rounds 2 --parallel 8 "Optimize mlforecast/model.py and mlforecast/train.py to minimize P99 latency test RMSE and save checkpoint.pt. In round 1, focus on high-level model architecture and feature selection. In round 2, fork from the single best round 1 candidate (carrying its code and checkpoint.pt) and fine-tune the learning rate, optimizer, LR schedule, and other lower-level training configs."`
Sleep 500ms
Enter

Wait+Line@45m /^\$\s*$/
Sleep 5s
