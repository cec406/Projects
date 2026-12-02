FROM python:3.13-alpine

WORKDIR /app
# Upgrade Alpine packages for security fixes and strip unused pip/ensurepip
# since the console uses the Python standard library only.
RUN apk upgrade --no-cache \
    && rm -rf /usr/local/lib/python3.13/ensurepip \
              /usr/local/lib/python3.13/site-packages/pip* \
              /usr/local/bin/pip* \
    && addgroup -S -g 10001 superlab \
    && adduser -S -D -H -u 10001 -G superlab superlab

COPY app.py config.example.json ./
USER 10001:10001
ENV PYTHONDONTWRITEBYTECODE=1
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 CMD ["python", "app.py", "--healthcheck"]
CMD ["python", "app.py"]
