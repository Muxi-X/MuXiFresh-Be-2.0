FROM debian:13-slim

RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends bash ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /MuxiFresh-Be-2.0/form

COPY rpc/form form-rpc
COPY rpc/etc/form.yaml etc/form-rpc.yaml

COPY api/form form-api
COPY api/etc/form-api.yaml etc/form-api.yaml

COPY start.sh ./

RUN chmod +x ./start.sh

CMD ["./start.sh"]