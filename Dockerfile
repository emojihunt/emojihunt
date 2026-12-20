FROM golang:1.27-alpine AS build

WORKDIR /build
COPY . .
RUN apk add --no-cache build-base
RUN go build -ldflags="-w -s" .
RUN go build -ldflags="-w -s" ./discord/deleter

FROM alpine
RUN apk add --no-cache tzdata
COPY --from=build /build/emojihunt /bin/huntbot
COPY --from=build /build/deleter /bin/deleter

USER root
WORKDIR /state
ENTRYPOINT ["huntbot", "-prod"]
