FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /alertengine .

FROM gcr.io/distroless/static-debian12
COPY --from=build /alertengine /alertengine
ENV DB_PATH=/data/alerts.db
EXPOSE 8080
ENTRYPOINT ["/alertengine", "serve"]
