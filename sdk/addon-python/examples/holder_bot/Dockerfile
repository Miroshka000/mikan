# The image of the example: mikan addon build on the server of the panel, or mikan-addon pack.
FROM python:3.13-slim@sha256:168d3a5d10f2152f8e8d77b6843ac82c22a846cfefeef7afdf9aa630404e82a7
# The file system of the container is read-only: no .pyc files at run time.
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
WORKDIR /app
# The version of the SDK, or a wheel in this folder by its own name, such as ./mikan_addon_sdk-1.0.0-py3-none-any.whl.
ARG SDK=mikan-addon-sdk==1.0.0rc1
COPY *.py mikan.addon.json *.whl ./
RUN pip install --no-cache-dir "$SDK"
CMD ["python", "bot.py"]
