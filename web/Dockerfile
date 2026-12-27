# The web app: built with Node, served by nginx, which also forwards /api to the
# chaos server. Context: this folder.
FROM node:24-alpine AS build
WORKDIR /src
COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY . .
RUN npx ng build

# Runs as user 101, never as root.
FROM nginxinc/nginx-unprivileged:stable-alpine
COPY nginx/default.conf.template /etc/nginx/templates/
COPY nginx/security-headers.conf /etc/nginx/
COPY --from=build /src/dist/chaos-web/browser /usr/share/nginx/html
# The address of the chaos server. In Kubernetes give the full name of the
# service (chaos-server.namespace.svc.cluster.local): nginx has no search domains.
ENV CHAOS_API_URL=http://server:8080 NGINX_ENTRYPOINT_LOCAL_RESOLVERS=1
EXPOSE 8080
HEALTHCHECK --interval=5s --timeout=3s --retries=12 CMD wget -qO /dev/null http://127.0.0.1:8080/healthz
