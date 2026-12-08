# Build stage
FROM golang:1.25-alpine AS builder

WORKDIR /app

RUN apk add --no-cache git

ENV GOPROXY=https://goproxy.cn,direct

COPY go.mod go.sum ./
COPY third_party ./third_party
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -o server ./cmd/server
RUN CGO_ENABLED=0 GOOS=linux go build -o backfill_image_dimensions ./cmd/backfill_image_dimensions
RUN CGO_ENABLED=0 GOOS=linux go build -o repair_explore_content ./cmd/repair_explore_content
RUN CGO_ENABLED=0 GOOS=linux go build -o backfill_clip_dates ./cmd/backfill_clip_dates

# Runtime stage
FROM alpine:latest

# KEEP IN SYNC WITH backend/Dockerfile.worker runtime packages.
# Tencent deployment keeps Alpine signature verification with a nearby mirror.
# Override for builds elsewhere: --build-arg ALPINE_MIRROR=dl-cdn.alpinelinux.org
ARG ALPINE_MIRROR=mirrors.cloud.tencent.com
RUN sed -i "s@https://dl-cdn.alpinelinux.org/alpine@https://${ALPINE_MIRROR}/alpine@g" /etc/apk/repositories \
    && apk --no-cache add ca-certificates tzdata postgresql-client \
    yt-dlp \
    poppler-utils \
    tesseract-ocr \
    tesseract-ocr-data-eng \
    tesseract-ocr-data-chi_sim

ARG BGUTIL_PROVIDER_VERSION=1.3.1
ARG BGUTIL_PROVIDER_SHA256=b8ceec7f76143da172aaf5ebeec0c2d218e5680c063b931586bca48567069b38
COPY build_assets/bgutil-ytdlp-pot-provider/bgutil-ytdlp-pot-provider-${BGUTIL_PROVIDER_VERSION}.zip /root/.config/yt-dlp/plugins/bgutil-ytdlp-pot-provider.zip
COPY build_assets/bgutil-ytdlp-pot-provider/LICENSE /root/.config/yt-dlp/plugins/bgutil-ytdlp-pot-provider.LICENSE
RUN echo "${BGUTIL_PROVIDER_SHA256}  /root/.config/yt-dlp/plugins/bgutil-ytdlp-pot-provider.zip" \
    | sha256sum -c -

WORKDIR /app

COPY --from=builder /app/server .
COPY --from=builder /app/backfill_image_dimensions .
COPY --from=builder /app/repair_explore_content .
COPY --from=builder /app/backfill_clip_dates .

EXPOSE 8080

CMD ["./server"]
