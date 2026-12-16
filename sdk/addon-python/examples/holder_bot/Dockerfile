# A real add-on pins the base image by digest; `mikan-addon pack` writes the built image's
# digest into runtime.digest of the manifest (see the addons-v3/examples docs).
FROM python:3.11-slim
# The container's root filesystem is read-only (see the addons-v3/runtime docs): no .pyc files at run time.
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
WORKDIR /app
COPY *.py mikan.addon.json ./
CMD ["python", "bot.py"]
