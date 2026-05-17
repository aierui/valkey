#!/bin/bash
# Setup SoftRoCE (rdma_rxe) on the first non-loopback interface.
set -e
IFACE=${1:-$(ip route show default 2>/dev/null | awk '/default/ {print $5}' | head -1)}
if [ -z "$IFACE" ]; then
    echo "Error: could not detect network interface. Pass it as first argument: $0 <iface>"
    exit 1
fi
echo "Setting up SoftRoCE on interface: $IFACE"
modprobe rdma_rxe
rdma link add rxe0 type rxe netdev "$IFACE"
echo "Done. Verify with: rdma link show"
echo "Run integration tests: go test -v -tags integration ./rdma/..."
