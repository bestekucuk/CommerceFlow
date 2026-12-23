# syntax=docker/dockerfile:1.7
FROM node:24-alpine AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
# Public address of the identity provider; unset = the local one (src/services/config.ts).
ARG VITE_OIDC_AUTHORITY
# VITE_DEMO_STORE=true shows the demo notice.
ARG VITE_DEMO_STORE
RUN npm run build

# The official image is used because nginxinc/nginx-unprivileged lags behind nginx security
# releases. The step below makes it run as the nginx user (101): pid and temp files go to
# /tmp, and the entrypoint may write the rendered configuration.
# apk upgrade picks up Alpine fixes newer than the base image. Docker caches this step, so
# build with --pull --no-cache to refresh it.
FROM nginx:1.30-alpine
RUN apk upgrade --no-cache \
    && sed -i \
        -e '/^user /d' \
        -e 's|^pid .*|pid /tmp/nginx.pid;|' \
        -e 's|^http {|&\n    proxy_temp_path /tmp/proxy_temp;\n    client_body_temp_path /tmp/client_temp;\n    fastcgi_temp_path /tmp/fastcgi_temp;\n    uwsgi_temp_path /tmp/uwsgi_temp;\n    scgi_temp_path /tmp/scgi_temp;|' \
        /etc/nginx/nginx.conf \
    && chown -R nginx:nginx /etc/nginx/conf.d
USER 101
# nginx.conf is a template: the image's entrypoint substitutes the variables below at start.
ENV PRODUCT_API_URL=http://host.docker.internal:8081 \
    PRICING_API_URL=http://host.docker.internal:8086 \
    INVENTORY_API_URL=http://host.docker.internal:8083 \
    ORDER_API_URL=http://host.docker.internal:8082 \
    CUSTOMER_API_URL=http://host.docker.internal:8085 \
    OIDC_ORIGIN=http://localhost:8180 \
    NGINX_ENTRYPOINT_LOCAL_RESOLVERS=1
COPY nginx.conf /etc/nginx/templates/default.conf.template
COPY --from=build /app/dist /usr/share/nginx/html
EXPOSE 8080
