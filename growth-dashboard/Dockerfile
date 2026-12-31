FROM python:3.12-alpine

ARG ALPINE_MIRROR=mirrors.cloud.tencent.com
RUN sed -i "s/dl-cdn.alpinelinux.org/${ALPINE_MIRROR}/g" /etc/apk/repositories \
    && apk add --no-cache openssh-client

WORKDIR /app

COPY server.py db_client.py ops_parser.py publish_queue.py review_notify.py review_bridge.py review_insight.py ./
COPY static ./static

ENV DASHBOARD_PORT=9987 \
    DASHBOARD_HOST=0.0.0.0 \
    ORCA_WORKFLOW_DIR=/data/orca \
    PYTHONUNBUFFERED=1

EXPOSE 9987

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD python -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:9987/api/health', timeout=3)" || exit 1

CMD ["python", "server.py"]
