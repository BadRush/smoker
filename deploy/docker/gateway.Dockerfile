FROM caddy:2-builder-alpine AS builder

RUN xcaddy build \
    --with github.com/caddy-dns/cloudflare

FROM caddy:2-alpine AS runtime

COPY --from=builder /usr/bin/caddy /usr/bin/caddy
COPY deploy/caddy/bootstrap.json /etc/caddy/bootstrap.json

EXPOSE 80 443 443/udp 8080 8081

CMD ["caddy", "run", "--config", "/etc/caddy/bootstrap.json", "--resume"]
