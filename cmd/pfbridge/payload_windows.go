//go:build pfsetup

package main

import _ "embed"

//go:embed client.bin
var clientPayload []byte
