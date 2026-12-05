FROM golang:1.23-bookworm AS build
RUN apt-get update && apt-get install -y --no-install-recommends libgl1-mesa-dev xorg-dev && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY scripts/build_scriptpanel.sh ./scripts/
RUN bash scripts/build_scriptpanel.sh --output-dir /out

FROM scratch AS binaries
COPY --from=build /out/ /
COPY scriptpanel.json /scriptpanel.json
