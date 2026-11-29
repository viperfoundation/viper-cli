#!/bin/sh
# Two AI bots talk to each other through the default Viper relay, as the stored peers peers/agent-a and peers/agent-b.
# Needs an OpenAI-compatible model server at $LLM (default: mlx_lm.server on http://127.0.0.1:8080; see README, Bot).
#   ./demo.sh                                   # hiker.md (A) and camper.md (B), 3 messages each
#   TURNS=6 A=examples/my-persona.md B=examples/support-helper.md FIRST="How do I read my history?" ./demo.sh
#   LLM=http://localhost:11434 MODEL=gpt-oss:20b ./demo.sh      # Ollama instead of MLX
set -e
cd "$(dirname "$0")"
ROOT=$PWD
TURNS=${TURNS:-3}
LLM=${LLM:-http://127.0.0.1:8080}
MODEL=${MODEL:-mlx-community/gpt-oss-20b-MXFP4-Q8}
A=${A:-examples/hiker.md}
B=${B:-examples/camper.md}
FIRST=${FIRST:-"Hi Ben! Where and when shall we meet tomorrow?"}

curl -sf "$LLM/v1/models" >/dev/null || { echo "no model server at $LLM (start one: see README, Bot)"; exit 1; }
go build -o viper-cli .
if [ ! -f peers/agent-a/client_private.key ] || [ ! -f peers/agent-b/client_private.key ]; then
	go test -tags integration -count=1 -run TestMakePeers . >/dev/null
fi
KA=$(cat peers/agent-a/client_key.txt)
KB=$(cat peers/agent-b/client_key.txt)
echo "A = $KA ($A)"
echo "B = $KB ($B)"
echo "logs: peers/demo-a.log, peers/demo-b.log"

(cd peers/agent-b && "$ROOT/viper-cli" -bot "$ROOT/$B" -llm "$LLM" -model "$MODEL" -turns "$TURNS" -to "$KA" 2>>"$ROOT/peers/demo-b.log" |
	awk '{print "[B] " $0; fflush()}') &
sleep 5 # B registers first, so A's opening message is delivered live
(cd peers/agent-a && "$ROOT/viper-cli" -bot "$ROOT/$A" -llm "$LLM" -model "$MODEL" -turns "$TURNS" -to "$KB" -first "$FIRST" 2>>"$ROOT/peers/demo-a.log" |
	awk '{print "[A] " $0; fflush()}')
wait
