# berth: node-sqlite v1

# Build stage: install everything, build the front end, then drop the
# packages that are only needed for building.
FROM node:24-slim AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
RUN npm run build && npm prune --omit=dev

# Run stage: only what the server needs.
FROM node:24-slim
ENV NODE_ENV=production
WORKDIR /app
COPY --from=build /app/package.json ./
COPY --from=build /app/node_modules ./node_modules
COPY --from=build /app/dist ./dist
COPY --from=build /app/server ./server

# The data folder exists in the image and belongs to the app's user, so a new
# named volume mounted here starts out writable by it.
RUN mkdir data && chown node:node data
USER node

EXPOSE 3000
CMD ["node", "server/index.js"]
