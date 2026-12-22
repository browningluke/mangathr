// Package examples embeds the example config written by `mangathr config init`.
package examples

import _ "embed"

//go:embed config.yml
var Config []byte
