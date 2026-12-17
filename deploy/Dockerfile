# Construction autonome : aucun binaire issu de la VM de developpement requis.
FROM golang:1.27.5-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS manager-build
ENV GOTOOLCHAIN=local
ARG HMA_VERSION=dev
WORKDIR /src/manager
COPY manager/go.mod manager/go.sum ./
RUN go mod download
COPY manager/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X main.buildVersion=${HMA_VERSION}" -o /out/hma-manager ./cmd/hma-manager
# Les volumes Docker nommes neufs copient les repertoires presents dans
# l'image. Semer un fichier (jamais un secret) pour permettre au processus
# UID 1000 d'ecrire sans init container root ni script utilisateur.
RUN install -d -m 0700 /out/volume-seed/data /out/volume-seed/tls /out/volume-seed/backup \
    && printf 'HMA Docker volume data (non-secret)\n' > /out/volume-seed/data/.hma-volume-seed \
    && printf 'HMA Docker volume tls (non-secret)\n' > /out/volume-seed/tls/.hma-volume-seed \
    && printf 'HMA Docker volume backup (non-secret)\n' > /out/volume-seed/backup/.hma-volume-seed \
    && chmod 0600 /out/volume-seed/data/.hma-volume-seed /out/volume-seed/tls/.hma-volume-seed /out/volume-seed/backup/.hma-volume-seed

FROM node:24-alpine@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f AS frontend-build
ARG HMA_VERSION=dev
ENV VITE_HMA_VERSION=${HMA_VERSION}
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY frontend/ ./
RUN npm run build

FROM scratch AS manager-runtime
ARG HMA_VERSION=dev
ARG HMA_SOURCE=https://github.com/slideboy/hma-next
LABEL org.opencontainers.image.title="HMA Next Manager" \
      org.opencontainers.image.version="${HMA_VERSION}" \
      org.opencontainers.image.source="${HMA_SOURCE}"
COPY --from=manager-build --chown=1000:1000 /out/hma-manager /hma-manager
COPY --from=frontend-build --chown=1000:1000 /src/frontend/dist/ /site/
# Licence du projet et mentions tierces disponibles dans l'image finale.
COPY --chown=1000:1000 LICENSE THIRD-PARTY-NOTICES /
COPY --chown=1000:1000 licenses/ /licenses/
COPY --from=manager-build --chown=1000:1000 /out/volume-seed/data/ /data/
COPY --from=manager-build --chown=1000:1000 /out/volume-seed/tls/ /tls/
COPY --from=manager-build --chown=1000:1000 /out/volume-seed/backup/ /backup/
USER 1000:1000
EXPOSE 8443
ENTRYPOINT ["/hma-manager"]
CMD ["serve", "-db", "/data/hma.db", "-listen", "0.0.0.0:8443", "-tls-cert", "/tls/hma-manager.crt", "-tls-key", "/tls/hma-manager.key", "-frontend", "/site"]

# P2.5 : preparer les permissions avant la copie dans l'image scratch.
# Les repertoires doivent rester traversables par le Manager non root.
FROM manager-build AS agent-package
ARG HMA_VERSION=dev
ARG AGENT_VERSION=${HMA_VERSION}
COPY out/hma-next-agent-linux-amd64-${AGENT_VERSION}.tar.gz /tmp/agent-package.tar.gz
RUN install -d -m 0755 /out/agent-package /out/agent-package/hma-agent \
    && install -m 0444 /tmp/agent-package.tar.gz /out/agent-package/hma-agent/agent-linux-amd64.tar.gz

# Reutiliser exactement le paquet Agent produit par GitHub Actions.
FROM manager-runtime AS manager-with-agent
COPY --from=agent-package --chown=1000:1000 /out/agent-package/ /opt/
