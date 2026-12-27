FROM debian:13-slim

RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends bash ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /MuxiFresh-Be-2.0/intro

COPY rpc/intro intro-rpc
COPY rpc/etc/intro.yaml etc/intro-rpc.yaml

COPY api/intro intro-api
COPY api/etc/intro-api.yaml etc/intro-api.yaml

COPY start.sh ./

RUN chmod +x ./start.sh

CMD ["./start.sh"]