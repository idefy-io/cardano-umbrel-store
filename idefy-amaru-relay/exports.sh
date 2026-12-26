# IDEFY Cardano Node Relay (idefy-amaru-relay) - values exported to other Umbrel apps.
# exports.sh is sourced by umbrelOS: no shebang, no exit, no cd, no set.
#
# Everything here stays on the internal umbrel_main_network unless a host
# port is published in docker-compose.yml (P2P 30002 -> container 3001).

export APP_IDEFY_AMARU_RELAY_NODE_IP="idefy-amaru-relay_node_1"
export APP_IDEFY_AMARU_RELAY_DASHBOARD_IP="idefy-amaru-relay_dashboard_1"

export APP_IDEFY_AMARU_RELAY_P2P_PORT="3001"
export APP_IDEFY_AMARU_RELAY_HOST_P2P_PORT="30002"
export APP_IDEFY_AMARU_RELAY_DASHBOARD_PORT="3204"

# Default network this scaffold runs (mainnet). Switching to preprod is
# documented in README.md and uses separate chain.<network>.db folders.
export APP_IDEFY_AMARU_RELAY_NETWORK="mainnet"

EXPORTS_AMARU_DATA_ROOT="${EXPORTS_APP_DATA_DIR:-${EXPORTS_APP_DIR}/data}"
export APP_IDEFY_AMARU_RELAY_DATA_DIR="${EXPORTS_AMARU_DATA_ROOT}/amaru"

# Node-to-Client IPC is not shipped by Amaru v10.11.20261224. When Amaru
# exposes node.socket, a future store revision will export the path here.
# Do not bind-mount a socket file that does not exist yet.
