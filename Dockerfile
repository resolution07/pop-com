FROM golang:1.25-bookworm

ARG USER_UID=1000
ARG USER_GID=1000

RUN if ! getent group "${USER_GID}" >/dev/null; then \
        groupadd -g "${USER_GID}" dev; \
    fi \
    && if ! getent passwd "${USER_UID}" >/dev/null; then \
        useradd -m -u "${USER_UID}" -g "${USER_GID}" -s /bin/bash dev; \
    else \
        usermod -l dev -d /home/dev -m "$(getent passwd "${USER_UID}" | cut -d: -f1)"; \
    fi \
    && usermod -aG dialout dev \
    && mkdir -p /home/dev/go/pkg/mod /home/dev/.cache/go-build \
    && chown -R dev:"${USER_GID}" /home/dev

USER dev

ENV HOME=/home/dev \
    GOPATH=/home/dev/go \
    GOMODCACHE=/home/dev/go/pkg/mod \
    GOCACHE=/home/dev/.cache/go-build \
    CGO_ENABLED=0

WORKDIR /src
