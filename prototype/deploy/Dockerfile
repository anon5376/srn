# Minimal container for an SRN node. Build from prototype/:  docker build -f deploy/Dockerfile -t srn .
FROM golang:1.27 AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /srn ./cmd/srn

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /srn /usr/local/bin/srn
USER nonroot
VOLUME ["/data", "/keys"]
EXPOSE 47100/tcp
ENTRYPOINT ["/usr/local/bin/srn"]
# Example: docker run -v srn-data:/data -v srn-keys:/keys -v $PWD/params.json:/params.json -p 47100:47100 srn \
#   chain -keys /keys -name mynode -listen 0.0.0.0:47100 -advertise <public-ip>:47100 -data /data -params /params.json \
#   -log /data/node.log -seed <seed-ip>:47100 -seed-id <seed root id>
