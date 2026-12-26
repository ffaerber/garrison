#!/usr/bin/env bash
# test/vm/ask-bank.sh VM [QUESTIONS]: asks the agents in VM the questions of
# test/e2e/questions.tsv (or QUESTIONS), each in a fresh private chat, and
# fetches the answers to bin/ask-bank/<time>.jsonl, to read: how the agents
# answer what people really ask. VM is one from the fixture team or after it,
# e.g. garrison-test-commander (KEEP=1 test/vm/steps.sh commander).
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
VM=${1:?usage: test/vm/ask-bank.sh VM [QUESTIONS]}
bank=${2:-$ROOT/test/e2e/questions.tsv}
cd "$ROOT"
# shellcheck source=test/vm/vm.sh
. test/vm/vm.sh
mkdir -p bin/ask-bank
stamp=$(date +%Y%m%d-%H%M%S)
vm_push "$bank" "$VM" questions.tsv
vm_push test/e2e/ask-bank.sh "$VM" ask-bank.sh
vm_push test/e2e/lib.sh "$VM" lib.sh
vm_exec "$VM" -- sudo bash -c 'install -m 755 ~ubuntu/ask-bank.sh ~ubuntu/garrison/test/e2e/ask-bank.sh && install -m 644 ~ubuntu/lib.sh ~ubuntu/garrison/test/e2e/lib.sh &&
  cd ~ubuntu/garrison && test/e2e/ask-bank.sh ~ubuntu/questions.tsv /var/tmp/ask-bank.jsonl && chmod 644 /var/tmp/ask-bank.jsonl'
vm_pull "$VM" /var/tmp/ask-bank.jsonl "bin/ask-bank/$stamp.jsonl"
echo "answers: bin/ask-bank/$stamp.jsonl"
