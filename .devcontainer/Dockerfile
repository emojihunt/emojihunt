# syntax = btidor/syntax

FROM mcr.microsoft.com/vscode/devcontainers/base:resolute
ARG TARGETARCH

COPY *.sources /etc/apt/sources.list.d/
ADD --apt nodejs python3-pip sqlite3

# Install Go
RUN (curl -sL "https://golang.org/dl/go1.27.5.linux-${TARGETARCH}.tar.gz" | tar xzC /usr/local) && \
    (echo 'PATH=$PATH:/usr/local/go/bin' >> /home/vscode/.profile) && \
    (GOPATH=/usr/local/go /usr/local/go/bin/go install \
        github.com/sqlc-dev/sqlc/cmd/sqlc@latest) && \
    (GOPATH=/usr/local/go /usr/local/go/bin/go install \
        golang.org/x/vuln/cmd/govulncheck@latest)

# Install fonttools
RUN pip install --break-system-packages brotli fonttools uharfbuzz

# Install CLIs
RUN (curl -fsSL https://fly.io/install.sh | FLYCTL_INSTALL=/usr/local sh)
RUN (curl -fsSL https://bun.sh/install | BUN_INSTALL=/usr/local bash)
