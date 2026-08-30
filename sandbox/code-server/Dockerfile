FROM debian:bookworm-slim

ARG CODE_SERVER_VERSION=4.135.0
ARG CLAUDE_CODE_VERSION=2.1.236
ARG NODE_MAJOR=22

ENV DEBIAN_FRONTEND=noninteractive \
    SHELL=/bin/bash \
    HOME=/home/dev

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        ca-certificates curl git gnupg jq less openssh-client procps ripgrep sudo tini \
    && curl -fsSL https://deb.nodesource.com/setup_${NODE_MAJOR}.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/*

RUN curl -fsSL https://code-server.dev/install.sh | sh -s -- --version ${CODE_SERVER_VERSION} \
    && npm install -g @anthropic-ai/claude-code@${CLAUDE_CODE_VERSION} \
    && npm cache clean --force

RUN useradd --create-home --uid 10002 --shell /bin/bash dev \
    && mkdir -p /workspace /home/dev/.local/share/code-server \
    && chown -R dev:dev /workspace /home/dev

USER dev
WORKDIR /workspace

EXPOSE 8443

HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8443/healthz || exit 1

ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["code-server", "--bind-addr", "0.0.0.0:8443", "--auth", "password", "--disable-telemetry", "/workspace"]
