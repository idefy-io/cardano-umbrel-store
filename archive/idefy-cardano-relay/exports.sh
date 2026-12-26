# IDEFY Tier 2 Cardano Relay Node - values exported to other Umbrel apps.
# exports.sh is sourced by umbrelOS: no shebang, no exit, no cd, no set.
#
# Everything here stays on the internal umbrel_main_network. No host ports are
# exposed by default. Inbound TCP 3001 is opt-in (see README.md).

# Internal service name of the node container on umbrel_main_network.
export APP_IDEFY_CARDANO_RELAY_NODE_IP="idefy-cardano-relay_node_1"
export APP_IDEFY_CARDANO_RELAY_DASHBOARD_IP="idefy-cardano-relay_dashboard_1"

# Internal metrics endpoints (not published on the host).
export APP_IDEFY_CARDANO_RELAY_PROMETHEUS_PORT="12798"
export APP_IDEFY_CARDANO_RELAY_P2P_PORT="3001"

# Node-to-client IPC socket, for future local consumers (none ship yet).
# Consumers should mount APP_IDEFY_CARDANO_RELAY_IPC_DIR read-only, e.g.
#   ${APP_IDEFY_CARDANO_RELAY_IPC_DIR}:/ipc:ro
# and open /ipc/${APP_IDEFY_CARDANO_RELAY_IPC_SOCKET_RELATIVE_PATH}.
# Do not bind-mount the socket file directly: Docker creates a directory at the
# source path if the socket does not exist yet.
EXPORTS_RELAY_DATA_ROOT="${EXPORTS_APP_DATA_DIR:-${EXPORTS_APP_DIR}/data}"
export APP_IDEFY_CARDANO_RELAY_DATA_DIR="${EXPORTS_RELAY_DATA_ROOT}/db"
export APP_IDEFY_CARDANO_RELAY_IPC_DIR="${EXPORTS_RELAY_DATA_ROOT}/ipc"
export APP_IDEFY_CARDANO_RELAY_IPC_SOCKET_RELATIVE_PATH="node.socket"

# Network the scaffold runs (preprod by default).
export APP_IDEFY_CARDANO_RELAY_NETWORK="preprod"
