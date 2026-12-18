FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /print3d .
FROM alpine:3.23
RUN apk add --no-cache ca-certificates ffmpeg tzdata && adduser -D -u 10001 app && mkdir /media3d && chown app /media3d
COPY --from=build /print3d /usr/bin/print3d
USER app
ENTRYPOINT ["print3d"]
CMD ["serve"]
