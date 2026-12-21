# The Supervisor passes the app's version: the image of that release.
ARG BUILD_VERSION
FROM ghcr.io/mtx26/netvue-bridge-go:${BUILD_VERSION}
# The Supervisor creates /data as root: run.sh gives it to the bridge's user,
# then drops root.
USER root
COPY run.sh /run.sh
ENTRYPOINT ["/bin/sh", "/run.sh"]
# The Supervisor waits for "healthy" before starting Home Assistant: checked
# every 2 s while the bridge starts, instead of after 30 s, with the addresses
# and token run.sh gave the bridge.
HEALTHCHECK --interval=30s --timeout=5s --start-period=40s --start-interval=2s --retries=3 \
    CMD ["/bin/sh", "-c", ". /tmp/netvue.env && exec /netvue-bridge healthcheck"]
