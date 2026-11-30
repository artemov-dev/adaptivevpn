package deployments

import _ "embed"

//go:embed compose.yaml
var Compose []byte

//go:embed bootstrap.sh
var Bootstrap []byte
