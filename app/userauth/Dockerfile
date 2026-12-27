FROM debian:13-slim

RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends bash ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /MuxiFresh-Be-2.0/userauth

#rpc
COPY cmd/rpc/accountCenter/accountCenter .
COPY cmd/rpc/accountCenter/etc/accountCenter.yaml etc/accountCenter.yaml

#api
COPY cmd/api/user-auth .
COPY cmd/api/etc/user-auth.yaml etc/user-auth.yaml



COPY start.sh ./

RUN chmod +x ./start.sh

CMD ["./start.sh"]