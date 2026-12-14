package model

import _ "embed"

// BatchSchema is the JSON Schema for Batch, printed by `workout schema` so
// any agent can learn the contract without reading the code.
//
//go:embed schema.json
var BatchSchema []byte
