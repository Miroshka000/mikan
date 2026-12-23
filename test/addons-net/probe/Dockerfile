# The addon the stand installs, which is the probe and nothing else: what the container has, the
# host gave it. The binary is built before the image (main.go says how) into the directory
# that is the build's context:
#
#   docker build -f test/addons-net/probe/Dockerfile -t mikan-addons-net-probe DIR
#
# The user stays root for the control, which runs the image as Docker does by itself; the host
# runs an addon under a user of its own.
FROM scratch
COPY probe /probe
ENTRYPOINT ["/probe"]
CMD ["listen"]
