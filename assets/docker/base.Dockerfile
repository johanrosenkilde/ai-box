# The default ai-box base image. A replacement set with base_dockerfile in
# config.toml must provide node, npm, bash, sudo and git on PATH, and
# /etc/passwd and /etc/group as plain files.
FROM node:lts-bookworm-slim

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      bash build-essential ca-certificates curl fd-find git gnupg jq make \
      openssh-client procps python3 python3-pip python3-venv ripgrep \
      shellcheck sudo unzip \
 && ln -s "$(command -v fdfind)" /usr/local/bin/fd \
 && mkdir -p -m 755 /etc/apt/keyrings \
 && curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg \
      -o /etc/apt/keyrings/githubcli-archive-keyring.gpg \
 && chmod go+r /etc/apt/keyrings/githubcli-archive-keyring.gpg \
 && echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" \
      > /etc/apt/sources.list.d/github-cli.list \
 && apt-get update \
 && apt-get install -y --no-install-recommends gh \
 && rm -rf /var/lib/apt/lists/* \
 && (userdel -r node || true)

RUN npm install -g typescript tsx eslint prettier \
 && npm cache clean --force

RUN pip3 install --no-cache-dir --break-system-packages uv ruff mypy pytest

ENV PATH="/usr/local/bin:${PATH}"
