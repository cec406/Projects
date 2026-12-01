# Pin the base image; package upgrades still require network access and change over time.
FROM python:3.13-alpine@sha256:9ef1a599f863231c3d91e941389bfdc4a2d6070557243d54df1a4e57015b960e

WORKDIR /app
RUN apk upgrade --no-cache \
    && rm -rf /usr/local/lib/python3.13/ensurepip \
              /usr/local/lib/python3.13/site-packages/pip* \
              /usr/local/bin/pip* \
    && addgroup -S -g 10001 fieldrelay \
    && adduser -S -D -H -u 10001 -G fieldrelay fieldrelay
COPY hub.py edge.py simulate.py ./
COPY static/ ./static/
USER 10001:10001
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
EXPOSE 18081
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 CMD ["python", "-c", "import http.client,os,sys; h=os.getenv('FIELD_RELAY_BIND','127.0.0.1'); h='127.0.0.1' if h in ('','0.0.0.0') else h; c=http.client.HTTPConnection(h,int(os.getenv('FIELD_RELAY_PORT','18081')),timeout=3); c.request('GET','/healthz'); r=c.getresponse(); sys.exit(0 if r.status==200 and r.read(128)==b'{\"status\":\"ok\"}' else 1)"]
CMD ["python", "hub.py"]
