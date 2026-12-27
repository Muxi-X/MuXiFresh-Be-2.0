FROM debian:13-slim

RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends bash ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /MuxiFresh-Be-2.0/gateway

COPY gateway .
COPY etc etc

COPY start.sh ./

RUN chmod +x ./start.sh

CMD ["./start.sh"]
