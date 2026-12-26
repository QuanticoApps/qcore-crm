FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Git's id for these files. On Railway, where start.sh does not run, the CRM finds its version by it.
RUN tree=$(export GIT_DIR=/tmp/tree.git GIT_WORK_TREE=/src; git init -q && git add -A && git write-tree) || tree=""; \
    CGO_ENABLED=0 go build -ldflags "-X github.com/fastcrm/qcore/internal/modules/version.tree=$tree" -o /qcore ./cmd/qcore

FROM gcr.io/distroless/static-debian12
COPY --from=build /qcore /qcore
COPY LICENSE THIRD_PARTY_NOTICES.md /
# Which change this was built from; start.sh passes it in. Kept below the build so it stays cached.
ARG QCORE_VERSION_ID=""
ARG QCORE_VERSION_DATE=""
ARG QCORE_VERSION_TITLE=""
ENV QCORE_VERSION_ID="$QCORE_VERSION_ID" QCORE_VERSION_DATE="$QCORE_VERSION_DATE" QCORE_VERSION_TITLE="$QCORE_VERSION_TITLE"
ENTRYPOINT ["/qcore"]
