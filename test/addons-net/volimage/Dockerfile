# An addon whose image asks for a volume. Docker would make one for it on the server's disk,
# without a limit and writable beside a read-only root; the host must not let it come to that.
# The rest is the probe's image, from the same context:
#
#   docker build -f test/addons-net/volimage/Dockerfile -t mikan-addons-net-volume DIR
FROM scratch
COPY probe /probe
VOLUME /data
ENTRYPOINT ["/probe"]
CMD ["listen"]
