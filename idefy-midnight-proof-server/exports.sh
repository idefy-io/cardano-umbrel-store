# IDEFY Midnight Proof Server (idefy-midnight-proof-server) - values exported
# to other Umbrel apps. exports.sh is sourced by umbrelOS: no shebang, no exit,
# no cd, no set.
#
# The proof-server HTTP API is published on the host at TCP 6300 so a wallet
# or dApp on the LAN (or a Lace SSH tunnel to localhost:6300) can reach it.
# The dashboard stays on the internal umbrel_main_network behind app_proxy.

export APP_IDEFY_MIDNIGHT_PROOF_SERVER_PROOF_SERVER_IP="idefy-midnight-proof-server_proof-server_1"
export APP_IDEFY_MIDNIGHT_PROOF_SERVER_DASHBOARD_IP="idefy-midnight-proof-server_dashboard_1"

export APP_IDEFY_MIDNIGHT_PROOF_SERVER_API_PORT="6300"
export APP_IDEFY_MIDNIGHT_PROOF_SERVER_HOST_API_PORT="6300"
export APP_IDEFY_MIDNIGHT_PROOF_SERVER_DASHBOARD_PORT="3205"

EXPORTS_PROOF_DATA_ROOT="${EXPORTS_APP_DATA_DIR:-${EXPORTS_APP_DIR}/data}"
export APP_IDEFY_MIDNIGHT_PROOF_SERVER_ZK_PARAMS_DIR="${EXPORTS_PROOF_DATA_ROOT}/zk-params"
