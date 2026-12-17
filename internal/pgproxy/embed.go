package pgproxy

import _ "embed"

// Source is the proxy implementation, which poker compiles into a container
// image on the user's machine. It must only import the standard library.
//
//go:embed proxy.go
var Source []byte
