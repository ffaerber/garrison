#!/bin/sh
# The sandbox's main process: Pi in RPC mode, driven by the agent service over
# stdin and stdout. Set by the agent service:
#   GARRISON_API     the agent service's address for sandboxes (LLM and tools)
#   GARRISON_TOKEN   names this chat to it
#   GARRISON_MODEL   the agent's model
#   GARRISON_PROMPT  the agent's system prompt with the platform's rules
#   GARRISON_CONTEXT, GARRISON_MAX_TOKENS  the model's context window and how
#                    much of it an answer may take, from its server: Pi
#                    compacts the conversation to fit (128000 and 16384 if
#                    unknown)
# /data is the chat's volume: the workspace and Pi's session, kept between
# containers, so a chat resumes where it left off. The session is also kept
# by the agent service (session.mjs): a new volume gets it from there.
set -eu
mkdir -p /data/work /data/sessions "$HOME/.pi/agent"
# The LLM through the agent service, which adds the key; Pi reads the token
# from the environment at each request ("$NAME"; a bare name is a literal key).
cat > "$HOME/.pi/agent/models.json" <<EOF
{"providers": {"garrison": {
  "baseUrl": "$GARRISON_API/v1", "api": "openai-completions", "apiKey": "\$GARRISON_TOKEN",
  "compat": {"supportsDeveloperRole": false},
  "models": [{"id": "$GARRISON_MODEL", "reasoning": true,
    "contextWindow": ${GARRISON_CONTEXT:-128000}, "maxTokens": ${GARRISON_MAX_TOKENS:-16384}}]}}}
EOF
# Git: the platform's repos through the agent service, read-only, as the
# person whose turn runs (see garrison.ts for proposing changes).
export GIT_CONFIG_COUNT=4
export GIT_CONFIG_KEY_0="http.$GARRISON_API/git/.extraHeader" GIT_CONFIG_VALUE_0="Authorization: Bearer $GARRISON_TOKEN"
export GIT_CONFIG_KEY_1=user.name GIT_CONFIG_VALUE_1="Agent"
export GIT_CONFIG_KEY_2=user.email GIT_CONFIG_VALUE_2="agent@sandbox"
export GIT_CONFIG_KEY_3=advice.detachedHead GIT_CONFIG_VALUE_3=false
export GARRISON_GIT="$GARRISON_API/git"
node /opt/garrison/session.mjs restore
cd /data/work
# Through slim.mjs, which leaves out what Pi repeats in each update.
exec node /opt/garrison/slim.mjs pi --mode rpc --offline --provider garrison --model "$GARRISON_MODEL" \
  --system-prompt "$GARRISON_PROMPT" --session-dir /data/sessions --continue \
  --no-extensions --extension /opt/garrison/garrison.ts --no-skills --no-prompt-templates
