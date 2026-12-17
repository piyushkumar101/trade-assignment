FROM golang:1.21-alpine AS build
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/stocky ./cmd/api

FROM alpine:3.20
RUN adduser -D -H app
USER app
COPY --from=build /out/stocky /stocky
EXPOSE 8080
ENTRYPOINT ["/stocky"]
