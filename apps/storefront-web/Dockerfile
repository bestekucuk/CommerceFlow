# syntax=docker/dockerfile:1.7
FROM node:20-alpine AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
RUN npm run build

FROM nginxinc/nginx-unprivileged:1.27-alpine
# nginx.conf is a template: the image's entrypoint substitutes the variables below at start.
ENV PRODUCT_API_URL=http://host.docker.internal:8081 \
    PRICING_API_URL=http://host.docker.internal:8086 \
    INVENTORY_API_URL=http://host.docker.internal:8083 \
    ORDER_API_URL=http://host.docker.internal:8082 \
    OIDC_ORIGIN=http://localhost:8180 \
    NGINX_ENTRYPOINT_LOCAL_RESOLVERS=1
COPY nginx.conf /etc/nginx/templates/default.conf.template
COPY --from=build /app/dist /usr/share/nginx/html
EXPOSE 8080
