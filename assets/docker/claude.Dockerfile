# The Claude Code harness layer. It relies only on what every base image
# provides: node, npm, bash, sudo, git and plain /etc/passwd and /etc/group.
ARG BASE_IMAGE=ai-box-base
FROM ${BASE_IMAGE}

ARG CLAUDE_VERSION
RUN npm install -g "@anthropic-ai/claude-code@${CLAUDE_VERSION}" \
 && npm cache clean --force

ENV DISABLE_AUTOUPDATER=1 \
    CLAUDE_CODE_EVEN_MORE_DANGEROUSLY_SKIP_PERMISSIONS=1

COPY ai-box-status /usr/local/bin/ai-box-status
COPY entrypoint.sh /usr/local/bin/ai-box-entrypoint
RUN chmod 0755 /usr/local/bin/ai-box-status /usr/local/bin/ai-box-entrypoint

ENTRYPOINT ["/usr/local/bin/ai-box-entrypoint"]
