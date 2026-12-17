package infra

import "embed"

//go:embed *.tf modules/vultr/*.tf .terraform.lock.hcl
var Files embed.FS
