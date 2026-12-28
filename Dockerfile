FROM python:3.12-alpine
WORKDIR /app
COPY app.py .
COPY assets/logo.png assets/logo.png
RUN adduser -D -u 1000 app && mkdir -p /data && chown app:app /data
USER app
ENV PORT=8080 DATA_DIR=/data PYTHONUNBUFFERED=1
EXPOSE 8080
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
CMD ["python3", "app.py"]
