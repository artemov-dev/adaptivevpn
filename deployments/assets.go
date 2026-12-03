package deployments

import _ "embed"

//go:embed compose.yaml
var Compose []byte

//go:embed bootstrap.sh
var Bootstrap []byte

//go:embed manage.sh
var Manage string

//go:embed enable-enrollment.py
var EnableEnrollment string
