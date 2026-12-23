# The image of the example: mikan addon build on the server of the panel, or mikan-addon pack.
FROM node:24-alpine@sha256:a34ab6d7f6f4813f4d0c5469d74685604b962fbdbf5793a7bc7b4998ecb867c8
WORKDIR /app
# The version of the SDK, or an archive of npm pack in this folder, such as ./addon-sdk.tgz.
ARG SDK=@getmikan/addon-sdk@1.0.0-rc.1
COPY package.json *.tgz ./
RUN npm install --omit=dev --ignore-scripts --no-audit --no-fund "$SDK"
COPY mikan.addon.json bot.ts ./
COPY src ./src
CMD ["node", "bot.ts"]
