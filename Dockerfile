FROM golang:1.23-bookworm AS build
RUN apt-get update && apt-get install -y --no-install-recommends libgl1-mesa-dev xorg-dev && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN mkdir -p /out && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/scriptpanel ./cmd/scriptpanel && go build -trimpath -ldflags="-s -w" -o /out/scriptpanel-gui ./cmd/scriptpanel-gui

FROM scratch AS binaries
COPY --from=build /out/ /
COPY scriptpanel.json /scriptpanel.json
