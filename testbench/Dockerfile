# The image testbench/compose.yaml runs the plugin's checks in: Go with cgo
# (the race detector and SQLite need it), and the curl and python3 that
# scripts/check-serve.sh uses.
FROM golang:1.27-bookworm
RUN apt-get update \
	&& apt-get install -y --no-install-recommends python3 \
	&& rm -rf /var/lib/apt/lists/*
WORKDIR /src
