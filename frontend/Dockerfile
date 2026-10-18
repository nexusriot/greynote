# The web client is a static bundle. Earlier images ran `vite dev` in place of a
# build, which serves the sources, keeps a file-system endpoint open and — with
# allowedHosts switched off — answers to any Host header that reaches it. None
# of that belongs on a host anyone else can reach.
FROM node:20-alpine AS build
WORKDIR /app

COPY package.json package-lock.json* ./
RUN if [ -f package-lock.json ]; then npm ci; else npm install; fi

COPY index.html vite.config.js ./
COPY src ./src
RUN npm run build

FROM nginx:1.27-alpine

COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /app/dist /usr/share/nginx/html

EXPOSE 5173
