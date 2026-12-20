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
RUN sed 's/dl-cdn.alpinelinux.org/mirrors.aliyun.com/g' /etc/apk/repositories >/tmp/nearby && \
    (timeout 165 apk --repositories-file /tmp/nearby add --no-cache py3-onnxruntime py3-pillow py3-numpy || \
     timeout 360 apk add --no-cache py3-onnxruntime py3-pillow py3-numpy)
COPY relief/fetch.sh relief/NOTICE relief/LICENSE-2.0.txt /opt/relief/
RUN (apk --repositories-file /tmp/nearby add --no-cache --virtual .fetch curl || apk add --no-cache --virtual .fetch curl) && \
    sh /opt/relief/fetch.sh && apk del .fetch && rm /tmp/nearby
COPY relief/depth.py /opt/relief/
COPY --from=build /print3d /usr/bin/print3d
USER app
ENTRYPOINT ["print3d"]
CMD ["serve"]
