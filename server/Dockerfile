FROM golang:1.26-alpine AS build
WORKDIR /src
COPY . .
ARG API_SHA
RUN --mount=type=cache,target=/go/pkg/mod \
    if [ -n "$API_SHA" ]; then \
      printf '%s  print3d-linux\n' "$API_SHA" | sha256sum -c - && cp print3d-linux /print3d && chmod 755 /print3d; \
    else \
      CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags="-s -w" -o /print3d .; \
    fi
FROM alpine:3.23
RUN apk add --no-cache ca-certificates ffmpeg tzdata && adduser -D -u 10001 app && mkdir /media3d && chown app /media3d
COPY --from=build /print3d /usr/bin/print3d
COPY fonts/lobstertwo/OFL.txt /usr/share/licenses/print3d/lobstertwo/OFL.txt
COPY fonts/mashanzheng/OFL.txt /usr/share/licenses/print3d/mashanzheng/OFL.txt
USER app
ENTRYPOINT ["print3d"]
CMD ["serve"]
