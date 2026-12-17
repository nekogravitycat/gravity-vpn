package scripts

import _ "embed"

//go:embed cloud-init.yaml
var CloudInit string

//go:embed configure-wireguard.sh
var Configure string
