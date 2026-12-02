FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=unknown
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /foedus-gateway ./cmd/foedus-gateway/

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /foedus-gateway /usr/local/bin/foedus-gateway
USER nonroot
EXPOSE 8080
ENTRYPOINT ["foedus-gateway"]
CMD ["serve"]
