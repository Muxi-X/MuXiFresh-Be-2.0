FROM debian:13-slim

RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends bash ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/*

# 默认时区固定为 CST，部署侧注入 TZ 可覆盖
ENV TZ=Asia/Shanghai

WORKDIR /MuxiFresh-Be-2.0/schedule

COPY rpc/schedule schedule-rpc
COPY rpc/etc/schedule.yaml etc/schedule-rpc.yaml

COPY api/schedule schedule-api
COPY api/etc/schedule-api.yaml etc/schedule-api.yaml

COPY start.sh ./

RUN chmod +x ./start.sh

CMD ["./start.sh"]